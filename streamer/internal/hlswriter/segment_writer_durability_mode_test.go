package hlswriter

import (
	"testing"

	"videostream/internal/config"
)

func TestUseBatchDurabilitySyncCreatesSinkOnDemand(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:             "uid_batch_sink",
		OutputDir:             t.TempDir(),
		HLSDurabilitySyncMode: config.HLSDurabilitySyncModeBatch,
	}
	state := &SegmentState{}

	if ok := useBatchDurabilitySync(sc, state); !ok {
		t.Fatal("useBatchDurabilitySync() = false, want true")
	}
	if state.DurabilitySync == nil {
		t.Fatal("DurabilitySync = nil, want initialized sink")
	}
}

func TestUseBatchDurabilitySyncRejectsAlwaysMode(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:             "uid_always",
		OutputDir:             t.TempDir(),
		HLSDurabilitySyncMode: config.HLSDurabilitySyncModeAlways,
	}
	state := &SegmentState{}

	if ok := useBatchDurabilitySync(sc, state); ok {
		t.Fatal("useBatchDurabilitySync() = true, want false for always mode")
	}
}
