package archivestorage

import (
	"fmt"
	"path"
	"strings"
	"time"
)

func normalizeBackendObjectKey(prefix string, ref ObjectRef) (string, error) {
	raw := strings.TrimSpace(ref.ObjectKey)
	if raw == "" {
		raw = strings.TrimSpace(ref.RelativePath)
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("absolute object key is forbidden")
	}
	key, err := normalizeS3Path(raw)
	if err != nil {
		return "", err
	}
	return joinRemotePrefix(prefix, key), nil
}

func tempUploadObjectKey(finalKey string) string {
	return fmt.Sprintf("%s.part.%d", finalKey, time.Now().UTC().UnixNano())
}

func remoteParentDirsBelowBoundary(objectKey string, boundary string) []string {
	key := strings.Trim(strings.TrimSpace(objectKey), "/")
	if key == "" {
		return nil
	}

	stopAt := strings.Trim(strings.TrimSpace(boundary), "/")
	dir := strings.Trim(path.Dir(key), "/")
	if dir == "" || dir == "." {
		return nil
	}

	out := make([]string, 0, 4)
	for dir != "" && dir != "." {
		if stopAt != "" && dir == stopAt {
			break
		}
		out = append(out, dir)
		dir = strings.Trim(path.Dir(dir), "/")
	}
	return out
}
