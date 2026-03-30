package cameradiscovery

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func saveScanAtomic(dir string, task *ScanTask) error {
	if task == nil {
		return fmt.Errorf("nil task")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	name := safeScanFilename(task.ScanID)
	if name == "" {
		return fmt.Errorf("invalid scan id")
	}
	finalPath := filepath.Join(dir, name)
	tmpPath := finalPath + ".tmp"

	data, err := json.Marshal(task)
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func loadAllScans(dir string) ([]*ScanTask, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]*ScanTask, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var task ScanTask
		if err := json.Unmarshal(data, &task); err != nil {
			continue
		}
		if strings.TrimSpace(task.ScanID) == "" {
			continue
		}
		out = append(out, &task)
	}
	return out, nil
}

func deleteScanArtifacts(statusDir string, screenshotDir string, scanID string) {
	if statusDir != "" {
		_ = os.Remove(filepath.Join(statusDir, safeScanFilename(scanID)))
	}
	if screenshotDir != "" {
		_ = os.RemoveAll(filepath.Join(screenshotDir, scanID))
	}
}

func safeScanFilename(scanID string) string {
	s := strings.TrimSpace(scanID)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "\\", "_")
	return s + ".json"
}

