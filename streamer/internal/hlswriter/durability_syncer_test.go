package hlswriter

import (
	"os"
	"strings"
	"testing"
	"videostream/internal/config"
)

type durabilitySinkStub struct {
	enqueued []string
	stopped  int
}

func (s *durabilitySinkStub) Enqueue(finalPath string) {
	s.enqueued = append(s.enqueued, finalPath)
}

func (s *durabilitySinkStub) StopAndFlush() {
	s.stopped++
}

func TestCloseCurrentSegmentAlwaysModeSyncsFile(t *testing.T) {
	resetDurabilityMetricsForTests()
	sc := newLifecycleTestConfig(t, t.Name(), false)
	sc.HLSDurabilitySyncMode = config.HLSDurabilitySyncModeAlways
	state, _, _ := startLifecycleTestSegment(t, sc, false, 10.0)
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)

	origSync := syncSegmentFile
	t.Cleanup(func() {
		syncSegmentFile = origSync
	})
	syncCalls := 0
	syncSegmentFile = func(_ *os.File) error {
		syncCalls++
		return nil
	}

	CloseCurrentSegment(state, sc, 14.0)

	if syncCalls != 1 {
		t.Fatalf("sync calls = %d, want 1 in always mode", syncCalls)
	}
	metrics := DurabilityMetricsSnapshot()
	if metrics.AlwaysSyncCalls != 1 {
		t.Fatalf("AlwaysSyncCalls = %d, want 1", metrics.AlwaysSyncCalls)
	}
	if metrics.AlwaysSyncErrors != 0 {
		t.Fatalf("AlwaysSyncErrors = %d, want 0", metrics.AlwaysSyncErrors)
	}
}

func TestCloseCurrentSegmentBatchModeEnqueuesAndSkipsImmediateSync(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	sc.HLSDurabilitySyncMode = config.HLSDurabilitySyncModeBatch
	state, _, _ := startLifecycleTestSegment(t, sc, false, 20.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)

	sink := &durabilitySinkStub{}
	state.DurabilitySync = sink

	origSync := syncSegmentFile
	t.Cleanup(func() {
		syncSegmentFile = origSync
	})
	syncCalls := 0
	syncSegmentFile = func(_ *os.File) error {
		syncCalls++
		return nil
	}

	CloseCurrentSegment(state, sc, 24.0)

	if syncCalls != 0 {
		t.Fatalf("sync calls = %d, want 0 in batch mode", syncCalls)
	}
	if len(sink.enqueued) != 1 {
		t.Fatalf("enqueued paths = %d, want 1", len(sink.enqueued))
	}
	wantPath := strings.TrimSuffix(tmpPath, tmpSuffix)
	if sink.enqueued[0] != wantPath {
		t.Fatalf("enqueued path = %q, want %q", sink.enqueued[0], wantPath)
	}
}

func TestStopDurabilitySyncResetsSink(t *testing.T) {
	sink := &durabilitySinkStub{}
	state := &SegmentState{DurabilitySync: sink}

	StopDurabilitySync(state)

	if sink.stopped != 1 {
		t.Fatalf("stopped = %d, want 1", sink.stopped)
	}
	if state.DurabilitySync != nil {
		t.Fatal("DurabilitySync must be cleared after stop")
	}
}
