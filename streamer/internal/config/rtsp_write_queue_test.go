package config

import (
	"strings"
	"testing"
)

func TestDefaultConfigRTSPWriteQueueSize(t *testing.T) {
	cfg := defaultConfig()
	if cfg.RTSPWriteQueueSize != 16384 {
		t.Fatalf("unexpected default rtsp_write_queue_size: got=%d want=%d", cfg.RTSPWriteQueueSize, 16384)
	}
	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("default config must validate: %v", err)
	}
}

func TestValidateServerConfigRejectsInvalidRTSPWriteQueueSize(t *testing.T) {
	tests := []struct {
		name    string
		size    int
		wantErr string
	}{
		{name: "zero", size: 0, wantErr: "must be > 0"},
		{name: "negative", size: -1, wantErr: "must be > 0"},
		{name: "not_power_of_two", size: 3000, wantErr: "power of two"},
	}

	for _, tc := range tests {
		cfg := defaultConfig()
		cfg.RTSPWriteQueueSize = tc.size
		err := validateServerConfig(cfg)
		if err == nil {
			t.Fatalf("%s: expected error, got nil", tc.name)
		}
		if !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
	}
}

func TestValidateServerConfigAcceptsRTSPWriteQueueSizePowerOfTwo(t *testing.T) {
	cfg := defaultConfig()
	cfg.RTSPWriteQueueSize = 4096
	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}
}

func TestMergeServerConfigRTSPWriteQueueSize(t *testing.T) {
	cfg := defaultConfig()
	v := 2048
	mergeServerConfig(cfg, rawConfig{
		RTSPWriteQueueSize: &v,
	})
	if cfg.RTSPWriteQueueSize != v {
		t.Fatalf("unexpected merged rtsp_write_queue_size: got=%d want=%d", cfg.RTSPWriteQueueSize, v)
	}
}
