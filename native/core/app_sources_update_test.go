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
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceUpdateSuccessClearsStaleErrors(t *testing.T) {
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Path, "/series/") {
			return sourceFixtureResponse(request, 200, `<html><head><title>合成短剧</title></head><body><div data-hls="https://media.test/synthetic.m3u8">完整资料</div></body></html>`), nil
		}
		if strings.Contains(request.URL.Path, "/videos") {
			return sourceFixtureResponse(request, 200, `<article class="video-card"><a href="/series/a" title="合成短剧"><img src="/c.png"></a></article>`), nil
		}
		return nil, errors.New("unexpected request " + request.URL.Path)
	})
	engine.catalogs[sourceHuangguoVideo] = []nativeDrama{{ID: "huangguo-video:series/old", Source: sourceHuangguoVideo, Title: "原有短剧"}}
	engine.catalogStates[sourceHuangguoVideo] = nativeCatalogState{HasMore: false}
	engine.changeSourceRecord(sourceHuangguoVideo, func(record *nativeSourceRecord) {
		record.Operation, record.Running, record.Stage = "update", true, "查找新剧"
		record.Error = "红果 App 取流失败：旧版本遗留的错误"
	})
	if _, err := engine.startSourceTask(sourceHuangguoVideo, "update", nativeDrama{}); err != nil {
		t.Fatal(err)
	}
	status := awaitSourceTask(t, engine, sourceHuangguoVideo)
	if status.Running || status.Stage != "已完成" || status.Error != "" || status.Notice != "" {
		t.Fatalf("successful update must not display stale or neutral errors, got %+v", status)
	}
}

func TestSourceRecordsMigrateNoticesAndAccessErrorsOnLoad(t *testing.T) {
	dir := t.TempDir()
	records := map[string]nativeSourceRecord{
		sourceHuangju:       {Operation: "update", Stage: "可继续更新", Error: batchContinueNotice},
		sourceHongguo:       {Operation: "update", Stage: "已完成", Error: "红果 App 取流失败：红果取流失败"},
		sourceHuangguoVideo: {Operation: "update", Stage: "访问失败", Error: "黄果 AI 暂无可用镜像（已尝试 5 个候选）：合成"},
	}
	body, _ := json.Marshal(records)
	if err := os.WriteFile(filepath.Join(dir, "sources.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	engine := &nativeEngine{directory: dir}
	engine.loadSourceRecords()
	if got := engine.sourceStatus(sourceHuangju); got.Notice != batchContinueNotice || got.Error != "" {
		t.Fatal("neutral backoff notice must not be shown as an error", got)
	}
	if got := engine.sourceStatus(sourceHongguo); got.AccessError == "" || got.Error != "" {
		t.Fatal("legacy access errors must be separated from update errors", got)
	}
	if got := engine.sourceStatus(sourceHuangguoVideo); got.AccessError == "" || got.Error != "" {
		t.Fatal("access stage failure must not remain an update error", got)
	}
}

func TestMetadataFailureIsReportedInsteadOfSwallowed(t *testing.T) {
	var calls atomic.Int32
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		if strings.Contains(request.URL.Path, "/series/") {
			return sourceFixtureResponse(request, 500, "upstream error"), nil
		}
		if strings.Contains(request.URL.Path, "/videos") {
			return sourceFixtureResponse(request, 200, `<article class="video-card"><a href="/series/a" title="合成短剧"><img src="/c.png"></a></article>`), nil
		}
		return nil, errors.New("unexpected request " + request.URL.Path)
	})
	engine.catalogs[sourceHuangguoVideo] = []nativeDrama{{ID: "huangguo-video:series/old", Source: sourceHuangguoVideo, Title: "原有短剧", Episodes: 2, Description: "已有资料"}}
	engine.catalogStates[sourceHuangguoVideo] = nativeCatalogState{HasMore: false}
	err := engine.updateSource(context.Background(), sourceHuangguoVideo, "update")
	var failure *metadataFailure
	if !errors.As(err, &failure) || failure.count == 0 || calls.Load() == 0 {
		t.Fatalf("partial metadata failure must be returned, got %v (calls=%d)", err, calls.Load())
	}
}

func TestMetadataWorkerPoolBoundsConcurrency(t *testing.T) {
	var active, peak atomic.Int32
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		current := active.Add(1)
		for {
			observed := peak.Load()
			if current <= observed || peak.CompareAndSwap(observed, current) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(time.Millisecond)
		return sourceFixtureResponse(request, 500, "upstream error"), nil
	})
	items := make([]nativeDrama, 0, 12)
	for i := 0; i < 12; i++ {
		items = append(items, nativeDrama{ID: fmt.Sprintf("huangguo-video:series/%d", i), Source: sourceHuangguoVideo, Title: "合成剧"})
	}
	engine.catalogs[sourceHuangguoVideo] = items
	err := engine.enrichSourceMetadata(context.Background(), sourceHuangguoVideo, "metadata", items)
	var failure *metadataFailure
	if !errors.As(err, &failure) || failure.count == 0 {
		t.Fatalf("500 fixture must surface as failed enrichment, got %v", err)
	}
	workers, _ := metadataWorkers(sourceHuangguoVideo)
	if got := peak.Load(); got > int32(workers) || got == 0 {
		t.Fatalf("worker pool exceeded its bound: peak=%d workers=%d", got, workers)
	}
}

func TestTaskDeadlineIsNotMistakenForMetadataFailure(t *testing.T) {
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		<-request.Context().Done()
		return nil, request.Context().Err()
	})
	engine.catalogs[sourceHuangguoVideo] = []nativeDrama{{ID: "huangguo-video:series/a", Source: sourceHuangguoVideo, Title: "合成剧 A"}}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	err := engine.enrichSourceMetadata(ctx, sourceHuangguoVideo, "update", engine.catalogs[sourceHuangguoVideo])
	var failure *metadataFailure
	if err == nil || errors.As(err, &failure) {
		t.Fatalf("a task-budget timeout should stay a task-level timeout, got %v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("task timeout should remain identifiable, got %v", err)
	}
}

func TestLanguoTailRecognitionAndMarkTail(t *testing.T) {
	if !isLanguoPageMissing(errors.New("蓝果站点访问失败：languodrama.com HTTP 404")) {
		t.Fatal("languo tail 404 was not recognised")
	}
	if isLanguoPageMissing(errors.New("蓝果站点访问失败：languodrama.com HTTP 500")) || isLanguoPageMissing(nil) {
		t.Fatal("only the 404 tail symptom is treated as the end of pages")
	}
	engine := sourceFixtureEngine(t, func(*http.Request) (*http.Response, error) { return nil, errors.New("no network in this test") })
	engine.catalogStates[sourceLanguo] = nativeCatalogState{Page: 19, HasMore: true}
	engine.markCatalogTail(context.Background(), sourceLanguo)
	if state := engine.catalogStates[sourceLanguo]; state.HasMore || state.Page != 19 {
		t.Fatalf("tail should be persisted without losing the page count: %+v", state)
	}
}

func TestRunSourceTaskDistinguishesTaskBudgetFromRequestTimeouts(t *testing.T) {
	blocked := func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded }
	engine := sourceFixtureEngine(t, blocked)
	engine.catalogs[sourceHuangguoVideo] = []nativeDrama{{ID: "huangguo-video:series/a", Source: sourceHuangguoVideo, Title: "合成剧 A", Episodes: 2, Description: "已有资料"}}
	engine.catalogStates[sourceHuangguoVideo] = nativeCatalogState{HasMore: false}

	// 1) Request-level timeout while the task budget is still alive: must be a real failure.
	engine.changeSourceRecord(sourceHuangguoVideo, func(record *nativeSourceRecord) {
		record.Operation, record.Running, record.Stage = "update", true, "查找新剧"
	})
	alive, cancelAlive := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelAlive()
	engine.runSourceTask(alive, sourceHuangguoVideo, "update", nativeDrama{}, &nativeSourceTask{cancel: cancelAlive})
	status := engine.sourceStatus(sourceHuangguoVideo)
	if status.Running || status.Stage != "未完成" || status.Error == "" || status.Notice != "" {
		t.Fatalf("request timeout must surface as a real failure, got %+v", status)
	}

	// 2) The task budget itself expiring during pagination with cached data: a neutral batch notice.
	var pages atomic.Int32
	engine.downloader.client.Transport = sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Path, "/videos") {
			pages.Add(1)
			select {
			case <-request.Context().Done():
				return nil, request.Context().Err()
			case <-time.After(80 * time.Millisecond):
			}
			return sourceFixtureResponse(request, 200, `<article class="video-card"><a href="/series/a" title="合成短剧"></a></article>`), nil
		}
		return nil, errors.New("unexpected request " + request.URL.Path)
	})
	engine.catalogs[sourceHuangguoVideo] = []nativeDrama{{ID: "huangguo-video:series/old", Source: sourceHuangguoVideo, Title: "原有短剧", Episodes: 2, Description: "已有资料"}}
	engine.catalogStates[sourceHuangguoVideo] = nativeCatalogState{Page: 1, HasMore: true}
	engine.changeSourceRecord(sourceHuangguoVideo, func(record *nativeSourceRecord) {
		record.Operation, record.Running, record.Stage = "update", true, "查找新剧"
	})
	budget, cancelBudget := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancelBudget()
	engine.runSourceTask(budget, sourceHuangguoVideo, "update", nativeDrama{}, &nativeSourceTask{cancel: cancelBudget})
	status = engine.sourceStatus(sourceHuangguoVideo)
	if status.Running || status.Error != "" || status.Notice != batchContinueNotice || status.Stage != "可继续更新" {
		t.Fatalf("task budget expiry must be a neutral notice, got %+v", status)
	}
}
