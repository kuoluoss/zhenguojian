package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newCatalogStoreTestEngine(dir string) *nativeEngine {
	engine := &nativeEngine{directory: dir, catalogs: map[string][]nativeDrama{}, catalogStates: map[string]nativeCatalogState{}}
	engine.ensureCatalogStoreStateLocked()
	return engine
}

func saveCatalogTestPage(t *testing.T, engine *nativeEngine, page int, items int) {
	t.Helper()
	list := make([]nativeDrama, 0, items)
	for index := 0; index < items; index++ {
		id := fmt.Sprintf("huangguoai:item-%d", page*items+index)
		list = append(list, nativeDrama{ID: id, Source: sourceHuangguoAI, Title: "测试剧", Description: "简介"})
	}
	state := nativeCatalogState{UpdatedAt: time.Now(), Page: page + 1, HasMore: true}
	engine.catalogs[sourceHuangguoAI] = mergeNativeCatalog(engine.catalogs[sourceHuangguoAI], list)
	engine.catalogStates[sourceHuangguoAI] = state
	result := &nativeCatalogResult{Items: list, Page: page + 1, HasMore: true}
	if err := engine.saveCatalogPageLocked(sourceHuangguoAI, result, result.Items); err != nil {
		t.Fatalf("saveCatalogPageLocked page %d: %v", page+1, err)
	}
}

func TestCatalogStoreWALReplaysUnsavedPages(t *testing.T) {
	dir := t.TempDir()
	engine := newCatalogStoreTestEngine(dir)
	for page := 0; page < 3; page++ {
		saveCatalogTestPage(t, engine, page, 2)
	}
	if engine.catalogWALPending != 3 {
		t.Fatalf("pending = %d, want 3", engine.catalogWALPending)
	}
	if _, err := os.Stat(filepath.Join(dir, "catalogs.split", "manifest.json")); err == nil {
		t.Fatal("snapshot written before checkpoint interval")
	}
	if body, err := os.ReadFile(engine.catalogWALPath()); err != nil || len(body) == 0 {
		t.Fatalf("WAL missing after pages: %v", err)
	}

	restored := newCatalogStoreTestEngine(dir)
	restored.loadCatalogCache()
	if got := len(restored.catalogs[sourceHuangguoAI]); got != 6 {
		t.Fatalf("replayed items = %d, want 6", got)
	}
	if state := restored.catalogStates[sourceHuangguoAI]; state.Page != 3 || !state.HasMore {
		t.Fatalf("replayed state = %+v", state)
	}
	if err := restored.writeCatalogDiskLocked(); err != nil {
		t.Fatalf("snapshot after recovery: %v", err)
	}
	if _, err := os.Stat(restored.catalogWALPath()); !os.IsNotExist(err) {
		t.Fatalf("WAL should be removed after snapshot, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "catalogs.split", "manifest.json")); err != nil {
		t.Fatalf("snapshot manifest missing: %v", err)
	}
	second := newCatalogStoreTestEngine(dir)
	second.loadCatalogCache()
	if got := len(second.catalogs[sourceHuangguoAI]); got != 6 {
		t.Fatalf("items after split reload = %d, want 6", got)
	}
}

func TestCatalogStoreCheckpointWritesOnlyDirtySource(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"version":3,"catalogs":{"huangguoai":[{"id":"huangguoai:old","source":"huangguoai","title":"旧剧"}],"hongguo":[{"id":"hongguo:1","source":"hongguo","title":"其他源"}]},"states":{"huangguoai":{"page":1,"hasMore":true},"hongguo":{"page":1,"hasMore":false}}}`
	if err := os.WriteFile(filepath.Join(dir, "catalogs.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	engine := newCatalogStoreTestEngine(dir)
	engine.loadCatalogCache()
	if len(engine.catalogs[sourceHongguo]) != 1 {
		t.Fatal("legacy hongguo catalog not loaded")
	}
	engine.catalogs[sourceHuangguoAI] = nil
	engine.catalogStates[sourceHuangguoAI] = nativeCatalogState{}
	for page := 0; page < catalogWALEveryPages; page++ {
		saveCatalogTestPage(t, engine, page, 1)
	}
	manifestBody, err := os.ReadFile(filepath.Join(dir, "catalogs.split", "manifest.json"))
	if err != nil {
		t.Fatalf("manifest missing after checkpoint: %v", err)
	}
	var manifest catalogStoreManifest
	if err := json.Unmarshal(manifestBody, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Files) != 2 {
		t.Fatalf("manifest sources = %d, want 2", len(manifest.Files))
	}
	restored := newCatalogStoreTestEngine(dir)
	restored.loadCatalogCache()
	if got := len(restored.catalogs[sourceHongguo]); got != 1 {
		t.Fatalf("hongguo items = %d, want 1", got)
	}
	if got := len(restored.catalogs[sourceHuangguoAI]); got != catalogWALEveryPages {
		t.Fatalf("huangguo items = %d, want %d", got, catalogWALEveryPages)
	}
}

func TestCatalogStoreWALPageOneStoresOnlyFreshItems(t *testing.T) {
	dir := t.TempDir()
	engine := newCatalogStoreTestEngine(dir)
	previous := make([]nativeDrama, 0, 40)
	for index := 0; index < 40; index++ {
		previous = append(previous, nativeDrama{
			ID:          fmt.Sprintf("huangguoai:old-%d", index),
			Source:      sourceHuangguoAI,
			Title:       fmt.Sprintf("旧剧%d", index),
			Description: "旧简介",
		})
	}
	engine.catalogs[sourceHuangguoAI] = previous
	engine.catalogStates[sourceHuangguoAI] = nativeCatalogState{UpdatedAt: time.Now(), Page: 3, HasMore: true}
	if err := engine.writeCatalogDiskLocked(); err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
	fresh := []nativeDrama{
		{ID: "huangguoai:old-3", Source: sourceHuangguoAI, Title: "旧剧3（标题已更新）"},
		{ID: "huangguoai:new-1", Source: sourceHuangguoAI, Title: "新剧1", Description: "新简介"},
	}
	result := &nativeCatalogResult{Items: fresh, Page: 1, HasMore: true}
	if err := engine.saveCatalogCache(sourceHuangguoAI, result); err != nil {
		t.Fatalf("saveCatalogCache page1: %v", err)
	}
	body, err := os.ReadFile(engine.catalogWALPath())
	if err != nil {
		t.Fatalf("read WAL: %v", err)
	}
	walItems := 0
	records := 0
	for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record catalogWALRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("bad WAL record: %v", err)
		}
		if record.Source == sourceHuangguoAI {
			records++
			walItems += len(record.Items)
		}
	}
	if records != 1 || walItems != len(fresh) {
		t.Fatalf("WAL records=%d items=%d, want only fresh page items %d (merged catalog has %d)",
			records, walItems, len(fresh), len(engine.catalogs[sourceHuangguoAI]))
	}
	if got := len(engine.catalogs[sourceHuangguoAI]); got != len(previous)+1 {
		t.Fatalf("merged catalog = %d, want %d", got, len(previous)+1)
	}
	restored := newCatalogStoreTestEngine(dir)
	restored.loadCatalogCache()
	if got := len(restored.catalogs[sourceHuangguoAI]); got != len(previous)+1 {
		t.Fatalf("replayed catalog = %d, want %d", got, len(previous)+1)
	}
	var updated nativeDrama
	for _, item := range restored.catalogs[sourceHuangguoAI] {
		if item.ID == "huangguoai:old-3" {
			updated = item
		}
	}
	if updated.Title != "旧剧3（标题已更新）" || updated.Description != "旧简介" {
		t.Fatalf("replayed merge = %+v", updated)
	}
}

func TestCatalogStoreSavesSourceSnapshotBeyondOldLimit(t *testing.T) {
	dir := t.TempDir()
	engine := newCatalogStoreTestEngine(dir)
	const total = 13000
	description := strings.Repeat("剧", 900)
	items := make([]nativeDrama, 0, total)
	for index := 0; index < total; index++ {
		items = append(items, nativeDrama{
			ID:          fmt.Sprintf("hongguo:big-%d", index),
			Source:      sourceHongguo,
			Title:       "大剧库",
			Description: description,
		})
	}
	engine.catalogs[sourceHongguo] = items
	engine.catalogStates[sourceHongguo] = nativeCatalogState{UpdatedAt: time.Now(), Page: 1, HasMore: true}
	if err := engine.writeCatalogDiskLocked(); err != nil {
		t.Fatalf("snapshot over 32 MiB should save: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, "catalogs.split", catalogStoreFileName(sourceHongguo)))
	if err != nil {
		t.Fatalf("snapshot file missing: %v", err)
	}
	if info.Size() <= 32<<20 {
		t.Fatalf("snapshot size = %d, want > 32 MiB for this regression", info.Size())
	}
	restored := newCatalogStoreTestEngine(dir)
	restored.loadCatalogCache()
	if got := len(restored.catalogs[sourceHongguo]); got != total {
		t.Fatalf("reloaded items = %d, want %d", got, total)
	}
}
