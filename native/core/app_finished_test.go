package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func finishedFixture(t *testing.T, state string) (*nativeEngine, *nativeDownloadRecord, string) {
	t.Helper()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.downloads.close)
	id := nativeDownloadID("languo:70002", 3)
	job := &nativeDownloadRecord{nativeDownloadJob: nativeDownloadJob{
		ID: id, Index: 3, Drama: nativeDrama{ID: "languo:70002", Source: "languo", Title: "测试剧"},
		State: state, Bytes: 15, Entry: "index.m3u8", Created: 1700000000000}, File: "index.m3u8", Key: "00112233445566778899aabbccddeeff"}
	directory := filepath.Join(engine.downloads.root, id)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "index.m3u8"), []byte("#EXTM3U\nseg0.ts\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "seg0.ts"), []byte("synthetic-segment"), 0600); err != nil {
		t.Fatal(err)
	}
	engine.downloads.jobs[id] = job
	if err := engine.downloads.saveLocked(); err != nil {
		t.Fatal(err)
	}
	public := t.TempDir()
	return engine, job, public
}

func TestFinishDownloadValidatesAndKeepsPrivateUntilPublished(t *testing.T) {
	engine, job, public := finishedFixture(t, "completed")
	manager := engine.downloads
	target := filepath.Join(public, "S01E003.mkv")
	if err := os.WriteFile(target, []byte("finished-movie"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := manager.finishDownload(job.ID, "content://public/tree/primary%3ADownload", filepath.Join(manager.root, job.ID, "x.mkv"), 14, "video/x-matroska", "测试剧", "第03集.mkv"); err == nil {
		t.Fatal("accepted public path inside private download root")
	}
	if err := manager.finishDownload("missing", "content://x", target, 14, "video/x-matroska", "测试剧", "第03集.mkv"); err == nil {
		t.Fatal("accepted unknown job")
	}
	if err := manager.finishDownload(job.ID, "content://x", target, 0, "video/x-matroska", "测试剧", "第03集.mkv"); err == nil {
		t.Fatal("accepted missing size")
	}
	if err := manager.finishDownload(job.ID, "content://x", target, 14, "text/html", "测试剧", "第03集.mkv"); err == nil {
		t.Fatal("accepted non-video mime")
	}
	if job.PublicPath != "" {
		t.Fatal("failed validation changed job")
	}
	if _, err := os.Stat(filepath.Join(manager.root, job.ID, "index.m3u8")); err != nil {
		t.Fatal("private source removed before validation success")
	}
	queued := *job
	queued.State = "downloading"
	manager.jobs[job.ID] = &queued
	if err := manager.finishDownload(job.ID, "content://x", target, 14, "video/x-matroska", "测试剧", "第03集.mkv"); err == nil {
		t.Fatal("accepted job that is not completed")
	}
}

func TestFinishDownloadSwitchesToPublicAndRemovesPrivateSource(t *testing.T) {
	engine, job, public := finishedFixture(t, "completed")
	manager := engine.downloads
	target := filepath.Join(public, "S01E003.mkv")
	if err := os.WriteFile(target, []byte("finished-movie"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := manager.finishDownload(job.ID, "content://public/tree/primary%3ADownload", target, 14, "video/x-matroska", "测试剧", "第03集.mkv"); err != nil {
		t.Fatal(err)
	}
	record := manager.jobs[job.ID]
	if record.PublicPath != target || record.PublicURI != "content://public/tree/primary%3ADownload" || record.PublicBytes != 14 || record.PublicMime != "video/x-matroska" {
		t.Fatalf("public fields not recorded: %+v", record.nativeDownloadJob)
	}
	if _, err := os.Stat(filepath.Join(manager.root, job.ID)); !os.IsNotExist(err) {
		t.Fatal("private m3u8 source not removed after public finish")
	}
	plan, handled, err := manager.localPlan("languo:70002", 3)
	if err != nil || !handled || !plan.Local || plan.URL != "content://public/tree/primary%3ADownload" || plan.Key != job.Key {
		t.Fatalf("local playback does not use public finished file: %+v %v %v", plan, handled, err)
	}
	info := engine.migrationInfo()
	if info["reclaimed"].(int64) <= 0 {
		t.Fatalf("reclaimed bytes not tracked: %+v", info)
	}
	engine.completeMigration(info["reclaimed"].(int64), 1)
	info = engine.migrationInfo()
	if info["done"] != true || info["count"].(int) != 1 || info["reclaimed"].(int64) <= 0 {
		t.Fatalf("finish not recorded as migrated: %+v", info)
	}
	restarted := newNativeDownloads(engine)
	if restarted.jobs[job.ID] == nil || restarted.jobs[job.ID].PublicPath != target {
		t.Fatal("restart lost finished public location")
	}
	plan, _, err = restarted.localPlan("languo:70002", 3)
	if err != nil || plan.URL != "content://public/tree/primary%3ADownload" || plan.Key != job.Key {
		t.Fatalf("restarted local playback not from public finished file: %+v %v", plan, err)
	}
}

func TestDeletedPublicFinishedFileIsQueuedForRedownload(t *testing.T) {
	engine, job, public := finishedFixture(t, "completed")
	manager := engine.downloads
	target := filepath.Join(public, "S01E003.mkv")
	if err := os.WriteFile(target, []byte("finished-movie"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := manager.finishDownload(job.ID, "content://public/x", target, 14, "video/x-matroska", "测试剧", "第03集.mkv"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	manager.resolve = func(context.Context, nativeDownloadJob) (providerMedia, error) {
		return providerMedia{}, errors.New("offline test")
	}
	if err := manager.requeueFinished(job.ID); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	record := manager.jobs[job.ID]
	manager.mu.Unlock()
	if record.State == "completed" || record.PublicPath != "" || record.PublicURI != "" || record.File != "" || record.Entry != "" {
		t.Fatalf("deleted public file not queued for redownload: %+v", record.nativeDownloadJob)
	}
	restarted := newNativeDownloads(engine)
	if restarted.jobs[job.ID] == nil || restarted.jobs[job.ID].PublicPath != "" || restarted.jobs[job.ID].State == "completed" {
		t.Fatalf("queued redownload did not persist: %+v", restarted.jobs[job.ID])
	}
}

func TestLegacyCompletedRecordKeepsPrivateEntry(t *testing.T) {
	engine, job, _ := finishedFixture(t, "completed")
	job.Entry = ""
	manager := engine.downloads
	plan, _, err := manager.localPlan("languo:70002", 3)
	if err != nil || !plan.Local || !strings.HasSuffix(plan.URL, "index.m3u8") {
		t.Fatalf("legacy private download no longer playable: %+v %v", plan, err)
	}
}
