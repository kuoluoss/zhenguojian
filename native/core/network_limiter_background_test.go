package core

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func limiterTestRequest(t *testing.T, ctx context.Context, path string) *http.Request {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test/"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestRequestLimiterBackgroundUsesSpareSlotsAndKeepsForegroundSlot(t *testing.T) {
	limiter := newRequestLimiter(4, 0)
	background := context.WithValue(context.Background(), backgroundCatalogKey{}, true)
	releases := make([]func(), 0, 3)
	for index := 0; index < 3; index++ {
		release, err := limiter.acquire(background, limiterTestRequest(t, background, fmt.Sprintf("bg-%d", index)))
		if err != nil {
			t.Fatalf("background acquire %d: %v", index, err)
		}
		releases = append(releases, release)
	}
	fourthDone := make(chan error, 1)
	go func() {
		release, err := limiter.acquire(background, limiterTestRequest(t, background, "bg-4"))
		if err == nil {
			release()
		}
		fourthDone <- err
	}()
	select {
	case err := <-fourthDone:
		t.Fatalf("fourth background request should wait while 3 are in flight (err=%v)", err)
	case <-time.After(150 * time.Millisecond):
	}
	foreground := context.Background()
	foregroundRelease, err := limiter.acquire(foreground, limiterTestRequest(t, foreground, "fg"))
	if err != nil {
		t.Fatalf("foreground acquire: %v", err)
	}
	foregroundRelease()
	releases[0]()
	select {
	case err := <-fourthDone:
		if err != nil {
			t.Fatalf("fourth background acquire: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiting background request did not proceed after a slot was released")
	}
	for _, release := range releases[1:] {
		release()
	}
}

func TestRequestLimiterBackgroundYieldsToWaitingForeground(t *testing.T) {
	limiter := newRequestLimiter(2, 0)
	background := context.WithValue(context.Background(), backgroundCatalogKey{}, true)
	releaseBackground, err := limiter.acquire(background, limiterTestRequest(t, background, "bg-a"))
	if err != nil {
		t.Fatalf("background acquire: %v", err)
	}
	foreground := context.Background()
	releaseForeground, err := limiter.acquire(foreground, limiterTestRequest(t, foreground, "fg-a"))
	if err != nil {
		t.Fatalf("foreground acquire: %v", err)
	}
	secondBackgroundDone := make(chan struct{})
	go func() {
		release, err := limiter.acquire(background, limiterTestRequest(t, background, "bg-b"))
		if err == nil {
			release()
		}
		close(secondBackgroundDone)
	}()
	select {
	case <-secondBackgroundDone:
		t.Fatal("background must not take the foreground slot")
	case <-time.After(150 * time.Millisecond):
	}
	secondForegroundAcquired := make(chan func(), 1)
	go func() {
		release, err := limiter.acquire(foreground, limiterTestRequest(t, foreground, "fg-b"))
		if err != nil {
			secondForegroundAcquired <- nil
			return
		}
		secondForegroundAcquired <- release
	}()
	time.Sleep(100 * time.Millisecond)
	releaseForeground()
	select {
	case release := <-secondForegroundAcquired:
		if release == nil {
			t.Fatal("second foreground acquire failed")
		}
		release()
	case <-time.After(2 * time.Second):
		t.Fatal("waiting foreground did not acquire the released slot")
	}
	select {
	case <-secondBackgroundDone:
		t.Fatal("background took a slot while a foreground request was waiting")
	case <-time.After(150 * time.Millisecond):
	}
	releaseBackground()
	select {
	case <-secondBackgroundDone:
	case <-time.After(2 * time.Second):
		t.Fatal("background did not proceed after foreground released everything")
	}
}
