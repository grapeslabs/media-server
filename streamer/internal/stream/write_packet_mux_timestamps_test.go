package stream

import "testing"

func TestNormalizeMuxerTimestampsVideoKeepsPtsNotLessThanDts(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(0, 0, 0, 0, true)
	if dts != 1 {
		t.Fatalf("dts = %d, want 1", dts)
	}
	if pts != 1 {
		t.Fatalf("pts = %d, want 1", pts)
	}
}

func TestNormalizeMuxerTimestampsVideoFixesPtsLessThanDts(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(100, 120, 95, 119, true)
	if dts != 120 {
		t.Fatalf("dts = %d, want 120", dts)
	}
	if pts != 120 {
		t.Fatalf("pts = %d, want 120", pts)
	}
}

func TestNormalizeMuxerTimestampsAudioEnforcesMonotonicPts(t *testing.T) {
	pts, dts := normalizeMuxerTimestamps(100, 90, 100, 90, false)
	if dts != 91 {
		t.Fatalf("dts = %d, want 91", dts)
	}
	if pts != 101 {
		t.Fatalf("pts = %d, want 101", pts)
	}
}
