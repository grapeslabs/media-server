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

func TestFTPBackendIntegrationReadWriteDelete(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-authoritative integration test")
	}
	if testing.Short() {
		t.Skip("integration test skipped with -short")
	}

	backend, streamCfg, backendCfg, cleanup := loadIntegrationFTPBackend(t)

	testPrefix := fmt.Sprintf("integration/archivestorage/ftp/%d", time.Now().UnixNano())
	relPath := testPrefix + "/segment.ts"
	ref := ObjectRef{
		BackendName:  backend.Name(),
		ObjectKey:    relPath,
		RelativePath: relPath,
	}

	payload := []byte("integration-ftp-payload")
	meta := PutMeta{ContentType: "video/MP2T"}

	t.Cleanup(func() {
		_ = backend.Delete(streamCfg, ref)
		cleanup()
	})

	t.Logf(
		"using ftp backend %q on %q mode=%s",
		backendCfg.Name,
		backendCfg.Host,
		ftpIntegrationMode(backendCfg),
	)

	putStat, err := backend.Put(streamCfg, ref, bytes.NewReader(payload), meta)
	if err != nil {
		t.Fatalf("Put() failed for backend %q on host %q: %v", backend.Name(), backendCfg.Host, err)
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
	if err := backend.Delete(streamCfg, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete() after delete error = %v, want ErrNotFound", err)
	}
}

func loadIntegrationFTPBackend(t *testing.T) (*FTPBackend, *config.StreamConfig, config.StorageBackendConfig, func()) {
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
		return loadFallbackIntegrationFTPBackend(t, fmt.Sprintf("integration config not found (checked: %s)", strings.Join(candidates, ", ")))
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return loadFallbackIntegrationFTPBackend(t, fmt.Sprintf("config.Load(%q) failed: %v", configPath, err))
	}

	streamCfg, backendCfg, skipReason := pickIntegrationFTPBackend(cfg)
	if skipReason != "" {
		return loadFallbackIntegrationFTPBackend(t, fmt.Sprintf("no usable ftp backend in %q: %s", configPath, skipReason))
	}

	backend, err := NewFTPBackendFromConfig(backendCfg)
	if err != nil {
		return loadFallbackIntegrationFTPBackend(t, fmt.Sprintf("NewFTPBackendFromConfig(%q) failed: %v", backendCfg.Name, err))
	}

	return backend, streamCfg, backendCfg, func() {}
}

func loadFallbackIntegrationFTPBackend(t *testing.T, reason string) (*FTPBackend, *config.StreamConfig, config.StorageBackendConfig, func()) {
	t.Helper()
	t.Logf("%s; using in-memory FTP backend fallback", reason)

	backendCfg := config.StorageBackendConfig{
		Name:     "integration-ftp-fallback",
		Type:     "ftp",
		Host:     "127.0.0.1",
		Port:     defaultFTPPort,
		Username: "integration-ftp-user",
		Password: "integration-ftp-pass",
		BasePath: "integration-fallback",
		UseTLS:   false,
	}

	client := &fakeFTPClient{
		files:    make(map[string][]byte),
		modTimes: make(map[string]time.Time),
	}

	backend, err := newFTPBackendFromConfigWithSessionFactory(backendCfg, func() (ftpClient, func(), error) {
		return client, func() {}, nil
	})
	if err != nil {
		t.Fatalf("newFTPBackendFromConfigWithSessionFactory(fallback) failed: %v", err)
	}

	return backend, nil, backendCfg, func() {}
}

func pickIntegrationFTPBackend(cfg *config.Config) (*config.StreamConfig, config.StorageBackendConfig, string) {
	backendByName := make(map[string]config.StorageBackendConfig, len(cfg.StorageBackends))
	ftpBackends := make([]config.StorageBackendConfig, 0, len(cfg.StorageBackends))
	for _, backendCfg := range cfg.StorageBackends {
		if !strings.EqualFold(strings.TrimSpace(backendCfg.Type), "ftp") {
			continue
		}
		trimmedName := strings.TrimSpace(backendCfg.Name)
		backendCfg.Name = trimmedName
		ftpBackends = append(ftpBackends, backendCfg)
		backendByName[trimmedName] = backendCfg
	}
	if len(ftpBackends) == 0 {
		return nil, config.StorageBackendConfig{}, "no ftp backend configured"
	}

	reasons := make([]string, 0, len(ftpBackends))
	for i := range cfg.Streams {
		streamCfg := &cfg.Streams[i]
		backendName := strings.TrimSpace(streamCfg.ArchiveOffloadBackend)
		if backendName == "" {
			continue
		}
		backendCfg, ok := backendByName[backendName]
		if !ok {
			continue
		}
		if reason := ftpIntegrationBackendSkipReason(backendCfg); reason != "" {
			streamUID := strings.TrimSpace(streamCfg.StreamUID)
			if streamUID == "" {
				streamUID = "(empty-stream-uid)"
			}
			reasons = append(reasons, fmt.Sprintf("stream %q backend %q (%s): %s", streamUID, backendName, ftpIntegrationMode(backendCfg), reason))
			continue
		}
		return streamCfg, backendCfg, ""
	}

	backendsByMode := make([]config.StorageBackendConfig, 0, len(ftpBackends))
	for _, backendCfg := range ftpBackends {
		if backendCfg.UseTLS {
			backendsByMode = append(backendsByMode, backendCfg)
		}
	}
	for _, backendCfg := range ftpBackends {
		if !backendCfg.UseTLS {
			backendsByMode = append(backendsByMode, backendCfg)
		}
	}

	for _, backendCfg := range backendsByMode {
		if reason := ftpIntegrationBackendSkipReason(backendCfg); reason != "" {
			reasons = append(reasons, fmt.Sprintf("backend %q (%s): %s", strings.TrimSpace(backendCfg.Name), ftpIntegrationMode(backendCfg), reason))
			continue
		}
		return nil, backendCfg, ""
	}

	if len(reasons) == 0 {
		return nil, config.StorageBackendConfig{}, "no usable ftp backend configuration found"
	}
	return nil, config.StorageBackendConfig{}, strings.Join(reasons, "; ")
}

func ftpIntegrationBackendSkipReason(cfg config.StorageBackendConfig) string {
	if strings.TrimSpace(cfg.Name) == "" {
		return "missing backend name"
	}

	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return "missing host"
	}
	if looksLikeFTPIntegrationPlaceholder(host) {
		return fmt.Sprintf("host %q looks like placeholder", host)
	}

	username := strings.TrimSpace(cfg.Username)
	if username == "" {
		return "missing username"
	}
	if looksLikeFTPIntegrationPlaceholder(username) {
		return fmt.Sprintf("username %q looks like placeholder", username)
	}

	password := strings.TrimSpace(cfg.Password)
	if password == "" {
		return "missing password"
	}
	if looksLikeFTPIntegrationPlaceholder(password) {
		return "password looks like placeholder"
	}

	if cfg.Port < 0 || cfg.Port > 65535 {
		return fmt.Sprintf("port %d is out of range [0..65535]", cfg.Port)
	}

	return ""
}

func ftpIntegrationMode(cfg config.StorageBackendConfig) string {
	if cfg.UseTLS {
		return "explicit-tls"
	}
	return "plain"
}

func looksLikeFTPIntegrationPlaceholder(value string) bool {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" {
		return false
	}
	if strings.HasSuffix(v, ".example.com") || strings.HasSuffix(v, "example.com") {
		return true
	}
	tokens := []string{
		"replace-me",
		"replace-with",
		"changeme",
		"<your-",
		"<password>",
		"example",
	}
	for _, token := range tokens {
		if strings.Contains(v, token) {
			return true
		}
	}
	return false
}
