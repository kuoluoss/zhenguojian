package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestHongguoV5SingleModelRequiresVideoID(t *testing.T) {
	d := &Downloader{cfg: Config{}}
	if _, err := d.hongguoV5SingleModel(context.Background(), "abc"); err == nil || !strings.Contains(err.Error(), "视频 ID 无效") {
		t.Fatalf("expected invalid video id error, got %v", err)
	}
}

func TestHongguoV5DetailRequiresSeriesID(t *testing.T) {
	d := &Downloader{cfg: Config{}}
	if _, err := d.hongguoV5Detail(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "剧集 ID 无效") {
		t.Fatalf("expected invalid series id error, got %v", err)
	}
}

func TestHongguoV5ModelParsesStringModel(t *testing.T) {
	inner := map[string]any{
		"video_list": []any{map[string]any{
			"main_url":     "https://cdn.example.test/v.mp4",
			"video_meta":   map[string]any{"codec_type": "bytevc1", "vheight": "720", "vwidth": "1280", "definition": "720p"},
			"encrypt_info": map[string]any{"encrypt": true, "encryption_method": "cenc-aes-ctr", "spade_a": "x"},
		}},
	}
	raw, _ := json.Marshal(inner)
	parsed := map[string]any{"code": 0, "data": map[string]any{"video_model": string(raw)}}
	model := hongguoVideoModel(nestedMap(parsed, "data")["video_model"])
	if len(model) == 0 {
		t.Fatal("expected video_model to be parsed from JSON string")
	}
	if rows := anyList(model["video_list"]); len(rows) != 1 {
		t.Fatalf("expected 1 stream row, got %d", len(rows))
	}
}

func TestHongguoV5SingleIdentityFailureIsReported(t *testing.T) {
	hongguoDeviceMu.Lock()
	oldFailed := hongguoDeviceFailed
	oldID, oldInstall := hongguoDeviceID, hongguoDeviceInstall
	hongguoDeviceFailed = time.Now()
	hongguoDeviceID, hongguoDeviceInstall = "", ""
	hongguoDeviceMu.Unlock()
	defer func() {
		hongguoDeviceMu.Lock()
		hongguoDeviceFailed = oldFailed
		hongguoDeviceID, hongguoDeviceInstall = oldID, oldInstall
		hongguoDeviceMu.Unlock()
	}()
	d := &Downloader{cfg: Config{}}
	_, err := d.hongguoV5SingleModel(context.Background(), "7720907228483439641")
	if err == nil || !strings.Contains(err.Error(), "身份暂不可用") {
		t.Fatalf("expected identity unavailable error, got %v", err)
	}
}
