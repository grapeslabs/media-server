package packet

import (
	"testing"
	"time"

	"videostream/internal/hlswriter"
)

func TestCorrectionBurstBelowThresholdDoesNotEscalate(t *testing.T) {
	segState := &hlswriter.SegmentState{
		SegmentVideoTSCorrections: video_ts_correction_burst_limit - 1,
		SegmentAudioTSCorrections: audio_ts_correction_burst_limit - 1,
		Timeline: map[int]*hlswriter.TimelineState{
			0: &hlswriter.TimelineState{Init: true, LastOutDelta: 2},
		},
	}

	maybeEscalateTimestampCorrectionBurst(segState, nil)

	if segState.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = true, want false")
	}
	if segState.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect = true, want false")
	}
	if segState.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo = %q, want empty", segState.NeedInputReconnectInfo)
	}
	if segState.Timeline[0].DiscActive {
		t.Fatalf("timeline discontinuity must stay inactive below threshold")
	}
}

func TestCorrectionBurstEscalatesToReconnect(t *testing.T) {
	cases := []struct {
		name  string
		video int64
		audio int64
	}{
		{
			name:  "video-threshold",
			video: video_ts_correction_burst_limit,
			audio: 0,
		},
		{
			name:  "audio-threshold",
			video: 0,
			audio: audio_ts_correction_burst_limit,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			segState := &hlswriter.SegmentState{
				SegmentVideoTSCorrections: tc.video,
				SegmentAudioTSCorrections: tc.audio,
				Timeline: map[int]*hlswriter.TimelineState{
					0: &hlswriter.TimelineState{Init: true},
				},
			}

			maybeEscalateTimestampCorrectionBurst(segState, nil)

			if segState.PendingDiscontinuity {
				t.Fatalf("PendingDiscontinuity = true, want false")
			}
			if segState.NeedInputReconnect {
				t.Fatalf("NeedInputReconnect = true, want false")
			}
			if segState.NeedInputReconnectInfo != "" {
				t.Fatalf("NeedInputReconnectInfo = %q, want empty", segState.NeedInputReconnectInfo)
			}
			if segState.Timeline[0].DiscActive {
				t.Fatalf("timeline discontinuity must stay inactive")
			}
		})
	}
}

func TestCorrectionBurstKeepsExistingReconnectReason(t *testing.T) {
	segState := &hlswriter.SegmentState{
		SegmentVideoTSCorrections: video_ts_correction_burst_limit,
		SegmentAudioTSCorrections: 0,
		Timeline: map[int]*hlswriter.TimelineState{
			0: &hlswriter.TimelineState{Init: true, LastOutDelta: 4},
		},
		SegmentHealthState: hlswriter.SegmentHealthState{
			NeedInputReconnect:     true,
			NeedInputReconnectInfo: "existing reconnect reason",
		},
	}

	maybeEscalateTimestampCorrectionBurst(segState, nil)

	if segState.NeedInputReconnectInfo != "existing reconnect reason" {
		t.Fatalf("NeedInputReconnectInfo = %q, want original reason preserved", segState.NeedInputReconnectInfo)
	}
	if segState.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = true, want false")
	}
	if segState.Timeline[0].DiscActive {
		t.Fatalf("timeline discontinuity must stay inactive")
	}
	if segState.Timeline[0].LastOutDelta != 4 {
		t.Fatalf("LastOutDelta = %d, want preserved value 4", segState.Timeline[0].LastOutDelta)
	}
}

func TestCorrectionBurstDiscontinuityCooldownSuppressesRearm(t *testing.T) {
	segState := &hlswriter.SegmentState{
		SegmentVideoTSCorrections:       video_ts_correction_burst_limit,
		LastTSCorrectionDiscontinuityAt: time.Now(),
		Timeline: map[int]*hlswriter.TimelineState{
			0: &hlswriter.TimelineState{Init: true},
		},
	}

	maybeEscalateTimestampCorrectionBurst(segState, nil)

	if segState.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = true, want false")
	}
	if segState.Timeline[0].DiscActive {
		t.Fatalf("timeline discontinuity must stay inactive")
	}
}

func TestCorrectionBurstDiscontinuityCooldownAllowsRearmAfterWindow(t *testing.T) {
	previous := time.Now().Add(-ts_correction_discontinuity_cooldown - time.Second)
	segState := &hlswriter.SegmentState{
		SegmentVideoTSCorrections:       video_ts_correction_burst_limit,
		LastTSCorrectionDiscontinuityAt: previous,
		Timeline: map[int]*hlswriter.TimelineState{
			0: &hlswriter.TimelineState{Init: true},
		},
	}

	maybeEscalateTimestampCorrectionBurst(segState, nil)

	if segState.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = true, want false")
	}
	if !segState.LastTSCorrectionDiscontinuityAt.Equal(previous) {
		t.Fatalf("LastTSCorrectionDiscontinuityAt = %s, want unchanged %s",
			segState.LastTSCorrectionDiscontinuityAt.Format(time.RFC3339Nano),
			previous.Format(time.RFC3339Nano))
	}
	if segState.Timeline[0].DiscActive {
		t.Fatalf("timeline discontinuity must stay inactive")
	}
}
