package streamrunner

import (
	"testing"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	streamhlsruntime "videostream/internal/streamhls/runtime"

	"github.com/asticode/go-astiav"
)

func TestDiscontinuitySchedulingKeepsWriterStateAndResetsCorrections(t *testing.T) {
	t.Helper()

	segState := &hlswriter.SegmentState{
		PendingDiscontinuity: false,
		SegmentHealthState: hlswriter.SegmentHealthState{
			NeedInputReconnect:     false,
			NeedInputReconnectInfo: "",
		},
		SegmentVideoTSCorrections: 7,
		SegmentAudioTSCorrections: 13,
	}

	streamhlsruntime.ApplyHLSDiscontinuityLocked(segState, nil, true, "timestamp correction burst")

	if !segState.PendingDiscontinuity {
		t.Fatalf("discontinuity must be scheduled")
	}
	if segState.NeedInputReconnect || segState.NeedInputReconnectInfo != "" {
		t.Fatalf("discontinuity must not force reconnect; NeedInputReconnect=%t NeedInputReconnectInfo=%q", segState.NeedInputReconnect, segState.NeedInputReconnectInfo)
	}
	if segState.SegmentVideoTSCorrections != 0 || segState.SegmentAudioTSCorrections != 0 {
		t.Fatalf("discontinuity must reset correction counters; video=%d audio=%d", segState.SegmentVideoTSCorrections, segState.SegmentAudioTSCorrections)
	}
	if !segState.WaitingForKeyframe || segState.WaitingKeyframeSince.IsZero() {
		t.Fatalf("discontinuity with waitForKeyframe=true must wait for a boundary keyframe")
	}
}

func TestSoftCodecSwitchDiscontinuityResetsCorruptInputEscalation(t *testing.T) {
	t.Helper()

	segState := &hlswriter.SegmentState{
		SegmentHealthState: hlswriter.SegmentHealthState{
			NeedInputReconnect:       false,
			NeedInputReconnectInfo:   "",
			CorruptInputStreak:       3,
			LastCorruptInputAt:       time.Now(),
			LastCorruptInputSeverity: hlswriter.CorruptInputSeverityMedium,
			LastCorruptInputMedia:    astiav.MediaTypeVideo,
			LastCorruptInputStream:   0,
		},
	}
	sc := &config.StreamConfig{StreamUID: "stream_test"}

	streamhlsruntime.ApplyHLSDiscontinuityLocked(segState, sc, true, "input stream changed idx:1 audio/aac -> audio/mp2")

	hlswriter.MarkCorruptInputPacketWithSeverity(
		segState,
		sc,
		astiav.MediaTypeVideo,
		0,
		hlswriter.CorruptInputSeverityMedium,
	)

	if segState.NeedInputReconnect {
		t.Fatalf("first medium corrupt packet after soft-switch discontinuity must not force reconnect; info=%q", segState.NeedInputReconnectInfo)
	}
	if segState.CorruptInputStreak != 1 {
		t.Fatalf("corrupt streak must be reset by discontinuity before next packet; got=%d want=1", segState.CorruptInputStreak)
	}
}
