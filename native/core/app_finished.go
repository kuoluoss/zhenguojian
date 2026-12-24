package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type nativeMigrationRecord struct {
	Version   int    `json:"version"`
	Done      bool   `json:"done"`
	Reclaimed int64  `json:"reclaimed"`
	Count     int    `json:"count"`
	Root      string `json:"root"`
}

func nativeMigrationPath(directory string) string {
	return filepath.Join(directory, "download-migration.json")
}

func (engine *nativeEngine) loadMigration() {
	engine.migrationMu.Lock()
	defer engine.migrationMu.Unlock()
	var record nativeMigrationRecord
	if body, err := os.ReadFile(nativeMigrationPath(engine.directory)); err == nil {
		_ = json.Unmarshal(body, &record)
	}
	engine.migrationDone = record.Done
	engine.migrationReclaim = record.Reclaimed
	engine.migrationCount = record.Count
}

func (engine *nativeEngine) markMigration(root string, count int, reclaimed int64) {
	engine.migrationMu.Lock()
	defer engine.migrationMu.Unlock()
	engine.migrationDone = true
	engine.migrationCount += count
	engine.migrationReclaim += reclaimed
	record := nativeMigrationRecord{Version: 1, Done: true, Reclaimed: engine.migrationReclaim, Count: engine.migrationCount, Root: root}
	body, _ := json.Marshal(record)
	_ = nativeDownloadWrite(nativeMigrationPath(engine.directory), body)
}

func (engine *nativeEngine) migrationInfo() map[string]any {
	engine.migrationMu.Lock()
	done, reclaimed, count := engine.migrationDone, engine.migrationReclaim, engine.migrationCount
	engine.migrationMu.Unlock()
	manager := engine.downloads
	manager.mu.Lock()
	root := manager.root
	manager.mu.Unlock()
	legacy := false
	for _, name := range []string{"exports", "library", "media-library.json"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			legacy = true
			break
		}
	}
	return map[string]any{"done": done, "reclaimed": reclaimed, "count": count, "directory": root, "legacy": legacy}
}

func (manager *nativeDownloads) finishDownload(id, uri, publicPath string, bytes int64, mime, folder, name string) error {
	validLocation := strings.HasPrefix(publicPath, "content://") || strings.HasPrefix(publicPath, "file://") || filepath.IsAbs(publicPath)
	if strings.TrimSpace(id) == "" || strings.TrimSpace(publicPath) == "" || !validLocation {
		return errors.New("成品位置无效")
	}
	if bytes <= 0 {
		return errors.New("成品尚未完整写入公共目录")
	}
	if mime != "" && !strings.HasPrefix(strings.ToLower(mime), "video/") {
		return errors.New("成品文件类型无效")
	}
	manager.mu.Lock()
	if manager.loadErr != nil {
		manager.mu.Unlock()
		return manager.loadErr
	}
	job := manager.jobs[id]
	if job == nil {
		manager.mu.Unlock()
		return errors.New("下载任务不存在")
	}
	if job.State != "completed" {
		manager.mu.Unlock()
		return errors.New("下载尚未完成")
	}
	if filepath.IsAbs(publicPath) {
		relative, relErr := filepath.Rel(manager.root, publicPath)
		if relErr == nil && (relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)))) {
			manager.mu.Unlock()
			return errors.New("成品不能放在原始下载目录内")
		}
	}
	reclaimed := int64(0)
	directory := manager.jobDirectory(job.nativeDownloadJob)
	if infoErr, statErr := os.Stat(directory); statErr == nil && infoErr.IsDir() {
		_ = filepath.Walk(directory, func(path string, entry os.FileInfo, walkErr error) error {
			if walkErr == nil && !entry.IsDir() {
				reclaimed += entry.Size()
			}
			return nil
		})
	}
	job.PublicURI = uri
	job.PublicPath = publicPath
	job.PublicBytes = bytes
	job.PublicMime = mime
	job.PublicFolder = folder
	job.PublicFile = name
	job.Error = ""
	job.Archived = false
	_ = manager.saveLocked()
	jobCopy := job.nativeDownloadJob
	manager.mu.Unlock()
	manager.removePrivateJob(jobCopy)
	manager.mu.Lock()
	engine := manager.engine
	manager.mu.Unlock()
	engine.bumpReclaim(reclaimed)
	return nil
}

func (engine *nativeEngine) bumpReclaim(reclaimed int64) {
	if reclaimed <= 0 {
		return
	}
	engine.migrationMu.Lock()
	engine.migrationReclaim += reclaimed
	engine.migrationMu.Unlock()
}

func (engine *nativeEngine) completeMigration(reclaimed int64, count int) {
	if reclaimed < 0 {
		reclaimed = 0
	}
	if count < 0 {
		count = 0
	}
	manager := engine.downloads
	manager.mu.Lock()
	root := manager.root
	manager.mu.Unlock()
	engine.migrationMu.Lock()
	defer engine.migrationMu.Unlock()
	engine.migrationDone = true
	engine.migrationCount = count
	engine.migrationReclaim = reclaimed
	record := nativeMigrationRecord{Version: 1, Done: true, Reclaimed: reclaimed, Count: count, Root: root}
	body, _ := json.Marshal(record)
	_ = nativeDownloadWrite(nativeMigrationPath(engine.directory), body)
}

func (manager *nativeDownloads) removePrivateJob(job nativeDownloadJob) {
	manager.mu.Lock()
	record := manager.jobs[job.ID]
	if record == nil || record.PublicPath == "" {
		manager.mu.Unlock()
		return
	}
	directory := manager.jobDirectory(record.nativeDownloadJob)
	folder := record.Folder
	manager.mu.Unlock()
	if err := os.RemoveAll(directory); err != nil {
		return
	}
	if folder != "" {
		parent := filepath.Join(manager.root, filepath.Dir(filepath.FromSlash(folder)))
		if parent != manager.root {
			_ = os.Remove(parent)
		}
	}
}

func (manager *nativeDownloads) requeueFinished(id string) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.loadErr != nil {
		return manager.loadErr
	}
	if manager.closed || manager.moving {
		return errors.New("下载目录正在迁移或队列已关闭，请稍后重试")
	}
	job := manager.jobs[id]
	if job == nil || job.State != "completed" || job.PublicPath == "" {
		return nil
	}
	job.State, job.Error, job.Archived = "queued", "", false
	job.Entry, job.File, job.Key = "", "", ""
	job.PublicURI, job.PublicPath, job.PublicMime = "", "", ""
	job.PublicFolder, job.PublicFile = "", ""
	job.PublicBytes = 0
	if err := manager.saveLocked(); err != nil {
		return err
	}
	manager.scheduleLocked()
	return nil
}
