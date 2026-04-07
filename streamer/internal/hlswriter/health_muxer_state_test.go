package hlswriter

import (
	"strings"
	"testing"
	"time"
	"videostream/internal/config"

	"github.com/asticode/go-astiav"
)

func TestCheckSegmentHealthNilOrInactiveIsHealthy(t *testing.T) {
	if healthy, reason := CheckSegmentHealth(nil, &config.StreamConfig{}); !healthy || reason != "" {
		t.Fatalf("nil state must be healthy, got healthy=%v reason=%q", healthy, reason)
	}

	state := &SegmentState{}
	if healthy, reason := CheckSegmentHealth(state, &config.StreamConfig{}); !healthy || reason != "" {
		t.Fatalf("state without ctx must be healthy, got healthy=%v reason=%q", healthy, reason)
	}
}

func TestCheckSegmentHealthDetectsStalledAndWriteTimeout(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	stalled := &SegmentState{
		Ctx:              ctx,
		BytesWritten:     0,
		SegmentStartTime: time.Now().Add(-65 * time.Second),
	}
	healthy, reason := CheckSegmentHealth(stalled, &config.StreamConfig{})
	if healthy {
		t.Fatalf("expected stalled segment to be unhealthy")
	}
	if !strings.Contains(reason, "segment stalled") {
		t.Fatalf("unexpected stalled reason: %q", reason)
	}

	writeTimeout := &SegmentState{
		Ctx:           ctx,
		BytesWritten:  1024,
		LastWriteTime: time.Now().Add(-15 * time.Second),
	}
	healthy, reason = CheckSegmentHealth(writeTimeout, &config.StreamConfig{})
	if healthy {
		t.Fatalf("expected write-timeout segment to be unhealthy")
	}
	if !strings.Contains(reason, "write timeout") {
		t.Fatalf("unexpected write-timeout reason: %q", reason)
	}
}

func TestCheckSegmentHealthHealthyWithRecentWrites(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	state := &SegmentState{
		Ctx:           ctx,
		BytesWritten:  2048,
		LastWriteTime: time.Now().Add(-2 * time.Second),
	}
	healthy, reason := CheckSegmentHealth(state, &config.StreamConfig{})
	if !healthy || reason != "" {
		t.Fatalf("expected healthy segment, got healthy=%v reason=%q", healthy, reason)
	}
}

func TestMarkInvalidAVSegmentTriggersReconnect(t *testing.T) {
	state := &SegmentState{}

	markInvalidAVSegment(state, "invalid av segment (video_pkts=1 audio_pkts=0)")
	if state.InvalidAVDropStreak != 1 {
		t.Fatalf("drop streak = %d, want 1", state.InvalidAVDropStreak)
	}
	if !state.NeedInputReconnect {
		t.Fatalf("expected NeedInputReconnect to be set")
	}
	if !strings.Contains(state.NeedInputReconnectInfo, "invalid av segment") {
		t.Fatalf("unexpected reconnect reason: %q", state.NeedInputReconnectInfo)
	}
}

func TestMarkInvalidAVSegmentResetsWindow(t *testing.T) {
	state := &SegmentState{
		SegmentHealthState: SegmentHealthState{
			InvalidAVDropStreak: 5,
			LastInvalidAVDrop:   time.Now().Add(-(invalidAVDropWindow + 5*time.Second)),
		},
	}

	markInvalidAVSegment(state, "new invalid segment")
	if state.InvalidAVDropStreak != 1 {
		t.Fatalf("drop streak after window reset = %d, want 1", state.InvalidAVDropStreak)
	}
}

func TestClearInvalidAVSegmentStateResetsFlags(t *testing.T) {
	state := &SegmentState{
		SegmentHealthState: SegmentHealthState{
			InvalidAVDropStreak:    2,
			LastInvalidAVDrop:      time.Now(),
			NeedInputReconnect:     true,
			NeedInputReconnectInfo: "some reason",
		},
	}

	clearInvalidAVSegmentState(state)
	if state.InvalidAVDropStreak != 0 {
		t.Fatalf("drop streak = %d, want 0", state.InvalidAVDropStreak)
	}
	if !state.LastInvalidAVDrop.IsZero() {
		t.Fatalf("LastInvalidAVDrop must be reset")
	}
	if state.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect must be reset")
	}
	if state.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo must be reset")
	}
}

func TestMarkCorruptInputPacketTriggersReconnect(t *testing.T) {
	state := &SegmentState{}
	sc := &config.StreamConfig{StreamUID: "uid_corrupt_input"}

	for i := 0; i < corruptInputReconnectAfter; i++ {
		MarkCorruptInputPacket(state, sc, astiav.MediaTypeVideo, 0)
	}
	if state.CorruptInputStreak != corruptInputReconnectAfter {
		t.Fatalf("corrupt streak = %d, want %d", state.CorruptInputStreak, corruptInputReconnectAfter)
	}
	if !state.NeedInputReconnect {
		t.Fatalf("expected NeedInputReconnect to be set")
	}
	if !strings.Contains(state.NeedInputReconnectInfo, "repeated corrupt input packets") {
		t.Fatalf("unexpected reconnect reason: %q", state.NeedInputReconnectInfo)
	}
}

func TestMarkCorruptInputPacketResetsWindow(t *testing.T) {
	state := &SegmentState{
		SegmentHealthState: SegmentHealthState{
			CorruptInputStreak:  5,
			LastCorruptInputAt:  time.Now().Add(-(corruptInputWindow + time.Second)),
			LastCorruptInputLog: time.Now(),
		},
	}

	MarkCorruptInputPacket(state, &config.StreamConfig{}, astiav.MediaTypeAudio, 1)
	if state.CorruptInputStreak != 1 {
		t.Fatalf("corrupt streak after window reset = %d, want 1", state.CorruptInputStreak)
	}
	if state.LastCorruptInputMedia != astiav.MediaTypeAudio {
		t.Fatalf("LastCorruptInputMedia = %v, want audio", state.LastCorruptInputMedia)
	}
	if state.LastCorruptInputStream != 1 {
		t.Fatalf("LastCorruptInputStream = %d, want 1", state.LastCorruptInputStream)
	}
}

func TestClearCorruptInputPacketStateResetsCounters(t *testing.T) {
	state := &SegmentState{
		SegmentHealthState: SegmentHealthState{
			CorruptInputStreak:     3,
			LastCorruptInputAt:     time.Now(),
			LastCorruptInputLog:    time.Now(),
			LastCorruptInputMedia:  astiav.MediaTypeVideo,
			LastCorruptInputStream: 7,
		},
	}

	clearCorruptInputPacketState(state)
	if state.CorruptInputStreak != 0 {
		t.Fatalf("CorruptInputStreak = %d, want 0", state.CorruptInputStreak)
	}
	if !state.LastCorruptInputAt.IsZero() {
		t.Fatalf("LastCorruptInputAt must be reset")
	}
	if !state.LastCorruptInputLog.IsZero() {
		t.Fatalf("LastCorruptInputLog must be reset")
	}
	if state.LastCorruptInputMedia != 0 {
		t.Fatalf("LastCorruptInputMedia = %v, want 0", state.LastCorruptInputMedia)
	}
	if state.LastCorruptInputStream != 0 {
		t.Fatalf("LastCorruptInputStream = %d, want 0", state.LastCorruptInputStream)
	}
}

func TestMarkTimelineDiscontinuitySetsDiscActive(t *testing.T) {
	state := &SegmentState{
		Timeline: map[int]*TimelineState{
			0: {
				Init:         true,
				LastOutDelta: 0,
				DiscActive:   false,
			},
			1: {
				Init:         false,
				LastOutDelta: 0,
				DiscActive:   false,
			},
		},
	}

	MarkTimelineDiscontinuity(state)

	if !state.Timeline[0].DiscActive {
		t.Fatalf("expected initialized timeline to become discontinuous")
	}
	if state.Timeline[0].LastOutDelta != 1 {
		t.Fatalf("expected LastOutDelta to be normalized to 1, got %d", state.Timeline[0].LastOutDelta)
	}
	if state.Timeline[1].DiscActive {
		t.Fatalf("non-initialized timeline must stay unchanged")
	}
}

func TestAudioSyncSuppressionDurationBounds(t *testing.T) {
	if got := audioSyncSuppressionDuration(nil); got != 30*time.Second {
		t.Fatalf("nil config suppression = %s, want 30s", got)
	}
	if got := audioSyncSuppressionDuration(&config.StreamConfig{SegmentDuration: 5}); got != 30*time.Second {
		t.Fatalf("short segment suppression = %s, want 30s", got)
	}
	if got := audioSyncSuppressionDuration(&config.StreamConfig{SegmentDuration: 60}); got != 2*time.Minute {
		t.Fatalf("long segment suppression = %s, want 2m", got)
	}
}

func TestIsSupportedHLSTSAudioCodec(t *testing.T) {
	if !isSupportedHLSTSAudioCodec(astiav.CodecIDAac) {
		t.Fatalf("aac must be supported for hls-ts")
	}
	if !isSupportedHLSTSAudioCodec(astiav.CodecIDMp2) {
		t.Fatalf("mp2 must be supported for hls-ts")
	}
	if !isSupportedHLSTSAudioCodec(astiav.CodecIDMp3) {
		t.Fatalf("mp3 must be supported for hls-ts")
	}
	if !isSupportedHLSTSAudioCodec(astiav.CodecIDAc3) {
		t.Fatalf("ac3 must be supported for hls-ts")
	}
	if !isSupportedHLSTSAudioCodec(astiav.CodecIDEac3) {
		t.Fatalf("eac3 must be supported for hls-ts")
	}
	if isSupportedHLSTSAudioCodec(astiav.CodecIDPcmAlaw) {
		t.Fatalf("pcm_alaw must not be supported for hls-ts")
	}
}
