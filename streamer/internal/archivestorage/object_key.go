package archivestorage

import (
	"fmt"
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
