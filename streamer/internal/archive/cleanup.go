package archive

import (
	"io/fs"
	"videostream/internal/logging"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (m *Manager) StartCleanupWorker() {
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			m.CleanupOldFiles()
		}
	}()
}

func (m *Manager) CleanupOldFiles() {
	release, ok := m.acquireCleanupLock()
	if !ok {
		return
	}
	defer release()

	now := time.Now().UTC()
	removedCount := 0

	statusFiles, err := os.ReadDir(m.statusDir)
	if err != nil {
		logging.Errorf("archive.cleanup: failed to read status dir %s: %v", m.statusDir, err)
		return
	}
	for _, entry := range statusFiles {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		requestID := NormalizeRequestID(strings.TrimSuffix(entry.Name(), ".json"))
		statusPath := m.statusPath(requestID)
		if !IsValidRequestID(requestID) {
			if err := os.Remove(statusPath); err == nil {
				removedCount++
			}
			continue
		}

		task, err := m.loadTask(requestID)
		if err != nil {
			if m.hasTaskInMemory(requestID) {
				continue
			}
			logging.Warnf("archive.cleanup: skipping unreadable status file %s: %v", statusPath, err)
			continue
		}

		if task.ExpiresAt == nil {
			logging.Warnf("archive.cleanup: skip task %s (expires_at is nil)", requestID)
			continue
		}

		if !task.ExpiresAt.After(now) {
			logging.Infof("archive.cleanup: expiring task request_id=%s expires_at=%s now=%s",
				requestID, task.ExpiresAt.UTC().Format(time.RFC3339), now.Format(time.RFC3339))
			m.StopProcess(requestID)
			mp4Path := task.Path
			if mp4Path == "" {
				mp4Path = m.archivePathByRequestID(requestID)
			}
			m.removeTaskFiles(requestID, mp4Path)
			m.cleanupEmptyStreamDir(requestID)
			m.mu.Lock()
			delete(m.tasks, requestID)
			delete(m.processes, requestID)
			m.mu.Unlock()
			removedCount++
		}
	}

	_ = filepath.WalkDir(m.archiveDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d == nil || !d.IsDir() {
			return nil
		}
		if path == m.archiveDir {
			return nil
		}
		entries, err := os.ReadDir(path)
		if err == nil && len(entries) == 0 {
			if err := os.Remove(path); err == nil {
				removedCount++
			}
		}
		return nil
	})

	if removedCount > 0 {
		logging.Infof("archive.cleanup: removed %d archive artifacts", removedCount)
	}
}

func (m *Manager) acquireCleanupLock() (func(), bool) {
	lockPath := filepath.Join(m.statusDir, ".delete_lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return nil, false
	}

	release := func() {
		_ = lockFile.Close()
		_ = os.Remove(lockPath)
	}
	return release, true
}
