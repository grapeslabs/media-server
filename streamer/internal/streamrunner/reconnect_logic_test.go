package streamrunner

import (
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/streamhls"

	"github.com/asticode/go-astiav"
)

func TestRequestInputReconnectSoftIsThrottled(t *testing.T) {
	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_soft_throttle"},
	}

	runner.RequestInputReconnect("first reason")
	runner.RequestInputReconnect("second reason ignored by throttle")

	reason, hard, ok := runner.popReconnectRequest()
	if !ok {
		t.Fatalf("expected reconnect request")
	}
	if hard {
		t.Fatalf("expected soft reconnect, got hard")
	}
	if reason != "first reason" {
		t.Fatalf("expected first reason to be kept, got %q", reason)
	}

	if _, _, ok := runner.popReconnectRequest(); ok {
		t.Fatalf("expected queue to be empty after pop")
	}
}

func TestRequestInputReconnectHardOverridesSoft(t *testing.T) {
	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_hard_override"},
	}

	runner.RequestInputReconnect("soft reason")
	runner.RequestInputReconnectHard("hard reason")

	reason, hard, ok := runner.popReconnectRequest()
	if !ok {
		t.Fatalf("expected reconnect request")
	}
	if !hard {
		t.Fatalf("expected hard reconnect flag")
	}
	if reason != "hard reason" {
		t.Fatalf("expected hard reason, got %q", reason)
	}
}

func TestRequestInputReconnectSoftAfterThrottleWindow(t *testing.T) {
	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_soft_after_window"},
	}

	runner.RequestInputReconnect("first reason")
	// Emulate time passing without sleeping.
	runner.LastReconnectReqNs.Store(time.Now().Add(-6 * time.Second).UnixNano())
	runner.RequestInputReconnect("second reason")

	reason, _, ok := runner.popReconnectRequest()
	if !ok {
		t.Fatalf("expected reconnect request")
	}
	if reason != "second reason" {
		t.Fatalf("expected latest reason after window, got %q", reason)
	}
}

func TestRequestInputReconnectEmptyReasonNormalized(t *testing.T) {
	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_reason_normalized"},
	}

	runner.RequestInputReconnect("   ")
	reason, hard, ok := runner.popReconnectRequest()
	if !ok {
		t.Fatalf("expected reconnect request")
	}
	if hard {
		t.Fatalf("expected soft reconnect")
	}
	if reason != "unspecified reason" {
		t.Fatalf("expected normalized reason, got %q", reason)
	}
}

func TestApplyHLSDiscontinuityLockedResetsCoreState(t *testing.T) {
	segState := &hlswriter.SegmentState{
		StartPTS:               123.456,
		PendingDiscontinuity:   false,
		DiscontinuityResetDone: true,
		WaitingForAudioSync:    true,
		WaitingAudioSince:      time.Now().Add(-3 * time.Second),
		WaitingForKeyframe:     false,
		WaitingKeyframeSince:   time.Now().Add(-1 * time.Second),
		PendingKeyPTS:          55.0,
		VideoTimeShiftSec:      2.5,
		LastVideoSec:           100.0,
		LastAudioSec:           99.4,
		AVSyncOffsetSec:        0.6,
		AVSyncReady:            true,
		SegmentVideoPkts:       200,
		SegmentAudioPkts:       180,
		SegmentFirstVideo:      100.0,
		SegmentLastVideo:       110.0,
		SegmentFirstAudio:      99.8,
		SegmentLastAudio:       109.8,
		Timeline: map[int]*hlswriter.TimelineState{
			0: {Init: true, LastInPts: 1000, LastOutPts: 900, DiscActive: false},
			1: {Init: true, LastInPts: 1200, LastOutPts: 1100, DiscActive: false},
		},
		LastPtsUnits:       map[int]int64{0: 100, 1: 200},
		LastMuxerDts:       map[int]int64{0: 90, 1: 190},
		LastMuxerPts:       map[int]int64{0: 95, 1: 195},
		LastGlobalMuxerDts: map[int]int64{0: 290, 1: 390},
		LastGlobalMuxerPts: map[int]int64{0: 295, 1: 395},
		LastParamHash: map[int]uint64{
			0: 11,
			1: 22,
		},
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
	}

	sc := &config.StreamConfig{StreamUID: "uid_disc_reset"}
	streamhls.ApplyHLSDiscontinuityLocked(segState, sc, true, "unit test")

	if !segState.PendingDiscontinuity {
		t.Fatalf("expected pending discontinuity")
	}
	if segState.DiscontinuityResetDone {
		t.Fatalf("expected discontinuity reset flag cleared")
	}
	if segState.StartPTS != 0 {
		t.Fatalf("expected start pts reset, got %.3f", segState.StartPTS)
	}
	if !segState.WaitingForKeyframe {
		t.Fatalf("expected waiting for keyframe")
	}
	if segState.WaitingKeyframeSince.IsZero() {
		t.Fatalf("expected waiting keyframe timestamp to be set")
	}
	if segState.WaitingForAudioSync {
		t.Fatalf("expected waiting for audio sync reset")
	}
	if segState.PendingKeyPTS != 0 {
		t.Fatalf("expected pending key pts reset, got %.3f", segState.PendingKeyPTS)
	}
	if segState.VideoTimeShiftSec != 0 {
		t.Fatalf("expected video shift reset, got %.3f", segState.VideoTimeShiftSec)
	}
	if segState.AVSyncReady {
		t.Fatalf("expected AV sync readiness reset")
	}
	if segState.SegmentVideoPkts != 0 || segState.SegmentAudioPkts != 0 {
		t.Fatalf("expected segment packet counters reset, got v=%d a=%d", segState.SegmentVideoPkts, segState.SegmentAudioPkts)
	}
	if segState.OutStreamMedia != nil {
		t.Fatalf("expected output stream media map reset")
	}
	if segState.LastPtsUnits != nil || segState.LastMuxerDts != nil || segState.LastMuxerPts != nil || segState.LastParamHash != nil {
		t.Fatalf("expected muxer/timeline caches to be reset")
	}
	if segState.LastGlobalMuxerDts == nil || segState.LastGlobalMuxerDts[0] != 290 || segState.LastGlobalMuxerDts[1] != 390 {
		t.Fatalf("expected soft discontinuity to preserve global muxer dts floors, got %#v", segState.LastGlobalMuxerDts)
	}
	if segState.LastGlobalMuxerPts == nil || segState.LastGlobalMuxerPts[0] != 295 || segState.LastGlobalMuxerPts[1] != 395 {
		t.Fatalf("expected soft discontinuity to preserve global muxer pts floors, got %#v", segState.LastGlobalMuxerPts)
	}
	for idx, timeline := range segState.Timeline {
		if timeline == nil {
			continue
		}
		if !timeline.DiscActive {
			t.Fatalf("expected timeline discontinuity to be active for stream idx=%d", idx)
		}
	}
}
