package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 更新写盘优化（2026-12-31，RW-0121 验证后并入正式版）：
//
//	旧：每页/每条资料都重编码并整库写 catalogs.json。
//	新：每页/每条资料先把「本页条目 + 分页状态」fsync 追加到 catalogs.wal.jsonl；
//	    每 10 页或 5 秒（先到为准）以及每轮任务结束时，只把发生变更的源快照写到
//	    catalogs.split/ 下（按源分文件），再写 meta 与 manifest，成功后删除 WAL。
//
// 冷启动顺序：先读旧 catalogs.json（兼容升级），再用 catalogs.split 快照覆盖，
// 最后重放 WAL。这样进程崩溃时最多只缺正在请求/尚未完成 WAL fsync 的那一页，
// 已经完成保存的页不会回退；下一次更新会自然补齐。

const (
	catalogStoreVersion   = 3
	catalogWALEveryPages  = 10
	catalogWALMaxInterval = 5 * time.Second
)

type catalogStoreManifest struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

type catalogWALRecord struct {
	Source     string                      `json:"source"`
	Items      []nativeDrama               `json:"items"`
	State      nativeCatalogState          `json:"state"`
	Categories map[string][]nativeCategory `json:"categories,omitempty"`
	HongguoApp *hongguoCatalogState        `json:"hongguoApp,omitempty"`
}

func (engine *nativeEngine) catalogStoreDir() string {
	return filepath.Join(engine.directory, "catalogs.split")
}

func (engine *nativeEngine) catalogWALPath() string {
	return filepath.Join(engine.directory, "catalogs.wal.jsonl")
}

func catalogStoreFileName(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8]) + ".json"
}

func (engine *nativeEngine) ensureCatalogStoreStateLocked() {
	if engine.catalogWALDirty == nil {
		engine.catalogWALDirty = map[string]bool{}
	}
	if engine.catalogWALLastFlush.IsZero() {
		engine.catalogWALLastFlush = time.Now()
	}
}

// loadCatalogCache 的尾部（含提前 return）会调用这两个函数，因此这里不假设旧文件一定存在。
func (engine *nativeEngine) loadCatalogStoreSnapshot() {
	manifestBody, err := os.ReadFile(filepath.Join(engine.catalogStoreDir(), "manifest.json"))
	if err != nil {
		return
	}
	var manifest catalogStoreManifest
	if json.Unmarshal(manifestBody, &manifest) != nil || manifest.Version != catalogStoreVersion || len(manifest.Files) == 0 {
		return
	}
	if metaBody, err := os.ReadFile(filepath.Join(engine.catalogStoreDir(), "meta.json")); err == nil {
		var meta nativeCatalogDisk
		if json.Unmarshal(metaBody, &meta) == nil {
			engine.categoryOptions = meta.Categories
			engine.recommendations = make(map[string]nativeRecommendationState)
			for genre, state := range meta.Recommendations {
				if genre == state.Query.Genre && state.Query.validate() == nil && state.Page > 0 {
					engine.recommendations[genre] = state
				}
			}
			engine.hongguoCatalog = cloneHongguoCatalogState(meta.HongguoApp)
			if engine.downloader != nil {
				engine.downloader.restoreHongguoCatalog(meta.HongguoApp)
				if meta.HongguoApp != nil {
					engine.hongguoCatalog = engine.downloader.hongguoCatalogSnapshot()
				}
			}
		}
	}
	catalogs := make(map[string][]nativeDrama, len(manifest.Files))
	states := make(map[string]nativeCatalogState, len(manifest.Files))
	for key, name := range manifest.Files {
		body, err := os.ReadFile(filepath.Join(engine.catalogStoreDir(), name))
		if err != nil {
			continue
		}
		var disk nativeCatalogDisk
		if json.Unmarshal(body, &disk) != nil {
			continue
		}
		if items, ok := disk.Catalogs[key]; ok {
			for index := range items {
				items[index] = migrateNativeDrama(items[index])
			}
			catalogs[key] = items
		}
		if state, ok := disk.States[key]; ok {
			states[key] = state
		}
	}
	if len(catalogs) > 0 || len(states) > 0 {
		engine.catalogs = catalogs
		engine.catalogStates = states
	}
}

func (engine *nativeEngine) replayCatalogWAL() {
	body, err := os.ReadFile(engine.catalogWALPath())
	if err != nil || len(body) == 0 {
		return
	}
	for _, raw := range strings.Split(string(body), "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var record catalogWALRecord
		if json.Unmarshal([]byte(raw), &record) != nil {
			// 崩溃可能留下半行；只有整行 fsync 完成的记录才算已提交。
			continue
		}
		if record.Source != "" {
			for index := range record.Items {
				record.Items[index] = migrateNativeDrama(record.Items[index])
			}
			engine.catalogs[record.Source] = mergeNativeCatalog(engine.catalogs[record.Source], record.Items)
			engine.catalogStates[record.Source] = record.State
		}
		if record.HongguoApp != nil {
			engine.hongguoCatalog = cloneHongguoCatalogState(record.HongguoApp)
			if engine.downloader != nil {
				engine.downloader.restoreHongguoCatalog(record.HongguoApp)
				engine.hongguoCatalog = engine.downloader.hongguoCatalogSnapshot()
			}
		}
		if record.Categories != nil {
			engine.categoryOptions = record.Categories
		}
	}
}

func (engine *nativeEngine) appendCatalogWALRecordLocked(source string, items []nativeDrama, includeHongguo bool) error {
	if len(items) == 0 && !includeHongguo {
		return nil
	}
	record := catalogWALRecord{Source: source, State: engine.catalogStates[source], Categories: engine.categoryOptions}
	if len(items) > 0 {
		record.Items = items
	}
	if includeHongguo {
		record.HongguoApp = cloneHongguoCatalogState(engine.hongguoCatalog)
	}
	line, err := json.Marshal(record)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	file, err := os.OpenFile(engine.catalogWALPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(line)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func (engine *nativeEngine) markCatalogDirtyLocked(source string) {
	if source == "" {
		return
	}
	engine.ensureCatalogStoreStateLocked()
	engine.catalogWALDirty[source] = true
	if base, _, categorized := strings.Cut(source, "|"); categorized && base != "" {
		engine.catalogWALDirty[base] = true
	}
}

func (engine *nativeEngine) failCatalogWriteLocked(err error) error {
	engine.catalogSaveError = nativeSaveError("剧库", err)
	engine.markCatalogSavePendingLocked()
	return engine.catalogSaveError
}

func (engine *nativeEngine) afterCatalogCheckpointErrorLocked(err error) error {
	if err == nil {
		return nil
	}
	return engine.failCatalogWriteLocked(err)
}

func (engine *nativeEngine) maybeCheckpointCatalogLocked() error {
	engine.ensureCatalogStoreStateLocked()
	if engine.catalogWALPending < catalogWALEveryPages && time.Since(engine.catalogWALLastFlush) < catalogWALMaxInterval {
		return nil
	}
	return engine.flushCatalogStoreLocked(false)
}

// saveCatalogPageLocked 供 saveCatalogCache 调用：更新内存后先 WAL、再按阈值快照。
func (engine *nativeEngine) saveCatalogPageLocked(source string, result *nativeCatalogResult, walItems []nativeDrama) error {
	engine.markCatalogDirtyLocked(source)
	includeHongguo := source == sourceHongguo
	if err := engine.appendCatalogWALRecordLocked(source, walItems, includeHongguo); err != nil {
		return engine.failCatalogWriteLocked(err)
	}
	engine.catalogWALPending++
	if err := engine.maybeCheckpointCatalogLocked(); err != nil {
		return err
	}
	return nil
}

// saveCatalogMetadataLocked 供资料补齐（processMetadataDrama）调用。
func (engine *nativeEngine) saveCatalogMetadataLocked(source string, fresh nativeDrama) error {
	engine.markCatalogDirtyLocked(source)
	if err := engine.appendCatalogWALRecordLocked(source, []nativeDrama{fresh}, source == sourceHongguo); err != nil {
		return engine.failCatalogWriteLocked(err)
	}
	engine.catalogWALPending++
	return engine.maybeCheckpointCatalogLocked()
}

// saveCatalogDetailLocked 供 saveDetailMetadata 调用：详情/资料变更同样走 WAL/阈值。
func (engine *nativeEngine) saveCatalogDetailLocked(drama nativeDrama) error {
	changed := false
	for source, items := range engine.catalogs {
		for index := range items {
			if items[index].ID != drama.ID {
				continue
			}
			changed = true
			engine.markCatalogDirtyLocked(source)
			if err := engine.appendCatalogWALRecordLocked(source, []nativeDrama{items[index]}, source == sourceHongguo); err != nil {
				return engine.failCatalogWriteLocked(err)
			}
		}
	}
	if !changed {
		return nil
	}
	engine.catalogWALPending++
	return engine.maybeCheckpointCatalogLocked()
}

// flushCatalogPendingLocked 在每轮 source task 结束（正常/失败/取消）时调用。
func (engine *nativeEngine) flushCatalogPendingLocked() error {
	engine.ensureCatalogStoreStateLocked()
	if engine.catalogWALPending == 0 && len(engine.catalogWALDirty) == 0 {
		return nil
	}
	return engine.flushCatalogStoreLocked(false)
}

func (engine *nativeEngine) catalogStoreKeysLocked() ([]string, map[string]bool) {
	keys := map[string]bool{}
	for key := range engine.catalogs {
		keys[key] = true
	}
	for key := range engine.catalogStates {
		keys[key] = true
	}
	list := make([]string, 0, len(keys))
	for key := range keys {
		list = append(list, key)
	}
	return list, keys
}

// flushCatalogStoreLocked 写快照：forceAll=false 时只写 dirty 的源（以及 manifest 尚未登记的源）。
func (engine *nativeEngine) flushCatalogStoreLocked(forceAll bool) error {
	engine.ensureCatalogStoreStateLocked()
	dir := engine.catalogStoreDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return engine.afterCatalogCheckpointErrorLocked(err)
	}
	allKeys, keySet := engine.catalogStoreKeysLocked()
	old := catalogStoreManifest{Version: catalogStoreVersion, Files: map[string]string{}}
	if body, err := os.ReadFile(filepath.Join(dir, "manifest.json")); err == nil {
		_ = json.Unmarshal(body, &old)
		if old.Files == nil {
			old.Files = map[string]string{}
		}
	}
	writeKeys := map[string]bool{}
	if forceAll || len(old.Files) == 0 {
		for key := range keySet {
			writeKeys[key] = true
		}
	} else {
		for key := range engine.catalogWALDirty {
			if keySet[key] {
				writeKeys[key] = true
			}
		}
		for key := range keySet {
			if _, ok := old.Files[key]; !ok {
				writeKeys[key] = true
			}
		}
	}
	for key := range writeKeys {
		disk := nativeCatalogDisk{Version: catalogStoreVersion, Catalogs: map[string][]nativeDrama{}, States: map[string]nativeCatalogState{}}
		if items, ok := engine.catalogs[key]; ok {
			disk.Catalogs[key] = items
		}
		if state, ok := engine.catalogStates[key]; ok {
			disk.States[key] = state
		}
		body, err := json.Marshal(disk)
		if err == nil && len(body) > nativeCatalogMaxBytes {
			err = errNativeCatalogLimit
		}
		if err == nil {
			err = writeNativeCacheFile(filepath.Join(dir, catalogStoreFileName(key)), body)
		}
		if err != nil {
			return engine.afterCatalogCheckpointErrorLocked(err)
		}
	}
	meta := nativeCatalogDisk{Version: catalogStoreVersion, Categories: engine.categoryOptions, HongguoApp: engine.hongguoCatalog, Recommendations: engine.recommendations}
	metaBody, err := json.Marshal(meta)
	if err == nil {
		err = writeNativeCacheFile(filepath.Join(dir, "meta.json"), metaBody)
	}
	if err != nil {
		return engine.afterCatalogCheckpointErrorLocked(err)
	}
	files := make(map[string]string, len(allKeys))
	for _, key := range allKeys {
		files[key] = catalogStoreFileName(key)
	}
	manifestBody, err := json.Marshal(catalogStoreManifest{Version: catalogStoreVersion, Files: files})
	if err == nil {
		err = writeNativeCacheFile(filepath.Join(dir, "manifest.json"), manifestBody)
	}
	if err != nil {
		return engine.afterCatalogCheckpointErrorLocked(err)
	}
	_ = os.Remove(engine.catalogWALPath())
	engine.catalogWALPending = 0
	engine.catalogWALDirty = map[string]bool{}
	engine.catalogWALLastFlush = time.Now()
	engine.catalogSaveError = nil
	engine.finishCatalogSaveLocked()
	return nil
}
