package stream

import (
	"testing"

	"videostream/internal/config"
)

func TestApplyRuntimeStreamDefaultsForcesFactoryDurabilityMode(t *testing.T) {
	f := &StreamFactory{
		hlsDurabilitySyncMode: config.HLSDurabilitySyncModeBatch,
	}
	in := &config.StreamConfig{
		StreamUID:             "stream_1",
		InputURL:              "rtsp://example.test/live",
		HLSDurabilitySyncMode: config.HLSDurabilitySyncModeAlways,
	}

	out := f.applyRuntimeStreamDefaults(in)
	if out == nil {
		t.Fatal("applyRuntimeStreamDefaults returned nil")
	}
	if out.HLSDurabilitySyncMode != config.HLSDurabilitySyncModeBatch {
		t.Fatalf("HLSDurabilitySyncMode = %q, want %q", out.HLSDurabilitySyncMode, config.HLSDurabilitySyncModeBatch)
	}
}

func TestApplyRuntimeStreamDefaultsUsesAlwaysWhenFactoryModeEmpty(t *testing.T) {
	f := &StreamFactory{}
	in := &config.StreamConfig{
		StreamUID: "stream_2",
		InputURL:  "rtsp://example.test/live",
	}

	out := f.applyRuntimeStreamDefaults(in)
	if out == nil {
		t.Fatal("applyRuntimeStreamDefaults returned nil")
	}
	if out.HLSDurabilitySyncMode != config.HLSDurabilitySyncModeAlways {
		t.Fatalf("HLSDurabilitySyncMode = %q, want %q", out.HLSDurabilitySyncMode, config.HLSDurabilitySyncModeAlways)
	}
}
