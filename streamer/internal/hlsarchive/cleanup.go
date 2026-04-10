package hlsarchive

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/logging"
)

const cleanupBatchSize = 512

// CleanupArchive removes old archive segments based on index policy and prunes old hour directories.
func CleanupArchive(outputDir string, depthHours int) {
	if depthHours <= 0 || strings.TrimSpace(outputDir) == "" {
		return
	}

	now := time.Now().Local()
	threshold := now.Truncate(time.Hour).Add(-time.Duration(depthHours) * time.Hour)

	removedByIndex := cleanupIndexedSegments(outputDir, threshold)
	removedDirs := cleanupHourDirs(outputDir, threshold)

	if removedByIndex > 0 || removedDirs > 0 {
		logging.Infof("CleanupArchive: output=%s removed_segments=%d removed_dirs=%d threshold=%s",
			outputDir, removedByIndex, removedDirs, threshold.Format(time.RFC3339))
	}
}

func cleanupIndexedSegments(outputDir string, threshold time.Time) int {
	idx, err := archiveindex.Acquire(outputDir)
	if err != nil {
		logging.Warnf("CleanupArchive: open index failed for %s: %v", outputDir, err)
		return 0
	}
	defer func() {
		if relErr := archiveindex.Release(outputDir); relErr != nil {
			logging.Warnf("CleanupArchive: release index failed for %s: %v", outputDir, relErr)
		}
	}()

	removed := 0
	for {
		candidates, err := idx.QueryCleanupCandidates(nil, threshold, cleanupBatchSize)
		if err != nil {
			logging.Warnf("CleanupArchive: query cleanup candidates failed for %s: %v", outputDir, err)
			return removed
		}
		if len(candidates) == 0 {
			return removed
		}

		for _, seg := range candidates {
			fullPath, ok := resolveUnderOutput(outputDir, seg.RelativePath)
			if ok {
				if err := os.Remove(fullPath); err != nil && !os.IsNotExist(err) {
					logging.Warnf("CleanupArchive: remove segment failed path=%s id=%d err=%v", fullPath, seg.ID, err)
				} else {
					removeEmptyParents(filepath.Dir(fullPath), outputDir)
				}
			}

			if err := idx.DeleteSegmentByID(nil, seg.ID); err != nil {
				logging.Warnf("CleanupArchive: delete index row failed id=%d rel=%s err=%v", seg.ID, seg.RelativePath, err)
				continue
			}
			removed++
		}

		if len(candidates) < cleanupBatchSize {
			return removed
		}
	}
}

func cleanupHourDirs(outputDir string, threshold time.Time) int {
	absOutput, err := filepath.Abs(filepath.Clean(outputDir))
	if err != nil {
		return 0
	}
	removed := 0
	_ = filepath.WalkDir(absOutput, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d == nil || !d.IsDir() || path == absOutput {
			return nil
		}

		hourStart, ok := parseHourStart(absOutput, path, threshold.Location())
		if !ok {
			return nil
		}

		if hourStart.Add(time.Hour).After(threshold) {
			return nil
		}
		if err := os.RemoveAll(path); err != nil && !os.IsNotExist(err) {
			logging.Warnf("CleanupArchive: remove hour dir failed path=%s err=%v", path, err)
			return nil
		}
		removeEmptyParents(filepath.Dir(path), absOutput)
		removed++
		return filepath.SkipDir
	})
	return removed
}

func parseHourStart(outputRoot string, hourPath string, loc *time.Location) (time.Time, bool) {
	rel, err := filepath.Rel(outputRoot, hourPath)
	if err != nil {
		return time.Time{}, false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 4 {
		return time.Time{}, false
	}

	year, err := strconv.Atoi(parts[0])
	if err != nil {
		return time.Time{}, false
	}
	month, err := strconv.Atoi(parts[1])
	if err != nil || month < 1 || month > 12 {
		return time.Time{}, false
	}
	day, err := strconv.Atoi(parts[2])
	if err != nil || day < 1 || day > 31 {
		return time.Time{}, false
	}
	hour, err := strconv.Atoi(parts[3])
	if err != nil || hour < 0 || hour > 23 {
		return time.Time{}, false
	}
	return time.Date(year, time.Month(month), day, hour, 0, 0, 0, loc), true
}

func resolveUnderOutput(outputDir string, relPath string) (string, bool) {
	absOutput, err := filepath.Abs(filepath.Clean(outputDir))
	if err != nil {
		return "", false
	}
	rel := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relPath)))
	if rel == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", false
	}
	full := filepath.Join(absOutput, rel)
	absFull, err := filepath.Abs(full)
	if err != nil {
		return "", false
	}
	if absFull != absOutput && !strings.HasPrefix(absFull, absOutput+string(os.PathSeparator)) {
		return "", false
	}
	return absFull, true
}

func removeEmptyParents(startDir, stopDir string) {
	current := filepath.Clean(startDir)
	stop := filepath.Clean(stopDir)
	for current != "" && current != "." && current != stop {
		entries, err := os.ReadDir(current)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(current); err != nil {
			return
		}
		parent := filepath.Dir(current)
		if parent == current {
			return
		}
		current = parent
	}
}
