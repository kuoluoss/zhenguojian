package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newHuangguoAITestDownloader(t *testing.T, handler http.HandlerFunc) (*Downloader, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	d := &Downloader{
		cfg:           Config{HuangguoAIURL: srv.URL},
		providerHosts: map[string]string{},
		proxyRouter:   &proxyRouter{},
		client:        srv.Client(),
	}
	return d, srv
}

func huangguoAIFixtureHandler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/videos" && r.Method == "GET":
			if r.Header.Get("X-HG-Public-JSON") != "1" || r.Header.Get("Referer") == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			io.WriteString(w, `{"status":1,"msg":"","data":{"items":[{"id":12,"title":"合成短剧一","cover":"https://pic.example.test/12.jpg","description":"简介","episode_count":21,"total_episodes":21,"is_finished":true,"score":9.5,"tags":["超能力","都市"],"hot":69419559}],"pagination":{"page":1,"pages":3,"total":49}}}`)
		case r.URL.Path == "/api/videos/category/ai-duanju" && r.Method == "GET":
			io.WriteString(w, `{"status":1,"msg":"","data":{"items":[{"id":"77","title":"合成漫剧","cover":"https://pic.example.test/77.jpg","episode_count":3,"is_finished":false}],"pagination":{"page":2,"pages":6,"total":138}}}`)
		case r.URL.Path == "/api/videos/12" && r.Method == "GET":
			io.WriteString(w, `{"status":1,"msg":"","data":{"id":12,"title":"合成短剧一","cover":"https://pic.example.test/12.jpg","description":"简介","score":9.5,"tags":["超能力"],"episode_count":21,"total_episodes":21,"is_finished":true,"episodes":[{"ep_num":1,"title":"第1集","duration":"207"},{"ep_num":2,"title":"","duration":"181"}]}}`)
		case r.URL.Path == "/api/videos/12/episodes/1/playback":
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-HG-Public-JSON") != "1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			if strings.TrimSpace(string(raw)) != "{}" {
				io.WriteString(w, `{"status":0,"msg":"播放参数无效","data":null}`)
				return
			}
			io.WriteString(w, `{"status":1,"msg":"","data":{"mode":1,"streams":{"main":"https://cdn.example.test/hls/main.m3u8","hevc":"","preview":""}}}`)
		case r.URL.Path == "/api/ranks/hot" && r.Method == "GET":
			io.WriteString(w, `{"status":1,"msg":"","data":{"items":[{"video_id":12,"title":"合成短剧一","cover":"https://pic.example.test/12.jpg","episode_count":21,"score":9.5,"tags":["超能力"],"rank":1,"is_finished":true,"cate_name":"短剧","metric_label":"热力指数","metric_value":6402}]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestHuangguoAIList(t *testing.T) {
	d, _ := newHuangguoAITestDownloader(t, huangguoAIFixtureHandler(t))
	items, more, err := newHuangguoAIClient(d).fetchList(context.Background(), 1, "")
	if err != nil || len(items) != 1 || !more {
		t.Fatalf("fetchList items=%d more=%v err=%v", len(items), more, err)
	}
	if items[0].ID != "huangguoai:12" || items[0].Source != sourceHuangguoAI || items[0].Title != "合成短剧一" || items[0].ChannelName != "黄果短剧" {
		t.Fatalf("unexpected item: %+v", items[0])
	}
	catItems, more2, err := newHuangguoAIClient(d).fetchList(context.Background(), 2, "ai-duanju")
	if err != nil || len(catItems) != 1 || !more2 || catItems[0].ID != "huangguoai:77" {
		t.Fatalf("category fetch items=%v more=%v err=%v", catItems, more2, err)
	}
}

func TestHuangguoAIDetail(t *testing.T) {
	d, _ := newHuangguoAITestDownloader(t, huangguoAIFixtureHandler(t))
	drama, chapters, err := newHuangguoAIClient(d).fetchDetail(context.Background(), "12")
	if err != nil || len(chapters) != 2 || drama.Title != "合成短剧一" {
		t.Fatalf("detail chapters=%d err=%v drama=%+v", len(chapters), err, drama)
	}
	if chapters[0].EpisodeString(1) != "1" || chapters[1].EpisodeString(2) != "2" || chapters[1].Title != "第2集" {
		t.Fatalf("unexpected chapters: %+v", chapters)
	}
}

func TestHuangguoAIRankingBoard(t *testing.T) {
	d, _ := newHuangguoAITestDownloader(t, huangguoAIFixtureHandler(t))
	board, ok := findRankingBoard("huangguo-hot")
	if !ok || board.Source != sourceHuangguoAI || board.path != "hot" {
		t.Fatalf("board=%+v ok=%v", board, ok)
	}
	page, err := newHuangguoAIClient(d).fetchRanking(context.Background(), board, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].Drama.ID != "huangguoai:12" {
		t.Fatalf("ranking items=%+v err=%v", page.Items, err)
	}
	if page.Items[0].Metric != "热力指数 6402" {
		t.Fatalf("metric=%q", page.Items[0].Metric)
	}
}

func TestHuangguoAICanonicalSourcesAndCategories(t *testing.T) {
	if canonicalProviderSource("huangguoai") != sourceHuangguoAI || canonicalProviderSource("huangguoai.com") != sourceHuangguoAI || canonicalProviderSource("huangguo") != sourceHuangguoAI {
		t.Fatal("huangguoai aliases must map to dedicated source")
	}
	if canonicalProviderSource("huangguoai.fit") != sourceHuangguoVideo || canonicalProviderSource("huangguo-video") != sourceHuangguoVideo {
		t.Fatal("huangguoai.fit must remain huangguo-video")
	}
	if !validNativeCategory(sourceHuangguoAI, "ai-duanju") || validNativeCategory(sourceHuangguoAI, "ai-huanlian") || validNativeCategory(sourceHuangguoAI, "bad") {
		t.Fatal("huangguoai category validity mismatch")
	}
	all, err := (&nativeEngine{}).nativeCategories(context.Background(), sourceHuangguoAI, false)
	if err != nil || len(all) != 3 {
		t.Fatalf("categories=%v err=%v", all, err)
	}
	if providerSourceForURL("https://thu.tsfvpxodxtk.cc/api/videos") != sourceHuangguoAI {
		t.Fatal("mirror host must resolve to huangguoai source")
	}
	if !isHuangguoProviderSource(sourceHuangguoAI) || !nativeSourceAvailable(sourceHuangguoAI) {
		t.Fatal("huangguoai must be available in all edition")
	}
}

// ---- 自动发现加固（发布页脚本 + 健康校验 + 缓存）----

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// routedHTTPClient 把脚本里的假镜像域名路由到本机 httptest 服务；未登记的外部域名一律拒绝，保证单测不出网。
// 路由值为 nil 表示该域名"已挂"（返回 502，模拟镜像下线）。
func routedHTTPClient(routes map[string]*httptest.Server) *http.Client {
	base := &http.Transport{Proxy: nil}
	return &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		host := strings.ToLower(req.URL.Hostname())
		if server, ok := routes[host]; ok {
			if server == nil {
				return &http.Response{StatusCode: http.StatusBadGateway, Status: "502 Bad Gateway", Body: io.NopCloser(strings.NewReader("down")), Header: http.Header{}, Request: req}, nil
			}
			target, err := url.Parse(server.URL)
			if err != nil {
				return nil, err
			}
			clone := req.Clone(req.Context())
			u := *req.URL
			u.Scheme, u.Host = target.Scheme, target.Host
			clone.URL = &u
			clone.Host = req.URL.Host
			return base.RoundTrip(clone)
		}
		if host == "127.0.0.1" || host == "::1" {
			return base.RoundTrip(req)
		}
		return nil, errors.New("unexpected external host in test: " + host)
	})}
}

func TestExtractMirrorHostsFromPublishPageAndScript(t *testing.T) {
	html := `<!doctype html><html><head><script src="publish.js"></script>
<script async src="https://www.googletagmanager.com/gtag/js?id=G-X"></script></head>
<body><a href="https://huangguoai.com">old</a><a href="https://huangguo88.pages.dev">mirror</a></body></html>`
	got := extractMirrorHosts(html)
	if len(got) != 1 || got[0] != "https://huangguoai.com" {
		t.Fatalf("HTML hosts=%v, want only old domain (publish pages/analytics excluded)", got)
	}
	scripts := releaseScriptURLs("https://huangguotv.github.io/", html)
	if len(scripts) != 1 || scripts[0] != "https://huangguotv.github.io/publish.js" {
		t.Fatalf("scripts=%v, want same-origin publish.js only (analytics excluded)", scripts)
	}
	js := `
const PERMANENT_DOMAINS = [
  { name: 'main', url: 'https://huangguoai.com' },
  { name: 'permanent', url: 'https://succ.yyzzabcd.cc' },
];
const SPEED_LINES = [
  { name: 'line01', url: 'https://aa11.fsiczmhnrk.cc' },
  { name: 'line02', url: 'https://bb22.rrnmegwguz.cc' },
  { name: 'line03', url: 'https://d2f1636icqru0f.cloudfront.net' },
];
const PUBLISH_MIRRORS = [ { url: 'https://huangguo88.pages.dev' }, { url: 'https://huangguotv.gitlab.io' } ];
const OFFICIAL_CHANNELS = [ { link: 'https://t.me/huangguofans' }, { link: 'https://x.com/huangguoai' }, { link: 'https://www.youtube.com/@huangguoai' } ];
// 邮箱 huangguoaiai@gmail.com 等普通文本不是 http(s) 链接，不会成为候选
`
	hosts := extractMirrorHosts(js)
	want := []string{"https://huangguoai.com", "https://succ.yyzzabcd.cc", "https://aa11.fsiczmhnrk.cc", "https://bb22.rrnmegwguz.cc", "https://d2f1636icqru0f.cloudfront.net"}
	if len(hosts) != len(want) {
		t.Fatalf("script hosts=%v, want %v", hosts, want)
	}
	for i := range want {
		if hosts[i] != want[i] {
			t.Fatalf("script hosts[%d]=%q want %q", i, hosts[i], want[i])
		}
	}
	for _, h := range []string{"aa11.fsiczmhnrk.cc", "xee7.fsiczmhnrk.cc", "d2f1636icqru0f.cloudfront.net"} {
		if !isHuangguoAIMirrorHost(h) {
			t.Fatalf("%s should be recognized as mirror host for URL source mapping", h)
		}
	}
	if isHuangguoAIMirrorHost("succ.yyzzabcd.cc") {
		t.Fatal("unknown new domain should still be usable via discovered cache, not host-suffix hardcoding")
	}
}

// 真实 HTTP 校验路径（本机环回）：只有 HTTP 200 且 status=1 的轻量列表响应才算健康。
func TestHuangguoAIProbeMirrorValidatesResponse(t *testing.T) {
	var gotPath, gotFlag string
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotFlag = r.URL.RequestURI(), r.Header.Get("X-HG-Public-JSON")
		io.WriteString(w, `{"status":1,"msg":"","data":{"items":[],"pagination":{"page":1,"pages":1,"total":1}}}`)
	}))
	t.Cleanup(healthy.Close)
	statusZero := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"status":0,"msg":"busy"}`) }))
	t.Cleanup(statusZero.Close)
	htmlBody := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `<html>parked</html>`) }))
	t.Cleanup(htmlBody.Close)
	serverErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	t.Cleanup(serverErr.Close)
	tooBig := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":1,"data":"` + strings.Repeat("x", 300<<10) + `"}`))
	}))
	t.Cleanup(tooBig.Close)
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	for _, tc := range []struct {
		name, base string
		want       bool
	}{
		{"healthy", healthy.URL, true},
		{"status zero", statusZero.URL, false},
		{"html 200", htmlBody.URL, false},
		{"http 502", serverErr.URL, false},
		{"oversized", tooBig.URL, false},
		{"connection refused", closedURL, false},
	} {
		d := &Downloader{cfg: Config{}, providerHosts: map[string]string{}}
		c := newHuangguoAIClient(d)
		c.httpClient = &http.Client{Transport: &http.Transport{Proxy: nil}}
		if got := c.probeMirror(context.Background(), tc.base); got != tc.want {
			t.Fatalf("%s: probe=%v want %v", tc.name, got, tc.want)
		}
	}
	if gotPath != "/api/videos?sort=hot&page=1&size=1" || gotFlag != "1" {
		t.Fatalf("probe request path=%q flag=%q", gotPath, gotFlag)
	}
}

func TestHuangguoAIDiscoveryUsesScriptHostsAndPersistsCache(t *testing.T) {
	var jsHits, apiHits, pageHits atomic.Int32
	// 旧域名（HTML 里只有它）与一个假新域已挂；两个健康新域只出现在 publish.js 里。
	newHealthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/videos" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		apiHits.Add(1)
		io.WriteString(w, `{"status":1,"msg":"","data":{"items":[{"id":12,"title":"发现后的短剧","episode_count":3}],"pagination":{"page":1,"pages":1,"total":1}}}`)
	}))
	t.Cleanup(newHealthy.Close)
	newListPage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/videos" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		io.WriteString(w, `{"status":1,"msg":"","data":{"items":[],"pagination":{"page":1,"pages":1,"total":0}}}`)
	}))
	t.Cleanup(newListPage.Close)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			pageHits.Add(1)
			io.WriteString(w, `<!doctype html><html><head><script src="publish.js"></script></head><body><a href="https://old.example.test">旧域</a></body></html>`)
		case "/publish.js":
			jsHits.Add(1)
			// 顺序：先一个已挂的假新域（必须被过滤），再两个返回 status=1 的健康域（响应列表但空数据也算健康）。
			io.WriteString(w, "const SPEED_LINES=[{url:'https://mock-broken.example.test'},{url:'https://mock-healthy.example.test'},{url:'https://mock-list.example.test'}];")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(page.Close)
	routes := map[string]*httptest.Server{
		"mock-broken.example.test":  nil,
		"mock-healthy.example.test": newHealthy,
		"mock-list.example.test":    newListPage,
		"old.example.test":          nil,
		"mock-down-a.example.test":  nil,
		"mock-down-b.example.test":  nil,
	}
	healthyBase := "https://mock-healthy.example.test"
	listBase := "https://mock-list.example.test"
	dataDir := t.TempDir()
	d := &Downloader{cfg: Config{dataDir: dataDir}, providerHosts: map[string]string{}, proxyRouter: &proxyRouter{}}
	c := newHuangguoAIClient(d)
	c.mirrors = []string{"https://mock-down-a.example.test", "https://mock-down-b.example.test"}
	c.releasePages = []string{page.URL + "/"}
	c.httpClient = routedHTTPClient(routes)

	items, more, err := c.fetchList(context.Background(), 1, "")
	if err != nil || len(items) != 1 || items[0].Title != "发现后的短剧" || more {
		t.Fatalf("fetchList after discovery items=%+v more=%v err=%v", items, more, err)
	}
	if pageHits.Load() != 1 || jsHits.Load() != 1 {
		t.Fatalf("page hits=%d js hits=%d, want exactly 1 each", pageHits.Load(), jsHits.Load())
	}
	if apiHits.Load() < 2 {
		t.Fatalf("api hits=%d, want probe + list fetch on the discovered healthy host", apiHits.Load())
	}
	// 已挂的假新域不应进入缓存，也不能被优先使用；健康的新域名按脚本顺序排在最前且只记一次。
	c.d.providerMu.Lock()
	discovered := append([]string(nil), c.d.discoveredProviderHosts[sourceHuangguoAI]...)
	preferred := c.d.providerHosts[sourceHuangguoAI]
	c.d.providerMu.Unlock()
	if len(discovered) != 2 || discovered[0] != healthyBase || discovered[1] != listBase {
		t.Fatalf("discovered=%v, want healthy first (fake 500 host must be dropped)", discovered)
	}
	if preferred != healthyBase {
		t.Fatalf("preferred=%q want %q", preferred, healthyBase)
	}
	raw, readErr := os.ReadFile(filepath.Join(dataDir, huangguoAIMirrorCacheFile))
	if readErr != nil {
		t.Fatalf("cache file: %v", readErr)
	}
	var cache huangguoAIMirrorCache
	if json.Unmarshal(raw, &cache) != nil || len(cache.Hosts) != 2 || cache.Hosts[0] != healthyBase || cache.Hosts[1] != listBase {
		t.Fatalf("cache content=%s", raw)
	}
	if time.Since(cache.UpdatedAt) > time.Minute || cache.UpdatedAt.IsZero() {
		t.Fatalf("cache timestamp=%v", cache.UpdatedAt)
	}

	// "重启"：全新 Downloader、空运行期状态、同一数据目录 —— 缓存域名必须排在默认镜像之前，且不访问网络就能列出候选。
	d2 := &Downloader{cfg: Config{dataDir: dataDir}, providerHosts: map[string]string{}}
	c2 := newHuangguoAIClient(d2)
	c2.mirrors = []string{"https://mock-down-a.example.test", "https://mock-down-b.example.test"}
	cands := c2.candidates(context.Background())
	if len(cands) != 4 || cands[0] != healthyBase || cands[1] != listBase {
		t.Fatalf("candidates after restart=%v, want cached healthy hosts before built-in defaults", cands)
	}
	for _, cand := range cands {
		if cand == "https://mock-broken.example.test" {
			t.Fatalf("unhealthy host must not be cached: %v", cands)
		}
	}
	// 重启后请求直接走缓存里的首选健康域，不需要再抓发布页/脚本。
	c2.httpClient = routedHTTPClient(routes)
	if items, _, err := c2.fetchList(context.Background(), 1, ""); err != nil || len(items) != 1 {
		t.Fatalf("fetch after restart items=%v err=%v", items, err)
	}
	if pageHits.Load() != 1 || jsHits.Load() != 1 {
		t.Fatalf("restart must reuse cache without discovery: page=%d js=%d", pageHits.Load(), jsHits.Load())
	}
}

func TestHuangguoAIDiscoveryOnlyWhenAllCandidatesFail(t *testing.T) {
	var pageHits atomic.Int32
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { pageHits.Add(1); w.WriteHeader(http.StatusNotFound) }))
	t.Cleanup(page.Close)
	good := httptest.NewServer(huangguoAIFixtureHandler(t))
	t.Cleanup(good.Close)
	dataDir := t.TempDir()
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	dead.Close()

	// 候选里已有可用的（第 2 个）：不触发发现、不抓发布页。
	d := &Downloader{cfg: Config{dataDir: dataDir}, providerHosts: map[string]string{}, proxyRouter: &proxyRouter{}}
	c := newHuangguoAIClient(d)
	c.mirrors = []string{dead.URL, good.URL}
	c.releasePages = []string{page.URL + "/"}
	c.httpClient = &http.Client{Transport: &http.Transport{Proxy: nil}}
	items, _, err := c.fetchList(context.Background(), 1, "")
	if err != nil || len(items) != 1 {
		t.Fatalf("healthy fallback: items=%v err=%v", items, err)
	}
	if pageHits.Load() != 0 {
		t.Fatalf("discovery must not run when a candidate succeeded, page hits=%d", pageHits.Load())
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, huangguoAIMirrorCacheFile)); !os.IsNotExist(statErr) {
		t.Fatalf("no cache should be written without discovery (err=%v)", statErr)
	}
}

func TestHuangguoAIDiscoveryNoHealthyCandidateAndCooldown(t *testing.T) {
	var pageHits, jsHits atomic.Int32
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			pageHits.Add(1)
			io.WriteString(w, `<html><head><script src="/publish.js"></script></head></html>`)
		case "/publish.js":
			jsHits.Add(1)
			io.WriteString(w, "const SPEED_LINES=[{url:'https://mock-dead-new.example.test'}];")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(page.Close)
	routes := map[string]*httptest.Server{
		"mock-down-default.example.test": nil,
		"mock-dead-new.example.test":     nil,
	}
	dataDir := t.TempDir()
	d := &Downloader{cfg: Config{dataDir: dataDir}, providerHosts: map[string]string{}, proxyRouter: &proxyRouter{}}
	c := newHuangguoAIClient(d)
	c.mirrors = []string{"https://mock-down-default.example.test"}
	c.releasePages = []string{page.URL + "/"}
	c.httpClient = routedHTTPClient(routes)
	_, _, err := c.fetchList(context.Background(), 1, "")
	// 只有 API 候选计入"已尝试"；发现阶段探活失败的域名不冒充可用候选。
	if err == nil || !strings.Contains(err.Error(), "已尝试 1 个候选") {
		t.Fatalf("want clear error counting API candidates tried (1), got %v", err)
	}
	if pageHits.Load() != 1 || jsHits.Load() != 1 {
		t.Fatalf("page=%d js=%d, want 1/1 (script hosts probed, not the HTML-only path)", pageHits.Load(), jsHits.Load())
	}
	// 冷却期内再次失败：复用本轮结果，不重复抓发布页/脚本。
	if _, _, err2 := c.fetchList(context.Background(), 1, ""); err2 == nil {
		t.Fatal("second attempt should still fail while all mirrors are dead")
	}
	if pageHits.Load() != 1 || jsHits.Load() != 1 {
		t.Fatalf("cooldown violated: page=%d js=%d", pageHits.Load(), jsHits.Load())
	}
	cache := c.loadMirrorCache()
	if len(cache) != 0 {
		t.Fatalf("failed candidates must not be cached, got %v", cache)
	}
}

func TestHuangguoAIMirrorCacheExpiryAndSanitization(t *testing.T) {
	dataDir := t.TempDir()
	d := &Downloader{cfg: Config{dataDir: dataDir}, providerHosts: map[string]string{}}
	c := newHuangguoAIClient(d)
	path := filepath.Join(dataDir, huangguoAIMirrorCacheFile)

	write := func(hosts []string, at time.Time) {
		body, _ := json.Marshal(huangguoAIMirrorCache{Hosts: hosts, UpdatedAt: at})
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// 过期缓存：不采用。
	write([]string{"https://stale.example.test"}, time.Now().Add(-huangguoAIMirrorCacheTTL-time.Minute))
	if got := c.loadMirrorCache(); len(got) != 0 {
		t.Fatalf("expired cache should be ignored, got %v", got)
	}
	// 未来时间（时钟回拨）：不采用。
	write([]string{"https://future.example.test"}, time.Now().Add(time.Hour))
	if got := c.loadMirrorCache(); len(got) != 0 {
		t.Fatalf("future-dated cache should be ignored, got %v", got)
	}
	// 坏文件：不采用且不崩。
	if err := os.WriteFile(path, []byte("{not-json"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := c.loadMirrorCache(); len(got) != 0 {
		t.Fatalf("corrupt cache should be ignored, got %v", got)
	}
	// 合法缓存：规范化、去重、上限，且丢弃非 http(s) / 带凭据的条目。
	var many []string
	many = append(many, "https://good.example.test/", "HTTPS://GOOD.example.test", "ftp://bad.example.test", "https://user:pass@evil.example.test", "http://127.0.0.1:9/")
	for i := 0; i < 40; i++ {
		many = append(many, "https://m"+strconv.Itoa(i)+".example.test")
	}
	write(many, time.Now())
	got := c.loadMirrorCache()
	if len(got) != huangguoAIMirrorCacheMax || got[0] != "https://good.example.test" || got[1] != "http://127.0.0.1:9" {
		t.Fatalf("sanitized cache len=%d head=%v", len(got), got[:min(3, len(got))])
	}
	for _, h := range got {
		if strings.Contains(h, "bad.example.test") || strings.Contains(h, "evil.example.test") || strings.Contains(h, "user:pass") {
			t.Fatalf("unsafe cache entry kept: %v", got)
		}
	}
	// 显式配置地址（测试夹具/高级设置）时：既不读缓存，也不写缓存。
	dCfg := &Downloader{cfg: Config{dataDir: dataDir, HuangguoAIURL: "https://fixture.example.test"}, providerHosts: map[string]string{}}
	cCfg := newHuangguoAIClient(dCfg)
	if got := cCfg.candidates(context.Background()); len(got) != 1 || got[0] != "https://fixture.example.test" {
		t.Fatalf("configured candidates=%v", got)
	}
	if cCfg.mirrorCachePath() != "" || cCfg.discoverMirrors(context.Background()) != nil {
		t.Fatal("configured client must neither read/write cache nor discover")
	}
}
