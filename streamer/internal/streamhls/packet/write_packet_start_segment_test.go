package packet

import (
	"errors"
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func TestReportStartSegmentFailureEscalatesToHardReconnect(t *testing.T) {
	rt := &testRuntime{
		running: true,
		sc:      &config.StreamConfig{StreamUID: "uid_start_segment_fail"},
	}
	segState := &hlswriter.SegmentState{}
	errBoom := errors.New("write header failed")

	reportStartSegmentFailure(rt, segState, rt.sc, 12.34, "initial", errBoom)
	reportStartSegmentFailure(rt, segState, rt.sc, 12.34, "initial", errBoom)
	reportStartSegmentFailure(rt, segState, rt.sc, 12.34, "initial", errBoom)

	if segState.StartSegmentFailStreak < 3 {
		t.Fatalf("expected fail streak >=3, got %d", segState.StartSegmentFailStreak)
	}

	if !rt.hardReconnectRequested {
		t.Fatalf("expected hard reconnect request")
	}
}

func TestClearStartSegmentFailure(t *testing.T) {
	segState := &hlswriter.SegmentState{
		SegmentHealthState: hlswriter.SegmentHealthState{
			StartSegmentFailStreak:  4,
			LastStartSegmentFailLog: mustNow(),
			LastStartSegmentFail:    mustNow(),
		},
	}

	clearStartSegmentFailure(segState)

	if segState.StartSegmentFailStreak != 0 {
		t.Fatalf("expected fail streak reset, got %d", segState.StartSegmentFailStreak)
	}
	if !segState.LastStartSegmentFail.IsZero() || !segState.LastStartSegmentFailLog.IsZero() {
		t.Fatalf("expected failure timestamps reset")
	}
}

func TestTryStartSegmentWithAudioSyncStartupGateRequiresBoundaryPendingVideo(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		if ss == nil {
			continue
		}
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}

	streams[videoIdx].AdvanceIngestReadinessOnVideoPacket(true)

	audioPkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	audioPkt.SetPts(0)
	audioPkt.SetDts(0)
	audioPkt.SetDuration(1920)

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       0, // valid start timestamp
		WaitingAudioSince:   time.Now().Add(-2 * time.Second),
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {audioPkt},
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
	}
	defer releasePendingPackets(segState)
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_zero_pending_key",
		OutputDir:       t.TempDir(),
		SegmentDuration: 12,
	}
	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	started := tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if started {
		t.Fatalf("expected startup gate to block segment open until boundary-safe pending video is prepared")
	}
	if segState.Ctx != nil {
		t.Fatalf("segment context must remain closed while boundary-safe pending video is missing")
	}

	cleanBoundary := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanBoundary.SetPts(90000)
	cleanBoundary.SetDts(90000)
	cleanBoundary.SetDuration(3600)
	segState.PendingVideo = map[int][]*astiav.Packet{
		videoIdx: {cleanBoundary},
	}
	segState.PendingVideoTB = map[int]astiav.Rational{
		videoIdx: streams[videoIdx].CachedTimeBase,
	}
	segState.PendingVideoAt = map[int][]time.Time{
		videoIdx: {time.Now()},
	}

	started = tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if !started {
		t.Fatalf("expected startup to succeed when boundary-safe pending video is prepared")
	}
	if segState.Ctx == nil {
		t.Fatalf("expected muxer context to be initialized")
	}
	if segState.WaitingForAudioSync {
		t.Fatalf("expected audio sync wait flag to be cleared")
	}
}

func TestTryStartSegmentWithAudioSyncStartupGateIngestReadiness(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		if ss == nil {
			continue
		}
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}

	audioPkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	audioPkt.SetPts(9000000)
	audioPkt.SetDts(9000000)
	audioPkt.SetDuration(1920)

	cleanBoundary := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanBoundary.SetPts(90000)
	cleanBoundary.SetDts(90000)
	cleanBoundary.SetDuration(3600)

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       1.0,
		WaitingAudioSince:   time.Now().Add(-2 * time.Second),
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {audioPkt},
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
		PendingVideo: map[int][]*astiav.Packet{
			videoIdx: {cleanBoundary},
		},
		PendingVideoTB: map[int]astiav.Rational{
			videoIdx: streams[videoIdx].CachedTimeBase,
		},
		PendingVideoAt: map[int][]time.Time{
			videoIdx: {time.Now()},
		},
	}
	defer releasePendingPackets(segState)
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_startup_ingest_gate",
		OutputDir:       t.TempDir(),
		SegmentDuration: 12,
	}
	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	started := tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if started {
		t.Fatalf("expected StartupGate to block open while video ingest readiness is false")
	}
	if segState.Ctx != nil {
		t.Fatalf("segment context must remain closed while ingest readiness is false")
	}

	streams[videoIdx].AdvanceIngestReadinessOnVideoPacket(true)
	started = tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if !started {
		t.Fatalf("expected segment start after ingest readiness and boundary-safe video become ready")
	}
	if segState.Ctx == nil {
		t.Fatalf("expected muxer context to be initialized after ingest readiness gate opens")
	}
}

func TestTryStartSegmentWithAudioSyncFallbackDropsPendingAudio(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		if ss == nil {
			continue
		}
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}
	streams[videoIdx].AdvanceIngestReadinessOnVideoPacket(true)

	staleAudio := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	staleAudio.SetPts(-1)
	staleAudio.SetDts(-1)
	staleAudio.SetDuration(1920)

	cleanBoundary := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanBoundary.SetPts(90000)
	cleanBoundary.SetDts(90000)
	cleanBoundary.SetDuration(3600)

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       1.0,
		WaitingAudioSince:   time.Now().Add(-30 * time.Second),
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {staleAudio},
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
		PendingVideo: map[int][]*astiav.Packet{
			videoIdx: {cleanBoundary},
		},
		PendingVideoTB: map[int]astiav.Rational{
			videoIdx: streams[videoIdx].CachedTimeBase,
		},
		PendingVideoAt: map[int][]time.Time{
			videoIdx: {time.Now()},
		},
	}
	defer releasePendingPackets(segState)
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_audio_sync_fallback_drop_pending_audio",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	started := tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if !started {
		t.Fatalf("expected startup fallback to open segment")
	}
	if segState.Ctx == nil {
		t.Fatalf("expected muxer context to be initialized")
	}
	if segState.WaitingForAudioSync {
		t.Fatalf("expected audio sync wait to be cleared")
	}
	if segState.PendingAudio != nil || segState.PendingAudioTB != nil {
		t.Fatalf("expected stale pending audio to be dropped on fallback start")
	}
	if segState.SegmentAudioPkts != 0 {
		t.Fatalf("expected no audio packets to be flushed during fallback start, got %d", segState.SegmentAudioPkts)
	}
	if segState.AudioSyncSuppressedUntil.IsZero() || !segState.AudioSyncSuppressedUntil.After(time.Now()) {
		t.Fatalf("expected audio sync suppression window to be armed after fallback start")
	}
}

func TestTryStartSegmentWithAudioSyncImplausibleLeadResetsAudioTimeline(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		if ss == nil {
			continue
		}
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}
	streams[videoIdx].AdvanceIngestReadinessOnVideoPacket(true)

	audioPkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	audioPkt.SetPts(90000)
	audioPkt.SetDts(90000)
	audioPkt.SetDuration(1920)

	cleanBoundary := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanBoundary.SetPts(90000)
	cleanBoundary.SetDts(90000)
	cleanBoundary.SetDuration(3600)

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       28.473,
		WaitingAudioSince:   time.Now().Add(-2 * time.Second),
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {audioPkt},
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
		PendingVideo: map[int][]*astiav.Packet{
			videoIdx: {cleanBoundary},
		},
		PendingVideoTB: map[int]astiav.Rational{
			videoIdx: streams[videoIdx].CachedTimeBase,
		},
		PendingVideoAt: map[int][]time.Time{
			videoIdx: {time.Now()},
		},
		Timeline: map[int]*hlswriter.TimelineState{
			audioIdx: {
				Init:         true,
				TimeBaseNum:  1,
				TimeBaseDen:  90000,
				LastInPts:    90000000,
				LastOutPts:   90000000,
				LastOutDelta: 1920,
				DiscActive:   true,
			},
		},
		LastPtsUnits: map[int]int64{
			audioIdx: 90000000,
		},
		LastGlobalMuxerDts: map[int]int64{
			audioIdx: 90000000,
		},
		LastGlobalMuxerPts: map[int]int64{
			audioIdx: 90000000,
		},
		AudioPacketSeenAt: map[int]time.Time{
			audioIdx: time.Now(),
		},
	}
	defer releasePendingPackets(segState)
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_implausible_audio_lead_reset",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	started := tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if !started {
		t.Fatalf("expected segment start with audio-sync fallback on implausible audio lead")
	}
	if _, ok := segState.StreamMap[audioIdx]; !ok {
		t.Fatalf("observed audio stream must stay in the muxer after implausible lead fallback")
	}
	if segState.PendingAudio != nil || segState.PendingAudioTB != nil {
		t.Fatalf("expected pending audio to be dropped after implausible lead fallback")
	}
	if segState.AudioSyncSuppressedUntil.IsZero() || !segState.AudioSyncSuppressedUntil.After(time.Now()) {
		t.Fatalf("expected audio sync suppression window to be armed, got=%s now=%s",
			segState.AudioSyncSuppressedUntil.Format(time.RFC3339Nano),
			time.Now().Format(time.RFC3339Nano))
	}

	tl := segState.Timeline[audioIdx]
	if tl == nil {
		t.Fatalf("expected audio timeline entry to exist")
	}
	if tl.Init || tl.DiscActive || tl.LastInPts != 0 || tl.LastOutPts != 0 || tl.PtsOffset != 0 {
		t.Fatalf("audio timeline state must be reset after implausible lead fallback, got %+v", *tl)
	}
	if _, ok := segState.LastPtsUnits[audioIdx]; ok {
		t.Fatalf("expected LastPtsUnits floor for audio stream to be cleared")
	}
	if _, ok := segState.LastGlobalMuxerDts[audioIdx]; ok {
		t.Fatalf("expected LastGlobalMuxerDts floor for audio stream to be cleared")
	}
	if _, ok := segState.LastGlobalMuxerPts[audioIdx]; ok {
		t.Fatalf("expected LastGlobalMuxerPts floor for audio stream to be cleared")
	}
	if _, ok := segState.AudioPacketSeenAt[audioIdx]; !ok {
		t.Fatalf("audio timeline reset must keep observed-audio presence")
	}
}

func TestTryStartSegmentWithAudioSyncDropsAudioPrerollBeforeVideoBoundary(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		if ss == nil {
			continue
		}
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}
	streams[videoIdx].AdvanceIngestReadinessOnVideoPacket(true)

	audioPreroll := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	audioPreroll.SetPts(0)
	audioPreroll.SetDts(0)
	audioPreroll.SetDuration(1920)

	cleanBoundary := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanBoundary.SetPts(90000)
	cleanBoundary.SetDts(90000)
	cleanBoundary.SetDuration(3600)

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       1.0,
		WaitingAudioSince:   time.Now().Add(-2 * time.Second),
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {audioPreroll},
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
		PendingVideo: map[int][]*astiav.Packet{
			videoIdx: {cleanBoundary},
		},
		PendingVideoTB: map[int]astiav.Rational{
			videoIdx: streams[videoIdx].CachedTimeBase,
		},
		PendingVideoAt: map[int][]time.Time{
			videoIdx: {time.Now()},
		},
	}
	defer releasePendingPackets(segState)
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_audio_preroll_video_boundary",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	started := tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if !started {
		t.Fatalf("expected segment start on video boundary with observed audio stream")
	}
	if segState.StartPTS != 1.0 {
		t.Fatalf("segment start PTS = %.3f, want video boundary 1.000", segState.StartPTS)
	}
	if _, ok := segState.StreamMap[audioIdx]; !ok {
		t.Fatalf("observed audio stream must stay declared in the muxer")
	}
	if segState.SegmentVideoPkts == 0 {
		t.Fatalf("expected pending boundary video to be written")
	}
	if segState.SegmentAudioPkts != 0 {
		t.Fatalf("audio pre-roll before video boundary must not be written, got %d packets", segState.SegmentAudioPkts)
	}
	if segState.PendingAudio != nil || segState.PendingAudioTB != nil {
		t.Fatalf("audio pre-roll must be consumed after startup")
	}
}

func TestTryStartSegmentWithAudioSyncDefersWhenAudioStartsTooFarAfterKeyframe(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		if ss == nil {
			continue
		}
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}
	streams[videoIdx].AdvanceIngestReadinessOnVideoPacket(true)

	audioPkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	audioPkt.SetPts(270000)
	audioPkt.SetDts(270000)
	audioPkt.SetDuration(1920)

	cleanBoundary := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanBoundary.SetPts(90000)
	cleanBoundary.SetDts(90000)
	cleanBoundary.SetDuration(3600)

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       1.0,
		WaitingAudioSince:   time.Now().Add(-2 * time.Second),
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {audioPkt},
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
		PendingVideo: map[int][]*astiav.Packet{
			videoIdx: {cleanBoundary},
		},
		PendingVideoTB: map[int]astiav.Rational{
			videoIdx: streams[videoIdx].CachedTimeBase,
		},
		PendingVideoAt: map[int][]time.Time{
			videoIdx: {time.Now()},
		},
	}
	defer releasePendingPackets(segState)
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_audio_late_wait_next_keyframe",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	started := tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if started {
		t.Fatalf("must not open a segment from stale video when audio starts too far after the pending keyframe")
	}
	if segState.Ctx != nil {
		t.Fatalf("segment context must stay closed")
	}
	if segState.PendingVideo != nil || segState.PendingVideoTB != nil || segState.PendingVideoAt != nil {
		t.Fatalf("stale pending video must be dropped while waiting for the next keyframe")
	}
	if segState.PendingAudio == nil || len(segState.PendingAudio[audioIdx]) != 1 {
		t.Fatalf("pending audio must be preserved for the next keyframe")
	}
	if segState.WaitingForAudioSync {
		t.Fatalf("audio sync wait must reset so the next keyframe can become the new start candidate")
	}
	if !segState.WaitingForKeyframe || segState.WaitingKeyframeSince.IsZero() {
		t.Fatalf("expected wait-for-keyframe state after stale video drop")
	}
	if segState.PendingKeyPTS != 0 {
		t.Fatalf("pending key PTS = %.3f, want reset to 0", segState.PendingKeyPTS)
	}
}

func mustNow() (tVal time.Time) {
	return time.Now()
}
