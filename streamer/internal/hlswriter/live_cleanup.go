package hlswriter

import (
	"os"
	"path/filepath"
	"strings"
	"videostream/internal/config"
	"videostream/internal/logging"
)

func playlistSegmentSet(pl []string) map[string]struct{} {
	if len(pl) == 0 {
		return nil
	}
	out := make(map[string]struct{})
	for _, line := range pl {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		out[filepath.ToSlash(l)] = struct{}{}
	}
	return out
}

func diffPlaylistSegments(before, after []string) []string {
	beforeSet := playlistSegmentSet(before)
	if len(beforeSet) == 0 {
		return nil
	}
	afterSet := playlistSegmentSet(after)
	out := make([]string, 0, len(beforeSet))
	for rel := range beforeSet {
		if _, ok := afterSet[rel]; !ok {
			out = append(out, rel)
		}
	}
	return out
}

func cleanupLiveOnlyStorage(sc *config.StreamConfig, state *SegmentState) {
	if sc == nil || state == nil || sc.OutputDir == "" {
		return
	}
	absOut, err := filepath.Abs(filepath.Clean(sc.OutputDir))
	if err != nil {
		logging.Warnf("live_only.cleanup: failed to resolve output_dir uid=%s err=%v", sc.StreamUID, err)
		return
	}
	keep := playlistSegmentSet(state.LivePlaylist)

	_ = filepath.Walk(absOut, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info == nil {
			return nil
		}
		if info.IsDir() {
			return nil
		}
		name := info.Name()
		if name == "index.m3u8" {
			return nil
		}
		if name == "archive.bin" {
			_ = os.Remove(path)
			return nil
		}
		if !strings.HasSuffix(name, ".ts") {
			return nil
		}

		rel, err := filepath.Rel(absOut, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if len(keep) > 0 {
			if _, ok := keep[rel]; ok {
				return nil
			}
		}

		if err := os.Remove(path); err == nil {
			removeEmptyDirs(filepath.Dir(path), absOut)
		}
		return nil
	})
}

func removeLiveOnlySegments(sc *config.StreamConfig, relPaths []string) {
	if sc == nil || sc.OutputDir == "" || len(relPaths) == 0 {
		return
	}
	absOut, err := filepath.Abs(filepath.Clean(sc.OutputDir))
	if err != nil {
		logging.Warnf("live_only.remove: failed to resolve output_dir uid=%s err=%v", sc.StreamUID, err)
		return
	}
	for _, rel := range relPaths {
		full, ok := resolveOutputPath(absOut, rel)
		if !ok {
			continue
		}
		if err := os.Remove(full); err == nil {
			removeEmptyDirs(filepath.Dir(full), absOut)
		}
	}
}

func resolveOutputPath(absOut string, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", false
	}
	rel = filepath.FromSlash(rel)
	rel = filepath.Clean(rel)
	if rel == "." || rel == ".." || filepath.IsAbs(rel) ||
		strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", false
	}
	full := filepath.Join(absOut, rel)
	fullAbs, err := filepath.Abs(full)
	if err != nil {
		return "", false
	}
	if fullAbs != absOut && !strings.HasPrefix(fullAbs, absOut+string(os.PathSeparator)) {
		return "", false
	}
	return fullAbs, true
}

func removeEmptyDirs(startDir, stopDir string) {
	if startDir == "" || stopDir == "" {
		return
	}
	dir := startDir
	for {
		if dir == stopDir {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return
		}
		dir = parent
	}
}
