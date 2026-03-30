package packet

import (
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func TestVideoConfigReadyForStartWithFallback_TranscodeBypassAfterTimeout(t *testing.T) {
	segState := &hlswriter.SegmentState{
		VideoConfigWaitSince: time.Now().Add(-15 * time.Second),
	}
	s := &StreamState{
		UseTranscode:     true,
		TranscodeCodecID: astiav.CodecIDH264,
		CachedMediaType:  astiav.MediaTypeVideo,
		CachedCodecID:    astiav.CodecIDH264,
	}
	sc := &config.StreamConfig{
		StreamUID:       "uid_video_cfg_bypass",
		SegmentDuration: 6,
	}

	got := videoConfigReadyForStartWithFallback(segState, s, sc, nil)
	if !got {
		t.Fatalf("expected fallback readiness to be true after timeout")
	}
	if !segState.VideoConfigWaitSince.IsZero() {
		t.Fatalf("expected wait marker reset after fallback")
	}
}

func TestVideoConfigReadyForStartWithFallback_TranscodeStillWaiting(t *testing.T) {
	segState := &hlswriter.SegmentState{
		VideoConfigWaitSince: time.Now().Add(-2 * time.Second),
	}
	s := &StreamState{
		UseTranscode:     true,
		TranscodeCodecID: astiav.CodecIDH264,
		CachedMediaType:  astiav.MediaTypeVideo,
		CachedCodecID:    astiav.CodecIDH264,
	}
	sc := &config.StreamConfig{
		StreamUID:       "uid_video_cfg_wait",
		SegmentDuration: 10,
	}

	got := videoConfigReadyForStartWithFallback(segState, s, sc, nil)
	if got {
		t.Fatalf("expected fallback readiness to stay false before timeout")
	}
}
