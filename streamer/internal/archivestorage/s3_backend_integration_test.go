package archivestorage

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"videostream/internal/config"
)

func TestS3BackendIntegrationReadWriteDelete(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-authoritative integration test")
	}
	if testing.Short() {
		t.Skip("integration test skipped with -short")
	}

	_, streamCfg, backendCfg := loadIntegrationS3Config(t)
	backend, err := NewS3BackendFromConfig(backendCfg)
	if err != nil {
		t.Fatalf("NewS3BackendFromConfig() failed: %v", err)
	}

	testPrefix := fmt.Sprintf("integration/archivestorage/%d", time.Now().UnixNano())
	relPath := testPrefix + "/segment.ts"
	ref := ObjectRef{
		BackendName:  backend.Name(),
		ObjectKey:    relPath,
		RelativePath: relPath,
	}

	payload := []byte("integration-payload")
	meta := PutMeta{ContentType: "video/MP2T"}

	t.Cleanup(func() {
		_ = backend.Delete(streamCfg, ref)
	})

	putStat, err := backend.Put(streamCfg, ref, bytes.NewReader(payload), meta)
	if err != nil {
		t.Fatalf("Put() failed for backend %q in bucket %q: %v", backend.Name(), backendCfg.Bucket, err)
	}
	if putStat.Size != int64(len(payload)) {
		t.Fatalf("Put() size = %d, want %d", putStat.Size, len(payload))
	}

	stat, err := backend.Stat(streamCfg, ref)
	if err != nil {
		t.Fatalf("Stat() failed after Put: %v", err)
	}
	if stat.Size != int64(len(payload)) {
		t.Fatalf("Stat() size = %d, want %d", stat.Size, len(payload))
	}

	obj, err := backend.Open(streamCfg, ref)
	if err != nil {
		t.Fatalf("Open() failed after Put: %v", err)
	}
	if obj == nil {
		t.Fatal("Open() returned nil object")
	}
	readPayload, err := io.ReadAll(obj.Reader)
	_ = obj.Reader.Close()
	if err != nil {
		t.Fatalf("Open() reader read failed: %v", err)
	}
	if !bytes.Equal(readPayload, payload) {
		t.Fatalf("Open() payload mismatch: got=%q want=%q", string(readPayload), string(payload))
	}

	if err := backend.Delete(streamCfg, ref); err != nil {
		t.Fatalf("Delete() failed: %v", err)
	}

	if _, err := backend.Stat(streamCfg, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat() after delete error = %v, want ErrNotFound", err)
	}
	if _, err := backend.Open(streamCfg, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open() after delete error = %v, want ErrNotFound", err)
	}
}

func loadIntegrationS3Config(t *testing.T) (*config.Config, *config.StreamConfig, config.StorageBackendConfig) {
	t.Helper()

	candidates := make([]string, 0, 3)
	if envPath := strings.TrimSpace(os.Getenv("MEDIA_SERVER_CONFIG")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	candidates = append(candidates, "config.toml", "../../config.toml")

	var configPath string
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			configPath = candidate
			break
		}
	}
	if configPath == "" {
		t.Skipf("integration config not found (checked: %s)", strings.Join(candidates, ", "))
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load(%q) failed: %v", configPath, err)
	}

	backendByName := make(map[string]config.StorageBackendConfig, len(cfg.StorageBackends))
	for _, backendCfg := range cfg.StorageBackends {
		if strings.EqualFold(strings.TrimSpace(backendCfg.Type), "s3") {
			backendByName[strings.TrimSpace(backendCfg.Name)] = backendCfg
		}
	}
	if len(backendByName) == 0 {
		t.Skipf("no s3 backend configured in %q", configPath)
	}

	for i := range cfg.Streams {
		streamCfg := &cfg.Streams[i]
		backendName := strings.TrimSpace(streamCfg.ArchiveOffloadBackend)
		if backendName == "" {
			continue
		}
		if backendCfg, ok := backendByName[backendName]; ok {
			return cfg, streamCfg, backendCfg
		}
	}

	for _, backendCfg := range cfg.StorageBackends {
		if strings.EqualFold(strings.TrimSpace(backendCfg.Type), "s3") {
			return cfg, nil, backendCfg
		}
	}

	t.Fatalf("failed to pick configured s3 backend from %q", configPath)
	return nil, nil, config.StorageBackendConfig{}
}
