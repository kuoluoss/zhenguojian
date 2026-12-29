package core

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHuangguoVideoMetadata404IsUnavailableNotFailure(t *testing.T) {
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Path, "/series/") {
			return sourceFixtureResponse(request, 404, "missing"), nil
		}
		return nil, errors.New("unexpected request " + request.URL.Path)
	})
	items := []nativeDrama{{ID: "huangguo-video:series/gone", Source: sourceHuangguoVideo, Title: "合成剧"}}
	engine.catalogs[sourceHuangguoVideo] = items
	err := engine.enrichSourceMetadata(context.Background(), sourceHuangguoVideo, "update", items)
	var unavailable *metadataUnavailableError
	if !errors.As(err, &unavailable) || unavailable.count != 1 {
		t.Fatalf("huangguo-video metadata 404 must be reported as unavailable, got %v", err)
	}
	record := engine.sourceRecords[sourceHuangguoVideo]
	if _, ok := record.MetadataRetryAt[items[0].ID]; !ok {
		t.Fatal("metadata 404 should still be backed off for retry")
	}
}

func TestHuangguoVideoMetadata404FinishesSourceWithNotice(t *testing.T) {
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Path, "/series/") {
			return sourceFixtureResponse(request, 404, "missing"), nil
		}
		if strings.Contains(request.URL.Path, "/videos") {
			return sourceFixtureResponse(request, 200, `<article class="video-card"><a href="/series/gone" title="合成短剧"><img src="/c.png"></a></article>`), nil
		}
		return nil, errors.New("unexpected request " + request.URL.Path)
	})
	engine.catalogs[sourceHuangguoVideo] = []nativeDrama{{ID: "huangguo-video:series/gone", Source: sourceHuangguoVideo, Title: "合成短剧"}}
	engine.catalogStates[sourceHuangguoVideo] = nativeCatalogState{HasMore: false}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	engine.runSourceTask(ctx, sourceHuangguoVideo, "update", nativeDrama{}, &nativeSourceTask{cancel: cancel})
	status := engine.sourceStatus(sourceHuangguoVideo)
	if status.Running || status.Stage != "已完成" || status.Error != "" {
		t.Fatalf("a 404 metadata item must not fail the whole source, got %+v", status)
	}
	if !strings.Contains(status.Notice, "上游 404") {
		t.Fatalf("expected a neutral 404 notice, got %q", status.Notice)
	}
}

func TestTransientSourceErrorClassification(t *testing.T) {
	reset := &url.Error{Op: "Get", URL: "https://huangguoai.world/videos", Err: errors.New("read tcp [2408::1]:1->[2606::1]:443: read: connection reset by peer")}
	status404 := &catalogHTTPStatusError{host: "huangguoai.world", status: 404}
	status502 := &catalogHTTPStatusError{host: "huangguoai.world", status: 502}
	unavailable := &huangdouUnavailableError{cause: errors.New("no such host")}
	backoff := &requestBackoff{host: "example.test", status: 403, until: time.Now().Add(time.Minute)}
	if !isTransientSourceError(reset) {
		t.Fatal("connection reset should be retryable")
	}
	if !isTransientSourceError(status502) {
		t.Fatal("upstream 502 should be retryable")
	}
	for name, err := range map[string]error{
		"404": status404, "huangdou": unavailable, "backoff": backoff,
		"canceled": context.Canceled, "metadata": &metadataFailure{count: 1, first: errors.New("HTTP 500")},
		"unavailable404": &metadataUnavailableError{count: 1},
	} {
		if isTransientSourceError(err) {
			t.Fatalf("%s must not be treated as a transient source error", name)
		}
	}
}

func TestUpdateSourceRetriesAfterTransientNetworkFailure(t *testing.T) {
	var listCalls atomic.Int32
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Path, "/series/") {
			return sourceFixtureResponse(request, 200, `<html><head><title>合成短剧</title></head><body><div data-hls="https://media.test/synthetic.m3u8">完整资料</div></body></html>`), nil
		}
		if strings.Contains(request.URL.Path, "/videos") {
			if listCalls.Add(1) == 1 {
				return nil, errors.New("read tcp 10.0.0.2:52896->172.67.216.30:443: read: connection reset by peer")
			}
			return sourceFixtureResponse(request, 200, `<article class="video-card"><a href="/series/a" title="合成短剧"><img src="/c.png"></a></article>`), nil
		}
		return nil, errors.New("unexpected request " + request.URL.Path)
	})
	engine.catalogs[sourceHuangguoVideo] = []nativeDrama{{ID: "huangguo-video:old", Source: sourceHuangguoVideo, Title: "原有短剧", Episodes: 2, Description: "已有资料"}}
	engine.catalogStates[sourceHuangguoVideo] = nativeCatalogState{HasMore: false}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := engine.updateSourceWithRetry(ctx, sourceHuangguoVideo, "update"); err != nil {
		t.Fatalf("transient reset should be retried and succeed, got %v", err)
	}
	if got := listCalls.Load(); got != 2 {
		t.Fatalf("expected one retried round (2 list calls), got %d", got)
	}
	diagnostics, readErr := os.ReadFile(filepath.Join(engine.directory, "logs", "app.log"))
	if readErr != nil {
		t.Fatalf("retry diagnostics were not written: %v", readErr)
	}
	if text := string(diagnostics); !strings.Contains(text, "source.update_retry") || !strings.Contains(text, "source.update_recovered") {
		t.Fatalf("retry diagnostics missing expected events: %s", text)
	}
}

func TestLanguoNetworkHintSuggestsVPNRatherThanRequiringIt(t *testing.T) {
	hint := languoNetworkHint(errors.New("context deadline exceeded"), errors.New("read: connection reset by peer"))
	if !strings.Contains(hint, "建议开启 VPN") || strings.Contains(hint, "需要代理或 VPN") {
		t.Fatalf("languo hint should suggest VPN as a retry option, got %q", hint)
	}
}

func TestPreferIPv4AddressesOrder(t *testing.T) {
	v6 := net.ParseIP("2606:4700:3030::6815:35b8")
	v6b := net.ParseIP("2408:8266:4121:4500::1")
	v4 := net.ParseIP("172.67.216.30")
	v4b := net.ParseIP("104.21.53.184")
	ordered := preferIPv4Addresses([]net.IPAddr{{IP: v6}, {IP: v4}, {IP: v6b}, {IP: v4b}})
	if len(ordered) != 4 || ordered[0].IP.To4() == nil || ordered[1].IP.To4() == nil || ordered[2].IP.To4() != nil || ordered[3].IP.To4() != nil {
		t.Fatalf("expected all IPv4 addresses first, got %v", ordered)
	}
}

func TestHuangdouSourceIsRetiredWithoutNetwork(t *testing.T) {
	var networkCalls atomic.Int32
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		networkCalls.Add(1)
		return nil, errors.New("disabled huangdou must not reach the network")
	})
	status, err := engine.startSourceTask(sourceHuangdou, "update", nativeDrama{})
	if err != nil {
		t.Fatalf("retired huangdou update should not be an error: %v", err)
	}
	if status.Running || status.Stage != "已停用" || status.Error != "" || status.Notice == "" || status.HasMore {
		t.Fatalf("huangdou should be reported as retired, got %+v", status)
	}
	if calls := networkCalls.Load(); calls != 0 {
		t.Fatalf("retired huangdou must not issue network requests, got %d", calls)
	}
	again, err := engine.startSourceTask(sourceHuangdou, "update", nativeDrama{})
	if err != nil || again.Stage != "已停用" || networkCalls.Load() != 0 {
		t.Fatalf("repeated retired update must stay neutral, got %+v err=%v calls=%d", again, err, networkCalls.Load())
	}
}
