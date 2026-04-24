package packet

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func TestTryStartSegmentWithAudioSyncTransitionWaitsForCleanPendingVideoStart(t *testing.T) {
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

	nonKey := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x22,
	})
	nonKey.SetPts(909000)
	nonKey.SetDts(909000)
	nonKey.SetDuration(3600)

	audioPkts := make([]*astiav.Packet, 0, 24)
	for i := 0; i < 24; i++ {
		pkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
		pts := int64(900000 + i*1920)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(1920)
		audioPkts = append(audioPkts, pkt)
	}

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync:          true,
		PendingKeyPTS:                10.0,
		WaitingAudioSince:            time.Now().Add(-2 * time.Second),
		PendingAudioSwitchTransition: true,
		PendingVideo: map[int][]*astiav.Packet{
			videoIdx: {nonKey},
		},
		PendingVideoTB: map[int]astiav.Rational{
			videoIdx: streams[videoIdx].CachedTimeBase,
		},
		PendingVideoAt: map[int][]time.Time{
			videoIdx: []time.Time{time.Now()},
		},
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: audioPkts,
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
	}
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_transition_key_gate_runtime",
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
		t.Fatalf("transition segment must not start before clean pending video boundary is available")
	}
	if segState.Ctx != nil {
		t.Fatalf("segment context must remain closed while transition video start is not ready")
	}
	if !segState.WaitingForKeyframe {
		t.Fatalf("expected transition start to keep waiting for keyframe")
	}

	cleanKey := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanKey.SetPts(927000)
	cleanKey.SetDts(927000)
	cleanKey.SetDuration(3600)
	segState.PendingVideo[videoIdx] = append(segState.PendingVideo[videoIdx], cleanKey)
	segState.PendingVideoAt[videoIdx] = append(segState.PendingVideoAt[videoIdx], time.Now())

	started = tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if !started {
		t.Fatalf("expected transition segment start after clean pending video boundary becomes available")
	}
	if segState.Ctx == nil {
		t.Fatalf("expected opened muxer context")
	}
	if !segState.SegmentFirstVideoIsKey || !segState.SegmentFirstVideoHasParamSets {
		t.Fatalf("first transition video packet must be key+param_sets (key=%t param_sets=%t)",
			segState.SegmentFirstVideoIsKey, segState.SegmentFirstVideoHasParamSets)
	}
	if segState.SegmentVideoPkts == 0 {
		t.Fatalf("clean pending boundary video packet must be written on segment start")
	}
	if segState.WaitingForKeyframe {
		t.Fatalf("expected keyframe gate to clear after segment starts on clean boundary")
	}
}

func TestTryStartSegmentWithAudioSyncTransitionWaitsForStablePendingAudio(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp2, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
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

	invalidPkt := newPacketWithPayload(t, []byte{0x00, 0x00, 0x00, 0x00})
	invalidPkt.SetPts(900000)
	invalidPkt.SetDts(900000)
	invalidPkt.SetDuration(2160)
	cleanKey := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanKey.SetPts(900000)
	cleanKey.SetDts(900000)
	cleanKey.SetDuration(3600)
	validPkt1 := newPacketWithPayload(t, newValidMP2FramePayload())
	validPkt1.SetPts(902160)
	validPkt1.SetDts(902160)
	validPkt1.SetDuration(2160)
	validPkt2 := newPacketWithPayload(t, newValidMP2FramePayload())
	validPkt2.SetPts(904320)
	validPkt2.SetDts(904320)
	validPkt2.SetDuration(2160)

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync:          true,
		PendingKeyPTS:                10.0,
		WaitingAudioSince:            time.Now().Add(-2 * time.Second),
		PendingAudioSwitchTransition: true,
		PendingVideo: map[int][]*astiav.Packet{
			videoIdx: {cleanKey},
		},
		PendingVideoTB: map[int]astiav.Rational{
			videoIdx: streams[videoIdx].CachedTimeBase,
		},
		PendingVideoAt: map[int][]time.Time{
			videoIdx: {time.Now()},
		},
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {invalidPkt, validPkt1, validPkt2},
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
	}
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_transition_wait_stable_audio",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	if tryStartSegmentWithAudioSync(runner, segState, streams, sc) {
		t.Fatalf("transition segment must not start before stable pending audio run is available")
	}
	if segState.Ctx != nil {
		t.Fatalf("segment context must remain closed while transition audio is unstable")
	}

	validPkts := make([]*astiav.Packet, 0, 24)
	for i := 0; i < 24; i++ {
		pkt := newPacketWithPayload(t, newValidMP2FramePayload())
		pts := int64(906480 + i*2160)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(2160)
		validPkts = append(validPkts, pkt)
	}
	segState.PendingAudio[audioIdx] = append(segState.PendingAudio[audioIdx], validPkts...)

	if !tryStartSegmentWithAudioSync(runner, segState, streams, sc) {
		t.Fatalf("transition segment must start after stable pending audio run becomes available")
	}
	if segState.Ctx == nil {
		t.Fatalf("expected opened muxer context after stable transition audio")
	}
	if segState.StartPTS <= 10.0 {
		t.Fatalf("transition start pts = %.3f, want trimmed stable audio start > 10.0", segState.StartPTS)
	}
}

func TestWritePacketRotationDoesNotRestartDroppedTransitionSegment(t *testing.T) {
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

	segState := &hlswriter.SegmentState{
		PendingAudioSwitchTransition: true,
		AudioPacketSeenAt: map[int]time.Time{
			audioIdx: time.Now(),
		},
	}
	sc := &config.StreamConfig{
		StreamUID:       "uid_transition_rotation_drop",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	inStreams := buildSegmentInputStreams(segState, streams, sc)
	if err := hlswriter.StartNewSegment(135.233, inStreams, sc, segState); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	defer hlswriter.AbortCurrentSegment(segState)

	if !segState.SegmentTransitionAudioSwitch {
		t.Fatalf("expected started segment to be marked as transition")
	}

	segState.SegmentFirstVideoWritten = true
	segState.SegmentFirstVideoIsKey = true
	segState.SegmentFirstVideoHasParamSets = false
	segState.SegmentVideoPkts = 1
	segState.LastPTS = segState.StartPTS + 9.5

	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	keyNoParam := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	keyNoParam.SetPts(int64(146 * 90000))
	keyNoParam.SetDts(int64(146 * 90000))
	keyNoParam.SetDuration(3600)
	_ = WritePacket(keyNoParam, streams[videoIdx], runner)
	keyNoParam.Unref()
	keyNoParam.Free()

	if segState.Ctx != nil {
		t.Fatalf("rotation must not reopen a dropped transition segment immediately")
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("expected dropped transition segment to keep pending discontinuity")
	}
	if !segState.PendingAudioSwitchTransition {
		t.Fatalf("expected dropped transition segment to arm a new transition start")
	}
	if !segState.WaitingForKeyframe {
		t.Fatalf("expected dropped transition segment to keep keyframe gate")
	}
	if segState.StartPTS != 0 {
		t.Fatalf("expected dropped transition segment to clear stale start pts, got %.3f", segState.StartPTS)
	}
	if segState.RotationReq {
		t.Fatalf("rotation request must be cleared when restart is deferred")
	}
}

func TestWritePacketRearmsTransitionOnVideoFormatChangeDuringAudioTransition(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp2, sampleRate: 44100, channels: 2, timeBase: astiav.NewRational(1, 90000)},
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

	videoCP := streams[videoIdx].InputStream.CodecParameters()
	videoCP.SetWidth(1280)
	videoCP.SetHeight(720)
	videoCP.SetProfile(astiav.ProfileH264High)

	segState := &hlswriter.SegmentState{
		PendingAudioSwitchTransition:      true,
		AudioTransitionBaseAudioSignature: "a:86017:48000:2",
		AudioTransitionBaseVideoSignature: "v:27:1920:1080:77",
		AudioPacketSeenAt: map[int]time.Time{
			audioIdx: time.Now(),
		},
	}
	sc := &config.StreamConfig{
		StreamUID:       "uid_transition_video_format_change",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	inStreams := buildSegmentInputStreams(segState, streams, sc)
	if err := hlswriter.StartNewSegment(144.033, inStreams, sc, segState); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	defer hlswriter.AbortCurrentSegment(segState)

	if !segState.SegmentTransitionAudioSwitch {
		t.Fatalf("expected started segment to be marked as transition")
	}
	if segState.AudioTransitionTargetVideoSignature == "" {
		t.Fatalf("expected transition target video signature to be initialized")
	}

	videoCP.SetWidth(1920)
	videoCP.SetHeight(1080)
	videoCP.SetProfile(astiav.ProfileH264Main)

	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	videoPkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	videoPkt.SetPts(int64(155 * 90000))
	videoPkt.SetDts(int64(155 * 90000))
	videoPkt.SetDuration(3600)
	_ = WritePacket(videoPkt, streams[videoIdx], runner)
	videoPkt.Unref()
	videoPkt.Free()

	if segState.Ctx != nil {
		t.Fatalf("video format change during active audio transition must close current segment")
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("expected pending discontinuity after video format change")
	}
	if !segState.PendingAudioSwitchTransition {
		t.Fatalf("expected audio transition to be re-armed after video format change")
	}
}

func TestTransitionStartCandidateConsistentRejectsMixedRollbackCandidate(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp2, timeBase: astiav.NewRational(1, 90000), sampleRate: 44100, channels: 2},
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

	videoCP := streams[videoIdx].InputStream.CodecParameters()
	videoCP.SetWidth(1920)
	videoCP.SetHeight(1080)
	videoCP.SetProfile(astiav.ProfileH264Main)

	segState := &hlswriter.SegmentState{
		AudioPacketSeenAt: map[int]time.Time{
			audioIdx: time.Now(),
		},
		AudioTransitionBaseAudioSignature:   "a:86017:48000:2",
		AudioTransitionBaseVideoSignature:   "v:27:1920:1080:77",
		AudioTransitionTargetAudioSignature: "a:86016:44100:2",
		AudioTransitionTargetVideoSignature: "v:27:1280:720:100",
	}

	if transitionStartCandidateConsistent(segState, streams, &config.StreamConfig{SegmentDuration: 10}) {
		t.Fatalf("mixed rollback candidate must be rejected before segment start")
	}
}

func TestTransitionStartCandidateConsistentUsesPendingVideoSignature(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp2, timeBase: astiav.NewRational(1, 90000), sampleRate: 44100, channels: 2},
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

	videoCP := streams[videoIdx].InputStream.CodecParameters()
	videoCP.SetWidth(1280)
	videoCP.SetHeight(720)
	videoCP.SetProfile(astiav.ProfileH264High)

	segState := &hlswriter.SegmentState{
		AudioPacketSeenAt: map[int]time.Time{
			audioIdx: time.Now(),
		},
		PendingVideoSignature: map[int][]string{
			videoIdx: {"v:27:1920:1080:77"},
		},
		AudioTransitionBaseAudioSignature:   "a:86017:48000:2",
		AudioTransitionBaseVideoSignature:   "v:27:1920:1080:77",
		AudioTransitionTargetAudioSignature: "a:86016:44100:2",
		AudioTransitionTargetVideoSignature: "v:27:1280:720:100",
	}

	if transitionStartCandidateConsistent(segState, streams, &config.StreamConfig{SegmentDuration: 10}) {
		t.Fatalf("pending video signature must be used to reject mixed rollback candidate")
	}
}

func TestShouldValidateTransitionAudioPacket(t *testing.T) {
	if shouldValidateTransitionAudioPacket(nil) {
		t.Fatalf("nil segment state must not require transition audio validation")
	}

	if shouldValidateTransitionAudioPacket(&hlswriter.SegmentState{}) {
		t.Fatalf("plain segment state must not require transition audio validation")
	}

	if !shouldValidateTransitionAudioPacket(&hlswriter.SegmentState{
		SegmentTransitionAudioSwitch: true,
	}) {
		t.Fatalf("transition-start segment must require transition audio validation")
	}

	if !shouldValidateTransitionAudioPacket(&hlswriter.SegmentState{
		SegmentEndedByAudioSwitch: true,
	}) {
		t.Fatalf("audio-switch tail segment must require transition audio validation")
	}

	if !shouldValidateTransitionAudioPacket(&hlswriter.SegmentState{
		SegmentStartSignatureChanged: true,
	}) {
		t.Fatalf("signature-changed segment must require transition audio validation")
	}

	if !shouldValidateTransitionAudioPacket(&hlswriter.SegmentState{
		AudioTransitionTargetAudioSignature: "a:86016:44100:2",
	}) {
		t.Fatalf("active transition sequence must require transition audio validation")
	}
}

func TestTryStartSegmentWithAudioSyncRecoversStaleTransitionCandidate(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp2, timeBase: astiav.NewRational(1, 90000), sampleRate: 44100, channels: 2},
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

	videoCP := streams[videoIdx].InputStream.CodecParameters()
	videoCP.SetWidth(1920)
	videoCP.SetHeight(1080)
	videoCP.SetProfile(astiav.ProfileH264Main)

	cleanKey := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanKey.SetPts(900000)
	cleanKey.SetDts(900000)
	cleanKey.SetDuration(3600)

	audioPkts := make([]*astiav.Packet, 0, 24)
	for i := 0; i < 24; i++ {
		pkt := newPacketWithPayload(t, newValidMP2FramePayload())
		pts := int64(900000 + i*2160)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(2160)
		audioPkts = append(audioPkts, pkt)
	}

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync:          true,
		PendingKeyPTS:                10.0,
		WaitingAudioSince:            time.Now().Add(-2 * time.Second),
		PendingAudioSwitchTransition: true,
		AudioPacketSeenAt: map[int]time.Time{
			audioIdx: time.Now(),
		},
		AudioTransitionBaseAudioSignature:   fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDAac, 48000, 2),
		AudioTransitionBaseVideoSignature:   fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1920, 1080, astiav.ProfileH264Main),
		AudioTransitionTargetAudioSignature: fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDMp2, 44100, 2),
		AudioTransitionTargetVideoSignature: fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1280, 720, astiav.ProfileH264High),
		PendingVideo: map[int][]*astiav.Packet{
			videoIdx: {cleanKey},
		},
		PendingVideoTB: map[int]astiav.Rational{
			videoIdx: streams[videoIdx].CachedTimeBase,
		},
		PendingVideoAt: map[int][]time.Time{
			videoIdx: {time.Now()},
		},
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: audioPkts,
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
	}
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_transition_candidate_inconsistent",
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
		t.Fatalf("segment must stay blocked until timeout/backlog threshold is reached")
	}
	if segState.Ctx != nil {
		t.Fatalf("segment context must remain closed before mismatch timeout")
	}
	if runner.hardReconnectRequested || runner.reconnectRequested {
		t.Fatalf("reconnect must not be requested while mismatch wait threshold is not reached")
	}
	if !segState.PendingAudioSwitchTransition {
		t.Fatalf("pending transition must stay armed before mismatch timeout")
	}

	segState.WaitingAudioSince = time.Now().Add(-12 * time.Second)
	started = tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if !started {
		t.Fatalf("segment must start after stale transition candidate recovery")
	}
	if segState.Ctx == nil {
		t.Fatalf("segment context must be opened after stale transition candidate recovery")
	}
	if runner.hardReconnectRequested {
		t.Fatalf("hard reconnect must not be requested during stale transition candidate recovery")
	}
	if runner.reconnectRequested {
		t.Fatalf("soft reconnect must not be requested during stale transition candidate recovery")
	}
	if strings.Contains(runner.lastReconnectReason, "audio transition candidate mismatch") {
		t.Fatalf("unexpected reconnect reason: %q", runner.lastReconnectReason)
	}
	if segState.PendingAudioSwitchTransition {
		t.Fatalf("pending audio transition must be cleared by stale transition recovery")
	}
	if segState.AudioTransitionBaseAudioSignature != "" || segState.AudioTransitionBaseVideoSignature != "" {
		t.Fatalf("base transition signatures must be cleared after stale transition recovery")
	}
	if segState.AudioTransitionTargetAudioSignature != "" || segState.AudioTransitionTargetVideoSignature != "" {
		t.Fatalf("target transition signatures must be cleared after stale transition recovery")
	}
	if segState.AudioSyncSuppressedUntil.IsZero() || !segState.AudioSyncSuppressedUntil.After(time.Now()) {
		t.Fatalf("audio sync suppression must be enabled after stale transition recovery")
	}
}

func TestTryStartSegmentWithAudioSyncRecoversMismatchOnBacklogWithoutReconnect(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp2, timeBase: astiav.NewRational(1, 90000), sampleRate: 44100, channels: 2},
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

	videoCP := streams[videoIdx].InputStream.CodecParameters()
	videoCP.SetWidth(1920)
	videoCP.SetHeight(1080)
	videoCP.SetProfile(astiav.ProfileH264Main)

	cleanKey := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	cleanKey.SetPts(900000)
	cleanKey.SetDts(900000)
	cleanKey.SetDuration(3600)

	audioPkts := make([]*astiav.Packet, 0, 24)
	for i := 0; i < 24; i++ {
		pkt := newPacketWithPayload(t, newValidMP2FramePayload())
		pts := int64(900000 + i*2160)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(2160)
		audioPkts = append(audioPkts, pkt)
	}

	largePendingVideo := make([]*astiav.Packet, maxPendingVideoPackets)
	largePendingVideo[0] = cleanKey
	largePendingVideoAt := make([]time.Time, maxPendingVideoPackets)
	largePendingVideoAt[0] = time.Now()

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync:          true,
		PendingKeyPTS:                10.0,
		WaitingAudioSince:            time.Now().Add(-2 * time.Second),
		PendingAudioSwitchTransition: true,
		AudioPacketSeenAt: map[int]time.Time{
			audioIdx: time.Now(),
		},
		AudioTransitionBaseAudioSignature:   fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDAac, 48000, 2),
		AudioTransitionBaseVideoSignature:   fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1920, 1080, astiav.ProfileH264Main),
		AudioTransitionTargetAudioSignature: fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDMp2, 44100, 2),
		AudioTransitionTargetVideoSignature: fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1280, 720, astiav.ProfileH264High),
		PendingVideo: map[int][]*astiav.Packet{
			videoIdx: largePendingVideo,
		},
		PendingVideoTB: map[int]astiav.Rational{
			videoIdx: streams[videoIdx].CachedTimeBase,
		},
		PendingVideoAt: map[int][]time.Time{
			videoIdx: largePendingVideoAt,
		},
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: audioPkts,
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
	}
	defer hlswriter.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_transition_candidate_backlog",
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
		t.Fatalf("segment must start when backlog threshold triggers stale mismatch recovery")
	}
	if segState.Ctx == nil {
		t.Fatalf("segment context must be opened after backlog-triggered mismatch recovery")
	}
	if runner.hardReconnectRequested || runner.reconnectRequested {
		t.Fatalf("backlog-triggered mismatch recovery must not request reconnect")
	}
	if segState.PendingAudioSwitchTransition {
		t.Fatalf("pending transition must be cleared after backlog-triggered recovery")
	}
	if segState.AudioTransitionBaseAudioSignature != "" || segState.AudioTransitionBaseVideoSignature != "" {
		t.Fatalf("base transition signatures must be cleared after backlog-triggered recovery")
	}
	if segState.AudioTransitionTargetAudioSignature != "" || segState.AudioTransitionTargetVideoSignature != "" {
		t.Fatalf("target transition signatures must be cleared after backlog-triggered recovery")
	}
}

func TestWritePacketIgnoresTranscodeInputCodecDifferenceOutsideTransition(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDHevc, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	videoIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			videoIdx = idx
			break
		}
	}
	if videoIdx < 0 {
		t.Fatalf("video stream index not found")
	}

	video := streams[videoIdx]
	video.UseTranscode = true
	video.TranscodeCodecID = astiav.CodecIDH264
	video.TranscodeExtraData = []byte{1, 2, 3}

	segState := &hlswriter.SegmentState{}
	applyTranscodeOverride(segState, video)
	sc := &config.StreamConfig{
		StreamUID:       "uid_transcode_video_difference",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	inStreams := buildSegmentInputStreams(segState, streams, sc)
	if err := hlswriter.StartNewSegment(10.0, inStreams, sc, segState); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	defer hlswriter.AbortCurrentSegment(segState)

	runner := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	videoPkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	videoPkt.SetPts(900000)
	videoPkt.SetDts(900000)
	videoPkt.SetDuration(3600)
	_ = WritePacket(videoPkt, video, runner)
	videoPkt.Unref()
	videoPkt.Free()

	if segState.Ctx == nil {
		t.Fatalf("active segment must stay open for transcode input/output codec difference")
	}
	if segState.PendingDiscontinuity {
		t.Fatalf("transcode input/output codec difference must not schedule discontinuity outside transition")
	}
}
