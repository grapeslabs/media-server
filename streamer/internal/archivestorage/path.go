package archivestorage

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func ResolvePathWithinOutput(outputDir string, relPath string) (string, error) {
	base := strings.TrimSpace(outputDir)
	if base == "" {
		return "", fmt.Errorf("empty output dir")
	}
	baseAbs, err := filepath.Abs(filepath.Clean(base))
	if err != nil {
		return "", fmt.Errorf("resolve output dir: %w", err)
	}

	rawRel := strings.TrimSpace(relPath)
	if rawRel == "" {
		return "", fmt.Errorf("empty path")
	}
	normalizedRel := strings.ReplaceAll(rawRel, "\\", "/")
	if strings.HasPrefix(normalizedRel, "/") {
		return "", fmt.Errorf("absolute path is forbidden")
	}

	cleanRel := filepath.Clean(filepath.FromSlash(normalizedRel))
	if cleanRel == "." || cleanRel == ".." || filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("forbidden")
	}

	fullPath := filepath.Join(baseAbs, cleanRel)
	fullAbs, err := filepath.Abs(filepath.Clean(fullPath))
	if err != nil {
		return "", fmt.Errorf("resolve full path: %w", err)
	}
	if fullAbs != baseAbs && !strings.HasPrefix(fullAbs, baseAbs+string(os.PathSeparator)) {
		return "", fmt.Errorf("forbidden")
	}
	return fullAbs, nil
}

func ResolveLocalSegmentPath(outputDir string, relPath string) (string, error) {
	rel := strings.TrimSpace(relPath)
	if rel == "" {
		return "", fmt.Errorf("empty path")
	}
	if !strings.HasSuffix(strings.ToLower(rel), ".ts") {
		return "", fmt.Errorf("only .ts allowed")
	}
	return ResolvePathWithinOutput(outputDir, rel)
}

func BuildRemoteObjectKey(streamUID string, relPath string) (string, error) {
	streamComponent, err := normalizeS3Path(streamUID)
	if err != nil {
		return "", fmt.Errorf("invalid stream uid for object key: %w", err)
	}
	pathComponent, err := normalizeS3Path(relPath)
	if err != nil {
		return "", fmt.Errorf("invalid relative path for object key: %w", err)
	}
	return path.Join(streamComponent, pathComponent), nil
}

func joinRemotePrefix(prefix string, key string) string {
	trimmedPrefix := strings.Trim(strings.TrimSpace(prefix), "/")
	if trimmedPrefix == "" {
		return key
	}
	if key == trimmedPrefix || strings.HasPrefix(key, trimmedPrefix+"/") {
		return key
	}
	return trimmedPrefix + "/" + key
}
