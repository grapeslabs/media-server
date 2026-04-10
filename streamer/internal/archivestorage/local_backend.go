package archivestorage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"videostream/internal/config"
)

type LocalBackend struct{}

func NewLocalBackend() *LocalBackend {
	return &LocalBackend{}
}

func (b *LocalBackend) Name() string {
	return "local"
}

func (b *LocalBackend) OpenSegment(sc *config.StreamConfig, relPath string) (*SegmentObject, error) {
	if sc == nil {
		return nil, fmt.Errorf("nil stream config")
	}
	fullPath, err := ResolveLocalSegmentPath(sc.OutputDir, relPath)
	if err != nil {
		return nil, err
	}

	f, err := os.Open(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, ErrNotFound
	}

	return &SegmentObject{
		Name:        filepath.Base(fullPath),
		Size:        info.Size(),
		ModTime:     info.ModTime(),
		ContentType: "video/MP2T",
		Reader:      f,
	}, nil
}

func ResolveLocalSegmentPath(outputDir string, relPath string) (string, error) {
	rel := strings.TrimSpace(relPath)
	if rel == "" {
		return "", fmt.Errorf("empty path")
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".ts") {
		return "", fmt.Errorf("only .ts allowed")
	}

	baseAbs, err := filepath.Abs(filepath.Clean(outputDir))
	if err != nil {
		return "", fmt.Errorf("resolve output dir: %w", err)
	}

	joined := filepath.Join(baseAbs, filepath.FromSlash(rel))
	fullAbs, err := filepath.Abs(filepath.Clean(joined))
	if err != nil {
		return "", fmt.Errorf("resolve full path: %w", err)
	}
	if fullAbs != baseAbs && !strings.HasPrefix(fullAbs, baseAbs+string(os.PathSeparator)) {
		return "", fmt.Errorf("forbidden")
	}
	return fullAbs, nil
}
