package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadStorageBackendsWithValidFlatConfig(t *testing.T) {
	path := writeConfigForTest(t, `
base_archive_dir = "/var/www"

[[storage_backends]]
name = "archive-s3"
type = "s3"
endpoint = "s3.example.com"
bucket = "segments"
access_key_id = "key"
secret_access_key = "secret"
region = "us-east-1"
prefix = "archive"
use_ssl = true
max_concurrent_uploads = 2

[[streams]]
stream_uid = "cam-1"
input_url = "rtsp://example.com/live"
enable_hls = true
enable_rtsp = false
archive_offload_backend = ""
archive_local_retention_hours = 0

[[streams]]
stream_uid = "cam-2"
input_url = "rtsp://example.com/live2"
enable_hls = true
enable_rtsp = false
archive_offload_backend = "archive-s3"
archive_local_retention_hours = 24
`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("expected successful load, got error: %v", err)
	}
	if len(cfg.StorageBackends) != 1 {
		t.Fatalf("unexpected storage_backends length: got=%d want=1", len(cfg.StorageBackends))
	}
	if cfg.StorageBackends[0].Name != "archive-s3" {
		t.Fatalf("unexpected backend name: got=%q want=%q", cfg.StorageBackends[0].Name, "archive-s3")
	}
	if cfg.StorageBackends[0].Type != "s3" {
		t.Fatalf("unexpected backend type: got=%q want=%q", cfg.StorageBackends[0].Type, "s3")
	}
	if len(cfg.Streams) != 2 {
		t.Fatalf("unexpected streams length: got=%d want=2", len(cfg.Streams))
	}
	if cfg.Streams[0].ArchiveOffloadBackend != "" {
		t.Fatalf("expected empty offload backend for first stream, got=%q", cfg.Streams[0].ArchiveOffloadBackend)
	}
	if cfg.Streams[1].ArchiveOffloadBackend != "archive-s3" {
		t.Fatalf("unexpected stream offload backend: got=%q want=%q", cfg.Streams[1].ArchiveOffloadBackend, "archive-s3")
	}
	if cfg.Streams[1].ArchiveLocalRetentionHours != 24 {
		t.Fatalf("unexpected archive_local_retention_hours: got=%d want=24", cfg.Streams[1].ArchiveLocalRetentionHours)
	}
}

func TestLoadStorageBackendsRejectsInvalidBackendReference(t *testing.T) {
	path := writeConfigForTest(t, `
base_archive_dir = "/var/www"

[[storage_backends]]
name = "archive-ftp"
type = "ftp"
host = "ftp.example.com"
username = "user"
password = "pass"
base_path = "/archive"

[[streams]]
stream_uid = "cam-1"
input_url = "rtsp://example.com/live"
enable_hls = true
enable_rtsp = false
archive_offload_backend = "missing-backend"
`)

	_, err := Load(path)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "is not defined in storage_backends") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLoadStorageBackendsRejectsUnknownBackendKey(t *testing.T) {
	path := writeConfigForTest(t, `
base_archive_dir = "/var/www"

[[storage_backends]]
name = "archive-ftp"
type = "ftp"
host = "ftp.example.com"
username = "user"
password = "pass"
base_path = "/archive"
unknown_key = "bad"
`)

	_, err := Load(path)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "unknown key 'unknown_key'") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func writeConfigForTest(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(strings.TrimSpace(content)+"\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}
