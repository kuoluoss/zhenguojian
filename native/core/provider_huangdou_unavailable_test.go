package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHuangdouHTMLInterceptPageReportsUpstreamUnavailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte("<!DOCTYPE html><html><head><title>synthetic intercept</title></head></html>"))
	}))
	defer server.Close()
	downloader := &Downloader{cfg: Config{Retries: 1, HuangdouURL: server.URL}}
	client := &huangdouAPIClient{d: downloader, host: server.URL, sessionID: "synthetic-session", deviceID: "synthetic-device"}
	var decoded any
	err := client.call(context.Background(), "/drama/list", map[string]any{}, &decoded)
	if err == nil {
		t.Fatal("expected upstream unavailable error")
	}
	var unavailable *huangdouUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("expected huangdouUnavailableError, got %T %v", err, err)
	}
	if !strings.Contains(err.Error(), "黄豆上游服务暂不可用") {
		t.Fatalf("unexpected message: %v", err)
	}
	if unavailable.cause == nil {
		t.Fatal("expected original cause to be kept for diagnostics")
	}
}

func TestHuangdouUnavailableKeepsCauseForDiagnostics(t *testing.T) {
	cause := errors.New("synthetic dial failure")
	wrapped := huangdouUpstreamUnavailable(context.Background(), cause)
	if !errors.Is(wrapped, cause) {
		t.Fatalf("expected wrapped error to keep cause, got %v", wrapped)
	}
}

func TestHuangdouUnavailableLeavesAPIAndPreviewErrorsUntouched(t *testing.T) {
	cases := []*huangdouAPIError{
		{code: "813004", message: "黄豆接口拒绝请求: synthetic"},
		{code: "preview", message: "黄豆仅提供试看，未取得该集正片；不会把试看内容当作完整分集"},
	}
	for _, apiErr := range cases {
		if got := huangdouUpstreamUnavailable(context.Background(), apiErr); got != apiErr {
			t.Fatalf("expected API error %v to stay untouched, got %v", apiErr, got)
		}
	}
}

func TestHuangdouUnavailablePassesThroughParentContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cause := errors.New("synthetic transport failure")
	if got := huangdouUpstreamUnavailable(ctx, cause); !errors.Is(got, context.Canceled) {
		t.Fatalf("expected parent context error, got %v", got)
	}
}

func TestHuangdouSourceUpdateSurfacesUpstreamUnavailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = writer.Write([]byte("<!DOCTYPE html><html><head><title>synthetic intercept</title></head></html>"))
	}))
	defer server.Close()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.downloads.close)
	engine.downloader.cfg.Retries = 1
	engine.downloader.cfg.HuangdouURL = server.URL
	err = engine.updateSource(context.Background(), sourceHuangdou, "update")
	if err == nil {
		t.Fatal("expected update to fail while upstream is unavailable")
	}
	var unavailable *huangdouUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("expected huangdouUnavailableError, got %T %v", err, err)
	}
	if got := publicError(err).Error(); !strings.HasPrefix(got, "黄豆上游服务暂不可用") {
		t.Fatalf("unexpected public error: %q", got)
	}
}
