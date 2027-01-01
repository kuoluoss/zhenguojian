package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type requestGate struct {
	busy      bool
	lastStart time.Time
}

type requestBackoff struct {
	host   string
	until  time.Time
	status int
	reason string
}

func (backoff *requestBackoff) Error() string {
	reason := ""
	if backoff.reason != "" {
		reason = "：" + backoff.reason
	}
	seconds := max(1, int(time.Until(backoff.until).Seconds()+0.999))
	return fmt.Sprintf("%s HTTP %d%s，请在 %d 秒后重试", backoff.host, backoff.status, reason, seconds)
}

func catalogResponseBlockReason(response *http.Response, body []byte) string {
	if len(body) > 64*1024 {
		body = body[:64*1024]
	}
	page := strings.ToLower(string(body))
	reason := ""
	if strings.Contains(page, "cloudflare") && (strings.Contains(page, "sorry, you have been blocked") || strings.Contains(page, "you are unable to access")) {
		reason = "Cloudflare 拒绝了当前请求"
	} else if strings.EqualFold(response.Header.Get("Cf-Mitigated"), "challenge") || strings.Contains(page, "_cf_chl_opt") || strings.Contains(page, "<title>just a moment") && strings.Contains(page, "cloudflare") {
		reason = "站点要求浏览器验证，当前请求无法通过"
	}
	return reason
}

type catalogHTTPStatusError struct {
	host   string
	status int
	reason string
}

func (err *catalogHTTPStatusError) Error() string {
	if err.reason != "" {
		return fmt.Sprintf("%s HTTP %d：%s", err.host, err.status, err.reason)
	}
	return fmt.Sprintf("%s HTTP %d", err.host, err.status)
}

func (d *Downloader) catalogResponseError(request *http.Request, response *http.Response, body []byte) error {
	reason := catalogResponseBlockReason(response, body)
	if d.limiter != nil && reason != "" && response.StatusCode >= 200 && response.StatusCode < 300 {
		d.limiter.observeBlock(request, response)
	}

	host := strings.ToLower(request.URL.Hostname())
	if d.limiter != nil && (response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusTooManyRequests || reason != "") {
		d.limiter.mu.Lock()
		backoffs := d.limiter.backoffs
		if background, _ := request.Context().Value(backgroundCatalogKey{}).(bool); background && response.StatusCode != http.StatusTooManyRequests {
			backoffs = d.limiter.backgroundBackoffs
		}
		if previous := backoffs[host]; previous != nil && previous.status == response.StatusCode {
			updated := *previous
			if reason != "" {
				updated.reason = reason
			}
			backoffs[host] = &updated
			d.limiter.mu.Unlock()
			return &updated
		}
		d.limiter.mu.Unlock()
	}
	if reason != "" {
		return &catalogHTTPStatusError{host: host, status: response.StatusCode, reason: reason}
	}
	return &catalogHTTPStatusError{host: host, status: response.StatusCode}
}

type requestLimiter struct {
	concurrency        int
	active             int
	foregroundWaiting  int
	lastForeground     time.Time
	interval           time.Duration
	mu                 sync.Mutex
	gates              map[string]*requestGate
	backoffs           map[string]*requestBackoff
	backgroundBackoffs map[string]*requestBackoff
	changed            chan struct{}
}

type backgroundCatalogKey struct{}

// skipCatalogGateKey 标记"镜像竞速请求"，不参与全局并发与间隔节流。
//
// 原因：黄果AI 的镜像站时通时不通，只有真正并行撞上去才有可能命中可用节点；
// 若被并发限制器压成 3 个一批，8 个候选会退化成三批串行，成功率反而更低。
type skipCatalogGateKey struct{}

func newRequestLimiter(concurrency int, interval time.Duration) *requestLimiter {
	if concurrency < 1 {
		concurrency = 1
	}
	return &requestLimiter{concurrency: concurrency, interval: interval, gates: map[string]*requestGate{}, backoffs: map[string]*requestBackoff{}, backgroundBackoffs: map[string]*requestBackoff{}, changed: make(chan struct{})}
}

func (limiter *requestLimiter) notifyLocked() {
	close(limiter.changed)
	limiter.changed = make(chan struct{})
}

func (limiter *requestLimiter) acquire(ctx context.Context, request *http.Request) (func(), error) {
	if ctx.Value(skipCatalogGateKey{}) != nil {
		// 镜像竞速请求：只受请求自身的 context 超时约束。
		return func() {}, nil
	}
	background, _ := ctx.Value(backgroundCatalogKey{}).(bool)
	host := strings.ToLower(request.URL.Hostname())
	source := providerSourceForURL(request.URL.String())
	if source == "" {
		source = host
		if strings.HasSuffix(host, ".cloudfront.net") {
			source = "cloudfront"
		}
	}
	limiter.mu.Lock()
	if !background {
		limiter.foregroundWaiting++
		defer func() {
			limiter.mu.Lock()
			limiter.foregroundWaiting--
			limiter.notifyLocked()
			limiter.mu.Unlock()
		}()
	}
	gate := limiter.gates[source]
	if gate == nil {
		gate = &requestGate{}
		limiter.gates[source] = gate
	}
	limiter.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		limiter.mu.Lock()
		if backoff := limiter.backoffs[host]; backoff != nil && time.Now().Before(backoff.until) {
			limiter.mu.Unlock()
			return nil, backoff
		}
		if backoff := limiter.backgroundBackoffs[host]; background && backoff != nil && time.Now().Before(backoff.until) {
			limiter.mu.Unlock()
			return nil, backoff
		}
		delay := time.Until(gate.lastStart.Add(limiter.interval))
		if background {

			if idleDelay := time.Until(limiter.lastForeground.Add(limiter.interval)); idleDelay > delay {
				delay = idleDelay
			}
		}
		// 后台（自动更新/预载）不再要求全局空闲才放行：保留至少 1 个槽给前台，
		// 其余槽在无前台等待时允许后台并发使用。原实现要求 active == 0，
		// 等于把所有后台请求串成一条队列：多源更新时一个慢请求会堵住全部站源。
		limit := limiter.concurrency
		if background && limit > 1 {
			limit--
		}
		lowPriorityReady := !background || limiter.foregroundWaiting == 0
		// 同一站源允许并发多个请求（受全局 concurrency 约束），只保留最小间隔节流。
		//
		// 旧实现在这里还有 `!gate.busy`，等于给每个站源加了一把互斥锁：
		// 同一站源同时只能有 1 个请求在飞。资料补齐改成并发后，
		// 4 个 goroutine 会被这把锁串行化，实测表现为进度长时间停在同一数字
		// （21/98 卡住一分钟以上）——并发形同虚设。
		//
		// 去掉 gate.busy 后，节流完全由 interval（最小间隔）与 concurrency
		// （全局并发上限）控制，既能真正并发，也不会对站点造成突发压力。
		if lowPriorityReady && limiter.active < limit && delay <= 0 {
			gate.lastStart = time.Now()
			limiter.active++
			limiter.mu.Unlock()
			break
		}
		changed := limiter.changed
		limiter.mu.Unlock()
		var timer *time.Timer
		var deadline <-chan time.Time
		if delay > 0 {
			timer = time.NewTimer(delay)
			deadline = timer.C
		}
		select {
		case <-changed:
		case <-deadline:
		case <-ctx.Done():
		}
		if timer != nil {
			timer.Stop()
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			limiter.mu.Lock()
			limiter.active--
			if !background {
				limiter.lastForeground = time.Now()
			}
			limiter.notifyLocked()
			limiter.mu.Unlock()
		})
	}, nil
}

func (limiter *requestLimiter) observe(request *http.Request, response *http.Response) {
	if response.StatusCode != http.StatusForbidden && response.StatusCode != http.StatusTooManyRequests && !strings.EqualFold(response.Header.Get("Cf-Mitigated"), "challenge") {
		return
	}
	limiter.observeBlock(request, response)
}

func (limiter *requestLimiter) observeBlock(request *http.Request, response *http.Response) {
	delay := time.Minute
	if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
		delay = time.Duration(seconds) * time.Second
	} else if until, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil && time.Until(until) > 0 {
		delay = time.Until(until)
	}
	if delay > 30*time.Minute {
		delay = 30 * time.Minute
	}
	host := strings.ToLower(request.URL.Hostname())
	limiter.mu.Lock()
	backoffs := limiter.backoffs
	if background, _ := request.Context().Value(backgroundCatalogKey{}).(bool); background && response.StatusCode != http.StatusTooManyRequests {

		backoffs = limiter.backgroundBackoffs
	}
	backoffs[host] = &requestBackoff{host: host, until: time.Now().Add(delay), status: response.StatusCode}
	limiter.notifyLocked()
	limiter.mu.Unlock()
}

type limitedResponseBody struct {
	io.ReadCloser
	release func()
}

func (body *limitedResponseBody) Close() error {
	err := body.ReadCloser.Close()
	body.release()
	return err
}

func (d *Downloader) doCatalogRequestWithTimeout(request *http.Request, timeout time.Duration) (*http.Response, error) {
	return d.doPreparedCatalogRequest(request, timeout, nil)
}

func (d *Downloader) doPreparedCatalogRequest(request *http.Request, timeout time.Duration, prepare func(*http.Request)) (*http.Response, error) {
	if background, _ := request.Context().Value(backgroundCatalogKey{}).(bool); background && (timeout <= 0 || timeout > 8*time.Second) {
		timeout = 8 * time.Second
		// 部分站点在后台任务里固定 8 秒不够，会稳定误判超时：
		// - 黄果剧场（huangguoai.fit）经 Cloudflare，直连常需 10~25 秒；
		// - 黄剧（api.huangju.net）首次连接实测需 20 秒以上，8 秒会 EOF 失败
		//   并让整轮更新中断（表现为「黄剧连接失败：auth/guest: EOF」）。
		host := strings.ToLower(request.URL.Hostname())
		if strings.HasSuffix(host, "huangguoai.fit") || strings.HasSuffix(host, "huangguoai.world") || host == "api.huangju.net" || host == "huangju.net" {
			// 黄剧接口抖动很大：实测同一请求 0.8 秒成功、40 秒超时交替出现，
			// 25 秒仍会周期性失败。放宽到 45 秒，配合上层重试提高成功率。
			timeout = 45 * time.Second
		}
		if host == "languodrama.com" || host == "languo.ai" {
			// 蓝果站点的 Cloudflare 响应常需 15~25 秒；后台 8 秒上限会把慢响应误判成失败。
			timeout = 45 * time.Second
		}
	}
	base := request.Context()
	release, err := d.limiter.acquire(base, request)
	if err != nil {
		return nil, err
	}
	cancel := func() {}
	requestCtx := base
	if timeout > 0 {
		requestCtx, cancel = context.WithTimeout(base, timeout)
	}
	request = request.WithContext(requestCtx)
	if prepare != nil {
		prepare(request)
	}
	response, err := d.client.Do(request)
	if err != nil && base.Err() == nil {
		// 用户开了系统代理/VPN 时，代理节点可能连不上国内站源（或出口 IP 被站点限流）。
		// 此时用同名请求强制直连再试一次，避免"一开代理，站源更新全失败"。
		if proxy, proxyErr := d.proxyRouter.proxy(request); proxyErr == nil && proxy != nil {
			cancel()
			directCtx := context.WithValue(base, forceDirectKey{}, true)
			if timeout > 0 {
				var directCancel context.CancelFunc
				directCtx, directCancel = context.WithTimeout(directCtx, timeout)
				cancel = directCancel
			}
			response, err = d.client.Do(request.Clone(directCtx))
		}
	}
	if err != nil {
		cancel()
		release()
		return nil, err
	}
	d.limiter.observe(request, response)
	observeSourceResponse(request.Context(), response)
	response.Body = &limitedResponseBody{ReadCloser: response.Body, release: func() { cancel(); release() }}
	return response, nil
}
