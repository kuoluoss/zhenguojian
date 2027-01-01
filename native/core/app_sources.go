package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type nativeSourceTask struct {
	cancel context.CancelFunc
}

// isLanguoPageMissing 蓝果相邻历史页返回 404 表示站点的分页已翻到底（站点只有有限页），
// 不是站点整体不可用。首页 404 仍照常报错。
func isLanguoPageMissing(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "languodrama.com") && strings.Contains(text, "404")
}

type nativeSourceRecord struct {
	Operation       string               `json:"operation"`
	Running         bool                 `json:"running"`
	Stage           string               `json:"stage"`
	Completed       int                  `json:"completed"`
	Total           int                  `json:"total"`
	Added           int                  `json:"added"`
	Error           string               `json:"error,omitempty"`
	Notice          string               `json:"notice,omitempty"`
	AccessError     string               `json:"accessError,omitempty"`
	NeedsSave       bool                 `json:"needsSave,omitempty"`
	StartedAt       time.Time            `json:"startedAt"`
	FinishedAt      time.Time            `json:"finishedAt"`
	RetryAt         time.Time            `json:"retryAt"`
	Health          *nativeSourceHealth  `json:"health,omitempty"`
	MetadataChecked map[string]time.Time `json:"metadataChecked,omitempty"`
	MetadataRetryAt map[string]time.Time `json:"metadataRetryAt,omitempty"`
	MetadataCursor  string               `json:"metadataCursor,omitempty"`
}

type nativeSourceStatus struct {
	UnknownVIP   int                 `json:"unknownVip"`
	Source       string              `json:"source"`
	Count        int                 `json:"count"`
	Page         int                 `json:"page"`
	HasMore      bool                `json:"hasMore"`
	UpdatedAt    time.Time           `json:"updatedAt"`
	Operation    string              `json:"operation"`
	Running      bool                `json:"running"`
	Stage        string              `json:"stage"`
	Completed    int                 `json:"completed"`
	Total        int                 `json:"total"`
	Added        int                 `json:"added"`
	Error        string              `json:"error,omitempty"`
	Notice       string              `json:"notice,omitempty"`
	AccessError  string              `json:"accessError,omitempty"`
	StorageError string              `json:"storageError,omitempty"`
	StartedAt    time.Time           `json:"startedAt"`
	FinishedAt   time.Time           `json:"finishedAt"`
	RetryAt      time.Time           `json:"retryAt"`
	Health       *nativeSourceHealth `json:"health,omitempty"`
}

// hasPlaceholderTitles 扫描已缓存剧库，判断是否存在需要修复的占位标题。
//
// 供 App 启动时调用：命中则立即触发一轮站源更新，让旧数据自愈；
// 未命中则维持原来的延迟更新策略，不额外增加网络开销。
func (engine *nativeEngine) hasPlaceholderTitles() map[string]any {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	count := 0
	sources := map[string]int{}
	for source, items := range engine.catalogs {
		for _, drama := range items {
			if !sourceNeedsTitleRepair(drama) {
				continue
			}
			count++
			if index := strings.Index(source, "|"); index >= 0 {
				source = source[:index]
			}
			sources[source]++
		}
	}
	return map[string]any{"needsRepair": count > 0, "count": count, "sources": sources}
}

// sourceNeedsTitleRepair 判断该剧的标题是否是解析失败留下的占位名。
//
// 目前只有蓝果会写入「蓝果短剧 + 编号」这种占位标题（旧版解析缺陷）。
// 命中时应绕过「24 小时内已检查」的跳过规则，强制重新走一次详情解析，
// 让升级后的用户不必清空剧库也能修正旧数据。
func sourceNeedsTitleRepair(drama nativeDrama) bool {
	if canonicalProviderSource(drama.Source) != sourceLanguo {
		return false
	}
	return languoTitleIsPlaceholder(drama.Title)
}
func (engine *nativeEngine) lockSourceCatalog(ctx context.Context, source string) (func(), error) {
	engine.sourceCatalogMu.Lock()
	if engine.sourceCatalogs == nil {
		engine.sourceCatalogs = map[string]chan struct{}{}
	}
	gate := engine.sourceCatalogs[source]
	if gate == nil {
		gate = make(chan struct{}, 1)
		engine.sourceCatalogs[source] = gate
	}
	engine.sourceCatalogMu.Unlock()
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (engine *nativeEngine) loadSourceRecords() {
	engine.sourceRecords = map[string]nativeSourceRecord{}
	engine.sourceTasks = map[string]*nativeSourceTask{}
	path := filepath.Join(engine.directory, "sources.json")
	info, err := os.Stat(path)
	if err != nil || info.Size() > nativeSourceMaxBytes {
		return
	}
	body, err := os.ReadFile(path)
	var records map[string]nativeSourceRecord
	if err != nil || json.Unmarshal(body, &records) != nil {
		return
	}
	for source, record := range records {
		if !isHuangguoProviderSource(source) {
			continue
		}
		if record.Running {
			record.Running = false
			record.Stage = "任务已中断"
			record.Error = "上次任务未完成，已保留已更新内容，可重新开始"
		}
		if record.NeedsSave {
			record.NeedsSave = false
			record.Stage = "上次保存未完成"
			record.Error = "已恢复可读取的缓存，请重新更新"
			for key, state := range engine.catalogStates {
				if key == source || strings.HasPrefix(key, source+"|") {
					state.UpdatedAt = time.Time{}
					engine.catalogStates[key] = state
				}
			}
		}
		// 旧版本把「已更新一批，可继续更新剩余内容」等中性提示写进了 error；
		// 以及把播放/详情取流错误写进了站源任务记录。启动时把这两类迁移到各自字段。
		if record.Error == batchContinueNotice {
			record.Notice, record.Error = batchContinueNotice, ""
		}
		if record.AccessError == "" && record.Error != "" && (record.Stage == "访问失败" || record.Stage == "已完成") {
			record.AccessError, record.Error = record.Error, ""
		}
		engine.sourceRecords[source] = record
	}
}

const batchContinueNotice = "已更新一批，可继续更新剩余内容"

func (engine *nativeEngine) saveSourceRecordsLocked() error {
	body, err := json.Marshal(engine.sourceRecords)
	if err == nil && len(body) > nativeSourceMaxBytes {
		err = errNativeSourceLimit
	}
	if err == nil {
		err = writeNativeCacheFile(filepath.Join(engine.directory, "sources.json"), body)
	}
	engine.sourceSaveError = nativeSaveError("站源任务记录", err)
	return engine.sourceSaveError
}

func (engine *nativeEngine) sourceStatus(source string) nativeSourceStatus {
	source = canonicalProviderSource(source)
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return engine.sourceStatusLocked(source)
}

func (engine *nativeEngine) sourceStatusLocked(source string) nativeSourceStatus {
	record := engine.sourceRecords[source]
	state, found := engine.catalogStates[source]
	warning := engine.storageWarningLocked()
	stage := record.Stage
	unknownVIP := 0
	if source == sourceHuangdou {
		for _, drama := range engine.catalogs[source] {
			if drama.VIP == nil {
				unknownVIP++
			}
		}
	}
	if warning != "" && !record.Running && stage == "已完成" {
		stage = "等待保存"
	}
	hasMore := !found || state.HasMore
	if source == sourceHuangdou {
		// 已停用的站源没有“可继续加载”的下一页，避免一键全部更新对它空转。
		hasMore = false
	}
	return nativeSourceStatus{Source: source, Count: len(engine.catalogs[source]), UnknownVIP: unknownVIP, Page: max(1, state.Page), HasMore: hasMore,
		UpdatedAt: state.UpdatedAt, Operation: record.Operation, Running: record.Running, Stage: stage,
		Completed: record.Completed, Total: record.Total, Added: record.Added, Error: record.Error,
		Notice: record.Notice, AccessError: record.AccessError,
		StorageError: warning,
		StartedAt:    record.StartedAt, FinishedAt: record.FinishedAt, RetryAt: record.RetryAt, Health: record.Health}
}

func (engine *nativeEngine) changeSourceRecord(source string, change func(*nativeSourceRecord)) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.sourceRecords == nil {
		engine.sourceRecords = map[string]nativeSourceRecord{}
	}
	record := engine.sourceRecords[source]
	change(&record)
	engine.sourceRecords[source] = record
	engine.saveSourceRecordsLocked()
}

func (engine *nativeEngine) startSourceTask(source, operation string, drama nativeDrama) (nativeSourceStatus, error) {
	source = canonicalProviderSource(source)
	if !nativeSourceAvailable(source) {
		return nativeSourceStatus{}, errNativeBuildSource
	}
	switch operation {
	case "update", "more", "metadata", "vipMetadata", "check", "checkCatalog", "retrySave":
	default:
		return nativeSourceStatus{}, errors.New("无效的站源操作")
	}
	if operation == "vipMetadata" && source != sourceHuangdou {
		return nativeSourceStatus{}, errors.New("当前站源不需要补齐 VIP 资料")
	}
	if source == sourceHuangdou {
		// 黄豆上游入口已失效（2026-12-29 确认）：停用该站源，不再发起网络请求，
		// 也不再把“未完成”红字留在每轮更新里。保留已知记录供历史数据展示。
		engine.changeSourceRecord(source, func(record *nativeSourceRecord) {
			now := time.Now()
			record.Operation, record.Running, record.Stage = operation, false, "已停用"
			record.Completed, record.Total, record.Added = 0, 0, 0
			record.Error, record.Notice = "", "黄豆上游入口已失效，该站源已停用"
			record.StartedAt, record.FinishedAt = now, now
			record.RetryAt = time.Time{}
		})
		return engine.sourceStatus(source), nil
	}
	if drama.ID != "" && (!nativeDramaAvailable(drama) || sourceFromDramaID(drama.ID) != source) {
		return nativeSourceStatus{}, errNativeBuildSource
	}
	if operation == "retrySave" {
		return engine.retrySourceSave(source), nil
	}
	engine.mu.Lock()
	if engine.sourceTasks == nil {
		engine.sourceTasks = map[string]*nativeSourceTask{}
	}
	if task := engine.sourceTasks[source]; task != nil {
		status := engine.sourceStatusLocked(source)
		engine.mu.Unlock()
		return status, nil
	}
	if engine.sourceRecords == nil {
		engine.sourceRecords = map[string]nativeSourceRecord{}
	}
	previous := engine.sourceRecords[source]
	if time.Now().Before(previous.RetryAt) {
		engine.mu.Unlock()
		return nativeSourceStatus{}, fmt.Errorf("站源暂时暂停请求，请在 %d 秒后重试", max(1, int(time.Until(previous.RetryAt).Seconds()+.999)))
	}
	// 任务超时时长按操作类型区分。
	//
	// 资料补齐（metadata / vipMetadata）从「每批 4 部」改为「一次补齐全部缺失项」，
	// 大库（黄豆 90 部、黄果旧版 95 部）即使并发也要跑几分钟，
	// 10 分钟不够时会被中断并显示「可继续更新」，体验上仍是「永远在更新」。
	// 这里给它更长的窗口，让一轮能真正跑完；并发度仍由 requestLimiter 控制，
	// 不会因为窗口变长而增加请求压力。
	taskTimeout := 10 * time.Minute
	if operation == "metadata" || operation == "vipMetadata" || operation == "update" {
		taskTimeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), taskTimeout)
	task := &nativeSourceTask{cancel: cancel}
	engine.sourceTasks[source] = task
	previous.Operation, previous.Running, previous.Stage = operation, true, "准备中"
	previous.Completed, previous.Total, previous.Added = 0, 0, 0
	previous.NeedsSave = false
	previous.AccessError = ""
	previous.Error, previous.Notice, previous.StartedAt, previous.FinishedAt, previous.RetryAt = "", "", time.Now(), time.Time{}, time.Time{}
	engine.sourceRecords[source] = previous
	engine.saveSourceRecordsLocked()
	status := engine.sourceStatusLocked(source)
	engine.mu.Unlock()
	go engine.runSourceTask(ctx, source, operation, drama, task)
	return status, nil
}

func (engine *nativeEngine) cancelSourceTask(source string) nativeSourceStatus {
	source = canonicalProviderSource(source)
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if task := engine.sourceTasks[source]; task != nil {
		task.cancel()
		record := engine.sourceRecords[source]
		record.Stage = "正在停止"
		engine.sourceRecords[source] = record
	}
	return engine.sourceStatusLocked(source)
}

func (engine *nativeEngine) runSourceTask(ctx context.Context, source, operation string, drama nativeDrama, task *nativeSourceTask) {
	var err error
	defer func() {
		if recover() != nil {
			err = errors.New("站源任务处理失败，已保留缓存")
		}
		// 必须在取消任务上下文之前取样：task.cancel() 会让 ctx.Err() 变成 context.Canceled，
		// 之后无法再区分「任务自身到期」与「某次请求的独立超时」。
		taskCtxErr := ctx.Err()
		task.cancel()
		engine.mu.Lock()
		defer engine.mu.Unlock()
		if flushErr := engine.flushCatalogPendingLocked(); flushErr != nil && err == nil {
			err = flushErr
		}
		delete(engine.sourceTasks, source)
		record := engine.sourceRecords[source]
		record.Running, record.FinishedAt = false, time.Now()
		record.Notice, record.Error = "", ""
		record.Stage = "已完成"
		if err != nil {
			var persistence *nativePersistenceError
			var backoff *requestBackoff
			var unavailable *metadataUnavailableError
			switch {
			case errors.Is(err, context.Canceled):
				record.Stage = "已停止"
				record.Notice = "已保留更新内容，可稍后继续"
			case taskCtxErr == context.DeadlineExceeded && (operation == "update" || operation == "more"):
				// 只有任务自身到期才按分批续跑处理；任何单条请求的超时都属于失败，不能被当作正常提示。
				record.Stage = "可继续更新"
				record.Notice = batchContinueNotice
			case errors.As(err, &persistence):
				record.NeedsSave, record.Error = engine.catalogSaveError != nil, ""
				record.Stage = "已保存，可继续更新"
				if record.NeedsSave {
					record.Stage = "等待保存"
					record.Error = publicError(err).Error()
				}
			case errors.As(err, &unavailable):
				// 单条资料在源头已下架（404）属于长尾缺失，不代表本轮更新失败。
				record.Stage = "已完成"
				record.Notice = unavailable.Error()
			default:
				record.Stage, record.Error = "未完成", publicError(err).Error()
			}
			if errors.As(err, &backoff) {
				record.RetryAt = backoff.until
			}
		}
		engine.sourceRecords[source] = record
		engine.saveSourceRecordsLocked()
	}()
	if operation == "check" || operation == "checkCatalog" {
		err = engine.checkSource(ctx, source, drama, operation == "check")
	} else {
		ctx = context.WithValue(ctx, backgroundCatalogKey{}, true)
		err = engine.updateSourceWithRetry(ctx, source, operation)
	}
}

const (
	sourceUpdateTransientRetries = 2
	sourceRetryMinRemaining      = 2 * time.Minute
)

// updateSourceWithRetry 在整轮更新因瞬时网络错误失败时重新跑一轮。
// 入口请求与单条资料请求本身已有重试；这里覆盖“多次请求后仍被 reset/超时”的整轮网络抖动。
func (engine *nativeEngine) updateSourceWithRetry(ctx context.Context, source, operation string) error {
	err := engine.updateSource(ctx, source, operation)
	if operation != "update" || err == nil || ctx.Err() != nil || !isTransientSourceError(err) {
		return err
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) < sourceRetryMinRemaining {
		return err
	}
	for attempt := 1; attempt <= sourceUpdateTransientRetries; attempt++ {
		engine.recordSourceRetry(source, "warning", "source.update_retry", attempt, err)
		engine.changeSourceRecord(source, func(record *nativeSourceRecord) {
			record.Stage = fmt.Sprintf("网络不稳定，正在重试（%d/%d）", attempt, sourceUpdateTransientRetries)
		})
		select {
		case <-time.After(time.Duration(attempt) * 3 * time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = engine.updateSource(ctx, source, operation)
		if err == nil {
			engine.recordSourceRetry(source, "info", "source.update_recovered", attempt, nil)
			return nil
		}
		if ctx.Err() != nil {
			engine.recordSourceRetry(source, "warning", "source.update_retry_interrupted", attempt, err)
			return err
		}
		if !isTransientSourceError(err) {
			engine.recordSourceRetry(source, "error", "source.update_retry_stopped", attempt, err)
			return err
		}
	}
	engine.recordSourceRetry(source, "error", "source.update_retry_exhausted", sourceUpdateTransientRetries, err)
	return err
}

func (engine *nativeEngine) recordSourceRetry(source, level, event string, attempt int, err error) {
	if engine.downloader == nil || engine.downloader.diagnostics == nil {
		return
	}
	message := ""
	if err != nil {
		message = publicError(err).Error()
	}
	engine.downloader.recordDiagnostic(diagnosticEvent{
		Level: level, Event: event, Source: source, Attempt: attempt, Message: message,
	})
}

func isTransientSourceError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var backoff *requestBackoff
	if errors.As(err, &backoff) {
		return false
	}
	var persistence *nativePersistenceError
	if errors.As(err, &persistence) {
		return false
	}
	var unavailable *huangdouUnavailableError
	if errors.As(err, &unavailable) {
		return false
	}
	var metadataFailureError *metadataFailure
	if errors.As(err, &metadataFailureError) {
		return false
	}
	var metadataUnavailable *metadataUnavailableError
	if errors.As(err, &metadataUnavailable) {
		return false
	}
	var statusErr *catalogHTTPStatusError
	if errors.As(err, &statusErr) {
		return statusErr.status == http.StatusRequestTimeout || statusErr.status == http.StatusTooManyRequests || statusErr.status >= 500
	}
	text := strings.ToLower(err.Error())
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	for _, needle := range []string{
		"connection reset", "connection refused", "broken pipe", "unexpected eof",
		"timeout", "deadline exceeded", "no such host", "network is unreachable",
		"tls handshake", "temporarily unavailable", "connection aborted",
		"server closed idle connection", "eof",
	} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func (engine *nativeEngine) updateSource(ctx context.Context, source, operation string) error {
	before := engine.nativeCached(source)
	count := len(before.Items)
	defer func() {
		after := len(engine.nativeCached(source).Items)
		engine.changeSourceRecord(source, func(record *nativeSourceRecord) { record.Added = max(0, after-count) })
	}()
	if operation == "update" {
		engine.changeSourceRecord(source, func(record *nativeSourceRecord) { record.Stage = "查找新剧" })
		page, err := engine.nativeCatalog(ctx, nativeInput{Source: source, Page: 1, Force: true})
		if err != nil {
			return err
		}
		// 第一页失败只用持久化错误判定。
		// 旧实现「有 Warning 就 return」会把「已更新一批，可继续更新剩余内容」
		// 这类正常提示当成失败，导致后面的分页循环根本没机会执行，
		// 大库永远停在 20 部（黄剧实测 4882 部只能拉到第 1 页）。
		if page.saveError != nil {
			return page.saveError
		}
		// 第一页完全没有条目才算真失败（站点不可达或解析全挂）。
		if len(page.Items) == 0 && page.Warning != "" {
			return errors.New(page.Warning)
		}
	}
	// 连续加载历史分页。
	//
	// 旧实现每轮只加载 1 页，大库（黄剧 4882 部、每页 20 部）要 245 轮才能拉完，
	// 界面永远停在「可继续更新」，用户感觉更新永远做不完。
	// 现在改为在单轮内连续向后翻页，直到：没有更多 / 触达单轮页数上限 / ctx 结束。
	//
	// 上限存在的意义：一次网络中断不至于让整轮白跑，也避免单次任务占用过久；
	// 触达上限后记录仍保留 hasMore，下一轮从断点继续。
	if operation == "update" || operation == "more" {
		engine.changeSourceRecord(source, func(record *nativeSourceRecord) { record.Stage = "继续加载历史分页" })
		const maxCatalogPagesPerRound = 60
		for loaded := 0; loaded < maxCatalogPagesPerRound; loaded++ {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			current := engine.nativeCached(source)
			if !current.HasMore {
				break
			}
			next := current.Page + 1
			if len(current.Items) == 0 {
				next = 1
			}
			page, err := engine.nativeCatalog(ctx, nativeInput{Source: source, Page: next, Force: true})
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if next > 1 && source == sourceLanguo && isLanguoPageMissing(err) {
					engine.markCatalogTail(ctx, source)
					break
				}
				return err
			}
			// 只有持久化失败才中断（数据没存下去，继续翻页没有意义）。
			// Warning 本身不等于失败：例如「已更新一批，可继续更新剩余内容」
			// 或写盘警告都走 Warning 通道，旧实现见到 Warning 就 return，
			// 导致大库每轮只翻一页，界面长期停在「可继续更新」。
			if page.saveError != nil {
				return page.saveError
			}
			// 本页没有任何新条目时说明已到库尾（站点常返回重复数据），提前结束。
			// 注意：判断必须用「翻页前的条目数」对比，不能用 page.Items 是否为空——
			// 服务端可能重复返回同一批数据，此时 Items 非空但没有任何新增。
			if page.Page <= next && !page.HasMore {
				break
			}
		}
	}
	if operation == "more" {
		return nil
	}
	items := engine.nativeCached(source).Items
	var pending []nativeDrama
	engine.mu.Lock()
	record := engine.sourceRecords[source]
	start := 0
	for index, drama := range items {
		if drama.ID == record.MetadataCursor {
			start = index + 1
			break
		}
	}
	// 收集本轮需要补资料的条目。
	//
	// 旧实现限制「每批最多 4 部」并把详情请求串行执行，配合 10 分钟整轮上限，
	// 结果是大库（黄豆 90 部、黄果旧版 95 部）要跑二十多轮才补完，
	// 表现为「永远在更新」。现在改为一次性收集全部缺失项、并发补齐：
	// 并发度由 requestLimiter 统一控制（既限并发也限请求间隔），
	// 因此不需要在这里再做分批。
	//
	// 「缺失」的判据保持不变：缺集数 / 缺简介 / 黄豆缺 VIP 标记，
	// 加上 24 小时复查与失败退避规则。
	for scanned := 0; scanned < len(items); scanned++ {
		drama := items[(start+scanned)%len(items)]
		if operation == "vipMetadata" && drama.VIP != nil {
			continue
		}
		// 标题仍是占位名（如「蓝果短剧 991420」）时必须重新解析：
		// 这类数据由旧版解析缺陷写入，若不强制刷新会被 24 小时规则长期跳过，
		// 用户升级后看到的仍是错误剧名。
		placeholder := sourceNeedsTitleRepair(drama)
		if !placeholder && operation != "vipMetadata" && time.Since(record.MetadataChecked[drama.ID]) < 24*time.Hour {
			continue
		}
		if time.Now().Before(record.MetadataRetryAt[drama.ID]) {
			continue
		}
		if operation == "metadata" || operation == "vipMetadata" || drama.Episodes <= 0 || drama.Description == "" || source == sourceHuangdou && drama.VIP == nil {
			pending = append(pending, drama)
		}
	}
	engine.mu.Unlock()
	engine.changeSourceRecord(source, func(record *nativeSourceRecord) {
		record.Stage, record.Completed, record.Total = "补齐剧集资料", 0, len(pending)
	})
	if err := engine.enrichSourceMetadata(ctx, source, operation, pending); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}

// markCatalogTail 把已确认的末页状态落盘（hasMore=false），避免每次更新都在同一个 404 结束。
func (engine *nativeEngine) markCatalogTail(ctx context.Context, source string) {
	if ctx.Err() != nil {
		return
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	state := engine.catalogStates[source]
	if !state.HasMore {
		return
	}
	state.HasMore = false
	state.Warning = ""
	state.UpdatedAt = time.Now()
	engine.catalogStates[source] = state
	_ = engine.writeCatalogDiskLocked()
}

// metadataFailure 记录一批资料补齐里失败了多少条，以及首个失败原因（便于定位）。
type metadataFailure struct {
	count int
	first error
}

func (failure *metadataFailure) Error() string {
	return fmt.Sprintf("补齐剧集资料失败 %d 条：%v", failure.count, publicError(failure.first))
}

func (failure *metadataFailure) Unwrap() error { return failure.first }

// metadataUnavailableError 表示部分剧集资料在源头已下架（HTTP 404）。
// 这类长尾缺失不把整源标成“未完成”；数量会通过 24 小时退避自然收敛。
type metadataUnavailableError struct {
	count int
}

func (unavailable *metadataUnavailableError) Error() string {
	return fmt.Sprintf("%d 部剧集资料缺失（上游 404），已记录并稍后重试", unavailable.count)
}

func isCatalogHTTPNotFound(err error) bool {
	var statusErr *catalogHTTPStatusError
	return errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound
}

func metadataWorkers(source string) (int, time.Duration) {
	switch canonicalProviderSource(source) {
	case sourceHuangguoAI:
		return 2, 400 * time.Millisecond
	case sourceHuangdou:
		return 2, 300 * time.Millisecond
	case sourceHuangju:
		return 3, 300 * time.Millisecond
	case sourceHuangguoVideo:
		return 4, 700 * time.Millisecond
	case sourceLanguo:
		return 2, 500 * time.Millisecond
	case sourceCloudFront:
		return 2, 300 * time.Millisecond
	case sourceHongguo:
		return 2, 400 * time.Millisecond
	default:
		return 2, 300 * time.Millisecond
	}
}

// enrichSourceMetadata 按站源限定的 worker 数与发送间隔补齐资料。
// 单个条目失败不中断整批，但失败会如实返回，不再被任何一条超时掩盖成“可继续更新”。
func (engine *nativeEngine) enrichSourceMetadata(ctx context.Context, source, operation string, pending []nativeDrama) error {
	_ = operation
	if len(pending) == 0 {
		return nil
	}
	workers, interval := metadataWorkers(source)
	if workers < 1 {
		workers = 1
	}
	if workers > len(pending) {
		workers = len(pending)
	}
	var (
		failuresMu  sync.Mutex
		failure     metadataFailure
		unavailable metadataUnavailableError
		indexMu     sync.Mutex
		next        int
		completed   atomic.Int64
	)
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			if worker > 0 {
				select {
				case <-time.After(time.Duration(worker) * interval):
				case <-ctx.Done():
					return
				}
			}
			for {
				if ctx.Err() != nil {
					return
				}
				indexMu.Lock()
				if next >= len(pending) {
					indexMu.Unlock()
					return
				}
				drama := pending[next]
				next++
				indexMu.Unlock()
				engine.processMetadataDrama(ctx, source, drama, &failure, &unavailable, &failuresMu, &completed)
				if ctx.Err() != nil {
					return
				}
				select {
				case <-time.After(interval):
				case <-ctx.Done():
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	if failure.count > 0 && ctx.Err() == nil {
		return &failure
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if unavailable.count > 0 {
		return &unavailable
	}
	return nil
}

func (engine *nativeEngine) processMetadataDrama(ctx context.Context, source string, drama nativeDrama, failure *metadataFailure, unavailable *metadataUnavailableError, failureMu *sync.Mutex, completed *atomic.Int64) {
	result, err := engine.nativeDetail(ctx, drama)
	unknownVIP := false
	if err == nil {
		fresh := result.(map[string]any)["drama"].(nativeDrama)
		var metadataErr error
		if nativeNeedsExtraMetadata(fresh) {
			fresh, metadataErr = engine.nativeExtraMetadata(ctx, fresh)
		}
		unknownVIP = source == sourceHuangdou && fresh.VIP == nil
		engine.mu.Lock()
		engine.catalogs[source] = mergeNativeCatalog(engine.catalogs[source], []nativeDrama{fresh})
		for key, items := range engine.catalogs {
			if !strings.HasPrefix(key, source+"|") {
				continue
			}
			for index := range items {
				if items[index].ID == fresh.ID {
					items[index] = mergeNativeDrama(items[index], fresh)
				}
			}
		}
		err = engine.saveCatalogMetadataLocked(source, fresh)
		engine.mu.Unlock()
		if err == nil {
			err = metadataErr
		}
	}
	done := completed.Add(1)
	if err != nil && ctx.Err() == nil {
		if source == sourceHuangguoVideo && isCatalogHTTPNotFound(err) {
			failureMu.Lock()
			unavailable.count++
			failureMu.Unlock()
		} else {
			var persistence *nativePersistenceError
			failureMu.Lock()
			if !errors.As(err, &persistence) {
				failure.count++
				if failure.first == nil {
					failure.first = err
				}
			}
			failureMu.Unlock()
		}
	}
	engine.changeSourceRecord(source, func(record *nativeSourceRecord) {
		record.Completed = int(done)
		record.MetadataCursor = drama.ID
		if err == nil {
			if record.MetadataChecked == nil {
				record.MetadataChecked = map[string]time.Time{}
			}
			record.MetadataChecked[drama.ID] = time.Now()
			delete(record.MetadataRetryAt, drama.ID)
			if unknownVIP {
				if record.MetadataRetryAt == nil {
					record.MetadataRetryAt = map[string]time.Time{}
				}
				record.MetadataRetryAt[drama.ID] = time.Now().Add(5 * time.Minute)
			}
		} else if ctx.Err() == nil {
			if record.MetadataRetryAt == nil {
				record.MetadataRetryAt = map[string]time.Time{}
			}
			retry := 5 * time.Minute
			if strings.Contains(err.Error(), "404") {
				retry = 24 * time.Hour
			}
			record.MetadataRetryAt[drama.ID] = time.Now().Add(retry)
		}
	})
}
