package hlswriter

import (
	"os"
	"path/filepath"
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

func TestMarkInvalidAVSegmentTracksDropWithoutReconnect(t *testing.T) {
	state := &SegmentState{}

	markInvalidAVSegment(state, "invalid av segment (video_pkts=1 audio_pkts=0)")
	if state.InvalidAVDropStreak != 1 {
		t.Fatalf("drop streak = %d, want 1", state.InvalidAVDropStreak)
	}
	if state.NeedInputReconnect {
		t.Fatalf("invalid A/V segment drop must stay soft, reconnect info=%q", state.NeedInputReconnectInfo)
	}
	if state.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo = %q, want empty", state.NeedInputReconnectInfo)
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
			LastInvalidAVDropLog:   time.Now(),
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
	if !state.LastInvalidAVDropLog.IsZero() {
		t.Fatalf("LastInvalidAVDropLog must be reset")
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
	if !strings.Contains(state.NeedInputReconnectInfo, "severity=low") {
		t.Fatalf("reconnect reason must include low severity, got: %q", state.NeedInputReconnectInfo)
	}
	if !strings.Contains(state.NeedInputReconnectInfo, "8/15s") {
		t.Fatalf("reconnect reason must include low threshold 8/15s, got: %q", state.NeedInputReconnectInfo)
	}
}

func TestForceCloseSegmentResetsRuntimeAndRemovesTmp(t *testing.T) {
	tmpDir := t.TempDir()
	tmpPath := filepath.Join(tmpDir, "segment.ts.tmp")
	if err := os.WriteFile(tmpPath, []byte("payload"), 0o644); err != nil {
		t.Fatalf("WriteFile(tmp) failed: %v", err)
	}
	f, err := os.OpenFile(tmpPath, os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("OpenFile(tmp) failed: %v", err)
	}

	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		f.Close()
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer func() {
		if ctx != nil {
			ctx.Free()
		}
	}()

	state := &SegmentState{
		Ctx:                             ctx,
		File:                            f,
		TmpPath:                         tmpPath,
		BytesWritten:                    128,
		SegmentStartTime:                time.Now().Add(-time.Second),
		LastWriteTime:                   time.Now().Add(-500 * time.Millisecond),
		StreamMap:                       map[int]*astiav.Stream{0: nil},
		OutStreamMedia:                  map[int]astiav.MediaType{0: astiav.MediaTypeVideo},
		LastPtsUnits:                    map[int]int64{0: 42},
		LastMuxerDts:                    map[int]int64{0: 40},
		LastMuxerPts:                    map[int]int64{0: 41},
		LastGlobalMuxerDts:              map[int]int64{0: 140},
		LastGlobalMuxerPts:              map[int]int64{0: 141},
		LastParamHash:                   map[int]uint64{0: 123},
		SegmentVideoPkts:                3,
		SegmentAudioPkts:                2,
		TransitionDropStreak:            2,
		TransitionDropSince:             time.Now().Add(-4 * time.Second),
		LastTransitionDropAt:            time.Now().Add(-time.Second),
		LastTSCorrectionDiscontinuityAt: time.Now(),
	}

	ForceCloseSegment(state, &config.StreamConfig{StreamUID: "uid_force_close"}, "watchdog-test")
	ctx = nil

	if state.Ctx != nil {
		t.Fatalf("Ctx must be cleared after force-close")
	}
	if state.File != nil {
		t.Fatalf("File must be cleared after force-close")
	}
	if state.TmpPath != "" {
		t.Fatalf("TmpPath must be cleared after force-close")
	}
	if _, statErr := os.Stat(tmpPath); !os.IsNotExist(statErr) {
		t.Fatalf("tmp segment must be removed, stat err=%v", statErr)
	}
	if state.StreamMap != nil || state.OutStreamMedia != nil {
		t.Fatalf("stream maps must be cleared")
	}
	if state.LastPtsUnits != nil || state.LastMuxerDts != nil || state.LastMuxerPts != nil || state.LastParamHash != nil {
		t.Fatalf("muxer state maps must be cleared")
	}
	if state.LastGlobalMuxerDts == nil || state.LastGlobalMuxerDts[0] != 140 {
		t.Fatalf("global dts floor must be preserved after force-close recovery, got %#v", state.LastGlobalMuxerDts)
	}
	if state.LastGlobalMuxerPts == nil || state.LastGlobalMuxerPts[0] != 141 {
		t.Fatalf("global pts floor must be preserved after force-close recovery, got %#v", state.LastGlobalMuxerPts)
	}
	if state.BytesWritten != 0 {
		t.Fatalf("BytesWritten = %d, want 0", state.BytesWritten)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity must be true")
	}
	if !state.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect must be true")
	}
	if !strings.Contains(state.NeedInputReconnectInfo, "watchdog-test") {
		t.Fatalf("NeedInputReconnectInfo = %q, want watchdog reason", state.NeedInputReconnectInfo)
	}
	if state.TransitionDropStreak != 0 || !state.TransitionDropSince.IsZero() || !state.LastTransitionDropAt.IsZero() {
		t.Fatalf("transition-drop tracking must be reset")
	}
	if !state.LastTSCorrectionDiscontinuityAt.IsZero() {
		t.Fatalf("correction-burst tracking must be reset")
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

func TestResetTimelineStateClearsStaleCorrection(t *testing.T) {
	state := &SegmentState{
		Timeline: map[int]*TimelineState{
			0: {
				Init:         true,
				TimeBaseNum:  1,
				TimeBaseDen:  90000,
				LastInPts:    1000,
				LastOutPts:   15000,
				LastOutDelta: 3600,
				PtsOffset:    14000,
				DiscActive:   true,
			},
		},
	}

	ResetTimelineState(state)
	if len(state.Timeline) != 0 {
		t.Fatalf("timeline entries must be cleared, got %#v", state.Timeline)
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
