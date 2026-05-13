package config

import (
	"testing"
	"time"
)

func TestDefaultConfigRTSPReadTimeoutMS(t *testing.T) {
	cfg := defaultConfig()
	if cfg.RTSPReadTimeoutMS != 15000 {
		t.Fatalf("unexpected default rtsp_read_timeout_ms: got=%d want=%d", cfg.RTSPReadTimeoutMS, 15000)
	}
}

func TestMergeServerConfigRTSPReadTimeoutMS(t *testing.T) {
	cfg := defaultConfig()
	v := 9000
	mergeServerConfig(cfg, rawConfig{
		RTSPReadTimeoutMS: &v,
	})
	if cfg.RTSPReadTimeoutMS != v {
		t.Fatalf("unexpected merged rtsp_read_timeout_ms: got=%d want=%d", cfg.RTSPReadTimeoutMS, v)
	}
}

func TestValidateServerConfigSetsRTSPReadTimeoutMSDefaultWhenInvalid(t *testing.T) {
	cfg := defaultConfig()
	cfg.RTSPReadTimeoutMS = 0
	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("validateServerConfig returned error: %v", err)
	}
	if cfg.RTSPReadTimeoutMS != 15000 {
		t.Fatalf("unexpected normalized rtsp_read_timeout_ms: got=%d want=%d", cfg.RTSPReadTimeoutMS, 15000)
	}
}

func TestConfigRTSPReadTimeout(t *testing.T) {
	cfg := defaultConfig()
	cfg.RTSPReadTimeoutMS = 7000

	if got := cfg.RTSPReadTimeout(); got != 7*time.Second {
		t.Fatalf("unexpected timeout duration: got=%s want=%s", got, 7*time.Second)
	}
}
