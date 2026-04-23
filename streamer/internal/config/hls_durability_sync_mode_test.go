package config

import (
	"strings"
	"testing"
)

func TestValidateServerConfigDefaultsHLSDurabilitySyncMode(t *testing.T) {
	cfg := defaultConfig()
	cfg.HLSDurabilitySyncMode = ""

	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("validateServerConfig() failed: %v", err)
	}
	if cfg.HLSDurabilitySyncMode != HLSDurabilitySyncModeAlways {
		t.Fatalf("HLSDurabilitySyncMode = %q, want %q", cfg.HLSDurabilitySyncMode, HLSDurabilitySyncModeAlways)
	}
}

func TestValidateServerConfigRejectsInvalidHLSDurabilitySyncMode(t *testing.T) {
	cfg := defaultConfig()
	cfg.HLSDurabilitySyncMode = "burst"

	err := validateServerConfig(cfg)
	if err == nil {
		t.Fatal("expected validation error for invalid hls_durability_sync_mode")
	}
	if !strings.Contains(err.Error(), "hls_durability_sync_mode") {
		t.Fatalf("error = %v, want hls_durability_sync_mode validation details", err)
	}
}

func TestLoadPropagatesHLSDurabilitySyncModeToStreams(t *testing.T) {
	path := writeConfigForTest(t, `
base_archive_dir = "/var/www"
hls_durability_sync_mode = "batch"

[[streams]]
stream_uid = "cam-1"
input_url = "rtsp://example.com/live"
enable_hls = true
enable_rtsp = false
`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if cfg.HLSDurabilitySyncMode != HLSDurabilitySyncModeBatch {
		t.Fatalf("HLSDurabilitySyncMode = %q, want %q", cfg.HLSDurabilitySyncMode, HLSDurabilitySyncModeBatch)
	}
	if len(cfg.Streams) != 1 {
		t.Fatalf("streams len = %d, want 1", len(cfg.Streams))
	}
	if cfg.Streams[0].HLSDurabilitySyncMode != HLSDurabilitySyncModeBatch {
		t.Fatalf("stream HLSDurabilitySyncMode = %q, want %q", cfg.Streams[0].HLSDurabilitySyncMode, HLSDurabilitySyncModeBatch)
	}
}
