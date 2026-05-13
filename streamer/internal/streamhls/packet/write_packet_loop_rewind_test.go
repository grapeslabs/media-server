package packet

import (
	"testing"

	"videostream/internal/hlswriter"
	streamhlsruntime "videostream/internal/streamhls/runtime"
)

func TestLoopRewindDiscontinuityClearsGlobalMuxerTimestampFloor(t *testing.T) {
	segState := &hlswriter.SegmentState{
		StartPTS:               123.456,
		PendingDiscontinuity:   false,
		DiscontinuityResetDone: true,
		LastPtsUnits:           map[int]int64{7: 440},
		LastMuxerDts:           map[int]int64{0: 445},
		LastMuxerPts:           map[int]int64{0: 450},
		LastGlobalMuxerDts:     map[int]int64{7: 9000},
		LastGlobalMuxerPts:     map[int]int64{7: 9005},
		Timeline: map[int]*hlswriter.TimelineState{
			7: {Init: true, LastOutDelta: 5},
		},
	}

	streamhlsruntime.ApplyHLSDiscontinuityLocked(segState, nil, true, "loop rewind")

	if segState.LastGlobalMuxerDts != nil || segState.LastGlobalMuxerPts != nil {
		t.Fatalf("global muxer floors must be cleared after rewind discontinuity")
	}
	if segState.LastMuxerDts != nil || segState.LastMuxerPts != nil || segState.LastPtsUnits != nil {
		t.Fatalf("local muxer floors must be cleared after rewind discontinuity")
	}
	if lastPts, lastDts, hadLast := resolveMuxerTimestampFloor(segState, 0, 7); hadLast || lastPts != 0 || lastDts != 0 {
		t.Fatalf("resolved floor after rewind = (%d,%d,%t), want zero/no-history", lastPts, lastDts, hadLast)
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("rewind discontinuity must remain armed for the next segment")
	}
	if len(segState.Timeline) != 0 {
		t.Fatalf("timeline state must clear stale correction after rewind, got %#v", segState.Timeline)
	}
}

func TestSoftDiscontinuityPreservesGlobalMuxerTimestampFloor(t *testing.T) {
	segState := &hlswriter.SegmentState{
		StartPTS:               123.456,
		PendingDiscontinuity:   false,
		DiscontinuityResetDone: true,
		LastPtsUnits:           map[int]int64{7: 440},
		LastMuxerDts:           map[int]int64{0: 445},
		LastMuxerPts:           map[int]int64{0: 450},
		LastGlobalMuxerDts:     map[int]int64{7: 9000},
		LastGlobalMuxerPts:     map[int]int64{7: 9005},
		Timeline: map[int]*hlswriter.TimelineState{
			7: {Init: true, LastInPts: 5000, LastOutPts: 9000, LastOutDelta: 40},
		},
	}

	streamhlsruntime.ApplyHLSDiscontinuityLocked(segState, nil, true, "audio codec changed idx:7")

	if segState.LastGlobalMuxerDts == nil || segState.LastGlobalMuxerDts[7] != 9000 {
		t.Fatalf("soft discontinuity must preserve global dts floor, got %#v", segState.LastGlobalMuxerDts)
	}
	if segState.LastGlobalMuxerPts == nil || segState.LastGlobalMuxerPts[7] != 9005 {
		t.Fatalf("soft discontinuity must preserve global pts floor, got %#v", segState.LastGlobalMuxerPts)
	}
	if segState.LastMuxerDts != nil || segState.LastMuxerPts != nil || segState.LastPtsUnits != nil {
		t.Fatalf("soft discontinuity must clear only local muxer floors")
	}
	if lastPts, lastDts, hadLast := resolveMuxerTimestampFloor(segState, 0, 7); !hadLast || lastPts != 9005 || lastDts != 9000 {
		t.Fatalf("resolved floor after soft discontinuity = (%d,%d,%t), want preserved global floor", lastPts, lastDts, hadLast)
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("soft discontinuity must remain armed for the next segment")
	}
	if segState.Timeline[7] == nil || !segState.Timeline[7].DiscActive {
		t.Fatalf("soft discontinuity must mark timeline discontinuous without clearing it, got %#v", segState.Timeline)
	}
}
