package apihelper

import (
	"sync/atomic"
	"testing"
	"videostream/internal/config"
)

func withTestStartStreamExecutor(t *testing.T, fn func(sc config.StreamConfig) error) func() {
	t.Helper()
	prev := startStreamExecutor
	startStreamExecutor = fn
	return func() { startStreamExecutor = prev }
}

func TestStartStreamSkipsWhenStreamRemovedBeforeAsyncStart(t *testing.T) {
	cm := newTestConfigManager(t)
	add := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/one",
		SegmentDuration: 10,
	}
	_, stored, err := cm.SaveStream(add, StreamSaveModeAdd)
	if err != nil {
		t.Fatalf("SaveStream(add) failed: %v", err)
	}
	revision := cm.CurrentStreamRevision(stored.StreamUID)
	if !cm.RemoveStream(stored.StreamUID) {
		t.Fatalf("expected stream %s to be removed", stored.StreamUID)
	}

	var calls int32
	restoreExec := withTestStartStreamExecutor(t, func(sc config.StreamConfig) error {
		atomic.AddInt32(&calls, 1)
		return nil
	})
	defer restoreExec()

	StartStreamWithSnapshot(cm, stored, revision)

	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("expected no start execution for removed stream, got %d calls", got)
	}
}

func TestStartStreamSkipsStaleSnapshotAfterUpdateAndRunsLatest(t *testing.T) {
	cm := newTestConfigManager(t)
	initial := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/one",
		SegmentDuration: 10,
	}
	_, stale, err := cm.SaveStream(initial, StreamSaveModeAdd)
	if err != nil {
		t.Fatalf("SaveStream(add) failed: %v", err)
	}
	staleRevision := cm.CurrentStreamRevision(stale.StreamUID)

	updated := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1-updated",
		EnableRTSP:      true,
		MountPath:       "/cam/one-updated",
		SegmentDuration: 12,
	}
	_, latest, err := cm.SaveStream(updated, StreamSaveModeUpdateReplace)
	if err != nil {
		t.Fatalf("SaveStream(update) failed: %v", err)
	}
	latestRevision := cm.CurrentStreamRevision(latest.StreamUID)

	var calls int32
	restoreExec := withTestStartStreamExecutor(t, func(sc config.StreamConfig) error {
		atomic.AddInt32(&calls, 1)
		return nil
	})
	defer restoreExec()

	StartStreamWithSnapshot(cm, stale, staleRevision)
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("expected stale snapshot to produce no start execution, got %d", got)
	}

	StartStreamWithSnapshot(cm, latest, latestRevision)

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("expected one start execution (latest snapshot only), got %d", got)
	}
}

func TestStartStreamSkipsStaleSnapshotAfterDeleteAndReAddSameConfig(t *testing.T) {
	cm := newTestConfigManager(t)
	initial := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/one",
		SegmentDuration: 10,
	}
	_, stale, err := cm.SaveStream(initial, StreamSaveModeAdd)
	if err != nil {
		t.Fatalf("SaveStream(add) failed: %v", err)
	}
	staleRevision := cm.CurrentStreamRevision(stale.StreamUID)
	if !cm.RemoveStream(stale.StreamUID) {
		t.Fatalf("expected stream %s to be removed", stale.StreamUID)
	}

	_, latest, err := cm.SaveStream(initial, StreamSaveModeAdd)
	if err != nil {
		t.Fatalf("SaveStream(re-add) failed: %v", err)
	}
	latestRevision := cm.CurrentStreamRevision(latest.StreamUID)

	var calls int32
	restoreExec := withTestStartStreamExecutor(t, func(sc config.StreamConfig) error {
		atomic.AddInt32(&calls, 1)
		return nil
	})
	defer restoreExec()

	StartStreamWithSnapshot(cm, stale, staleRevision)
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("expected stale snapshot to produce no start execution, got %d", got)
	}

	StartStreamWithSnapshot(cm, latest, latestRevision)

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("expected one start execution (latest snapshot only), got %d", got)
	}
}

func TestStartStreamSkipsStaleSnapshotWhenRevisionChangesButConfigMatches(t *testing.T) {
	cm := newTestConfigManager(t)
	initial := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/one",
		SegmentDuration: 10,
	}
	_, stale, err := cm.SaveStream(initial, StreamSaveModeAdd)
	if err != nil {
		t.Fatalf("SaveStream(add) failed: %v", err)
	}
	staleRevision := cm.CurrentStreamRevision(stale.StreamUID)

	replacement := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "cam/one",
		SegmentDuration: 10,
	}
	_, latest, err := cm.SaveStream(replacement, StreamSaveModeUpdateReplace)
	if err != nil {
		t.Fatalf("SaveStream(update same config) failed: %v", err)
	}
	latestRevision := cm.CurrentStreamRevision(latest.StreamUID)

	var calls int32
	restoreExec := withTestStartStreamExecutor(t, func(sc config.StreamConfig) error {
		atomic.AddInt32(&calls, 1)
		return nil
	})
	defer restoreExec()

	StartStreamWithSnapshot(cm, stale, staleRevision)
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("expected stale snapshot to produce no start execution, got %d", got)
	}

	StartStreamWithSnapshot(cm, latest, latestRevision)

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("expected one start execution (latest snapshot only), got %d", got)
	}
}

func TestStartStreamWithNilSnapshotSourceKeepsLegacyBehavior(t *testing.T) {
	sc := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/one",
		SegmentDuration: 10,
	}

	var calls int32
	restoreExec := withTestStartStreamExecutor(t, func(sc config.StreamConfig) error {
		atomic.AddInt32(&calls, 1)
		return nil
	})
	defer restoreExec()

	StartStreamWithSnapshot(nil, sc, 0)

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("expected start execution when snapshot source is nil, got %d", got)
	}
}
