package packet

import (
	"testing"

	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func assertPtsNotLessThanDts(t *testing.T, pts, dts int64) {
	t.Helper()
	if pts < dts {
		t.Fatalf("pts = %d, dts = %d; pts must be >= dts", pts, dts)
	}
}

func TestNormalizeMuxerTimestampsVideoKeepsPtsNotLessThanDts(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(0, 0, 0, 0, true, 0)
	if dts != 1 {
		t.Fatalf("dts = %d, want 1", dts)
	}
	if pts != 1 {
		t.Fatalf("pts = %d, want 1", pts)
	}
	assertPtsNotLessThanDts(t, pts, dts)
}

func TestNormalizeMuxerTimestampsVideoFixesPtsLessThanDts(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(100, 120, 95, 119, true, 0)
	if dts != 120 {
		t.Fatalf("dts = %d, want 120", dts)
	}
	if pts != 120 {
		t.Fatalf("pts = %d, want 120", pts)
	}
	assertPtsNotLessThanDts(t, pts, dts)
}

func TestNormalizeMuxerTimestampsVideoPreservesPresentationOrder(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(120, 120, 140, 119, true, 0)
	if dts != 120 {
		t.Fatalf("dts = %d, want 120", dts)
	}
	if pts != 120 {
		t.Fatalf("pts = %d, want 120", pts)
	}
	assertPtsNotLessThanDts(t, pts, dts)
}

func TestNormalizeMuxerTimestampsVideoDoesNotStretchPtsToFrameStep(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(1002, 1002, 1005, 1000, true, 40)
	if dts != 1002 {
		t.Fatalf("dts = %d, want 1002", dts)
	}
	if pts != 1002 {
		t.Fatalf("pts = %d, want 1002", pts)
	}
	assertPtsNotLessThanDts(t, pts, dts)
}

func TestNormalizeMuxerTimestampsVideoUsesFrameStepWhenRepairingFloor(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(1000, 1000, 2000, 2000, true, 3600)
	if dts != 5600 {
		t.Fatalf("dts = %d, want 5600", dts)
	}
	if pts != 5600 {
		t.Fatalf("pts = %d, want 5600", pts)
	}
	assertPtsNotLessThanDts(t, pts, dts)
}

func TestNormalizeMuxerTimestampsAudioEnforcesMonotonicPts(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(100, 90, 100, 90, false, 0)
	if dts != 91 {
		t.Fatalf("dts = %d, want 91", dts)
	}
	if pts != 101 {
		t.Fatalf("pts = %d, want 101", pts)
	}
	assertPtsNotLessThanDts(t, pts, dts)
}

func TestNormalizeMuxerTimestampsAudioUsesFrameStepWhenRepairingFloor(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(1000, 1000, 2000, 2000, false, 1920)
	if dts != 3920 {
		t.Fatalf("dts = %d, want 3920", dts)
	}
	if pts != 3920 {
		t.Fatalf("pts = %d, want 3920", pts)
	}
	assertPtsNotLessThanDts(t, pts, dts)
}

func TestNormalizeMuxerTimestampsAudioRepairsPtsBelowDts(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(90, 110, 100, 109, false, 0)
	if dts != 110 {
		t.Fatalf("dts = %d, want 110", dts)
	}
	if pts != 110 {
		t.Fatalf("pts = %d, want 110", pts)
	}
	assertPtsNotLessThanDts(t, pts, dts)
}

func TestResolveMuxerTimestampFloorPrefersGlobalAcrossSegmentBoundary(t *testing.T) {
	seg := &hlswriter.SegmentState{
		LastMuxerDts:       map[int]int64{0: 120},
		LastMuxerPts:       map[int]int64{0: 125},
		LastGlobalMuxerDts: map[int]int64{7: 450},
		LastGlobalMuxerPts: map[int]int64{7: 455},
	}

	lastPts, lastDts, hadLast := resolveMuxerTimestampFloor(seg, 0, 7)
	if !hadLast {
		t.Fatal("hadLast = false, want true")
	}
	if lastDts != 450 {
		t.Fatalf("lastDts = %d, want 450", lastDts)
	}
	if lastPts != 455 {
		t.Fatalf("lastPts = %d, want 455", lastPts)
	}
}

func TestResolveMuxerTimestampFloorWithoutHistory(t *testing.T) {
	seg := &hlswriter.SegmentState{
		LastMuxerDts:       map[int]int64{},
		LastMuxerPts:       map[int]int64{},
		LastGlobalMuxerDts: map[int]int64{},
		LastGlobalMuxerPts: map[int]int64{},
	}

	lastPts, lastDts, hadLast := resolveMuxerTimestampFloor(seg, 0, 7)
	if hadLast {
		t.Fatal("hadLast = true, want false")
	}
	if lastDts != 0 {
		t.Fatalf("lastDts = %d, want 0", lastDts)
	}
	if lastPts != 0 {
		t.Fatalf("lastPts = %d, want 0", lastPts)
	}
}

func TestConvertExpectedDeltaToTimeBase(t *testing.T) {
	t.Run("90000-to-25", func(t *testing.T) {
		got := convertExpectedDeltaToTimeBase(
			3600,
			astiav.NewRational(1, 90000),
			astiav.NewRational(1, 25),
		)
		if got != 1 {
			t.Fatalf("got = %d, want 1", got)
		}
	})

	t.Run("25-to-90000", func(t *testing.T) {
		got := convertExpectedDeltaToTimeBase(
			1,
			astiav.NewRational(1, 25),
			astiav.NewRational(1, 90000),
		)
		if got != 3600 {
			t.Fatalf("got = %d, want 3600", got)
		}
	})
}
