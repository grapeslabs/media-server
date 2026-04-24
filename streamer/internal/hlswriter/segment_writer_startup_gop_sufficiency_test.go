package hlswriter

import (
	"os"
	"strings"
	"testing"
)

func TestStartupGOPSufficiencyDropsSegmentWithoutParamSets(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 120.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentFirstVideoHasParamSets = false

	CloseCurrentSegment(state, sc, 124.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("startup GOP without param sets must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("startup GOP without param sets must not publish final file, err=%v", err)
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 for startup GOP without param sets", state.CompletedSegments)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("dropped startup GOP segment must arm discontinuity")
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 for dropped startup GOP segment", len(entries))
	}

	if playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID); ok && strings.Contains(playlist, "#EXTINF:") {
		t.Fatalf("dropped startup GOP segment must not publish playlist entries, got:\n%s", playlist)
	}
}

func TestStartupGOPSufficiencyDropsSegmentWithoutBoundaryMetadata(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 130.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentFirstVideoWritten = false
	state.SegmentFirstVideoIsKey = true
	state.SegmentFirstVideoHasParamSets = true

	CloseCurrentSegment(state, sc, 134.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("startup GOP without first-video boundary metadata must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("startup GOP without first-video boundary metadata must not publish final file, err=%v", err)
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 for startup GOP without boundary metadata", state.CompletedSegments)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("dropped startup GOP segment must arm discontinuity")
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 for dropped startup GOP segment", len(entries))
	}

	if playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID); ok && strings.Contains(playlist, "#EXTINF:") {
		t.Fatalf("dropped startup GOP segment must not publish playlist entries, got:\n%s", playlist)
	}
}

func TestStartupGOPSufficiencyKeepsBoundaryCompleteSegment(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 140.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)

	CloseCurrentSegment(state, sc, 144.0)

	finalPath := strings.TrimSuffix(tmpPath, tmpSuffix)
	if _, err := os.Stat(finalPath); err != nil {
		t.Fatalf("boundary-complete startup GOP segment must publish, err=%v", err)
	}
	if state.CompletedSegments != 1 {
		t.Fatalf("CompletedSegments = %d, want 1", state.CompletedSegments)
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 1 {
		t.Fatalf("archive entries = %d, want 1 for boundary-complete startup GOP segment", len(entries))
	}

	playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID)
	if !ok {
		t.Fatalf("live playlist snapshot missing for stream %q", sc.StreamUID)
	}
	if !strings.Contains(playlist, "#EXTINF:4.000,") {
		t.Fatalf("expected published startup GOP segment in playlist, got:\n%s", playlist)
	}
}
