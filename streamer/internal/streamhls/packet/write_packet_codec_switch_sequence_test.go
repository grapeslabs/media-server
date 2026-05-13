package packet

import (
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func TestWritePacketAudioCodecSwitchSequenceSetsTransitionAndRollback(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
		break
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream not initialized")
	}

	segState := &hlswriter.SegmentState{
		SegmentPublicationState: hlswriter.SegmentPublicationState{
			LastPublishedCodecSignature: "a:86018:48000:2",
		},
	}
	rt := &testRuntime{
		running: true,
		sc: &config.StreamConfig{
			StreamUID:       "uid_audio_codec_switch_sequence",
			OutputDir:       t.TempDir(),
			SegmentDuration: 10,
		},
		segState: segState,
		streams:  streams,
	}

	sendAudio := func(payload []byte, pts int64) {
		t.Helper()
		pkt := newPacketWithPayload(t, payload)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(1920)
		if err := WritePacket(pkt, audio, rt); err != nil {
			pkt.Unref()
			pkt.Free()
			t.Fatalf("WritePacket() failed: %v", err)
		}
		pkt.Unref()
		pkt.Free()
	}

	// Use PTS in the 10s+ window to avoid early-return branch for unopened context.
	// This keeps the discontinuity path reachable in the same call.
	sendAudio(newValidMP2FramePayload(), 990000)
	if segState.PendingAudioSwitchTransition {
		t.Fatalf("transition must not be armed before observed codec hold time")
	}
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must stay AAC before confirmation, got %v", audio.CachedCodecID)
	}

	// Force observed-codec hold time and confirm AAC -> MP2 switch.
	audio.PendingAudioCodecSince = time.Now().Add(-stablePendingTransitionAudioMinDuration - 100*time.Millisecond)
	sendAudio(newValidMP2FramePayload(), 991920)
	if segState.PendingAudioSwitchRollback {
		t.Fatalf("first confirmed switch must not be rollback")
	}
	if audio.CachedCodecID != astiav.CodecIDMp2 {
		t.Fatalf("cached codec must switch to MP2, got %v", audio.CachedCodecID)
	}
	if segState.LastAudioCodecSwitchFrom != astiav.CodecIDAac || segState.LastAudioCodecSwitchTo != astiav.CodecIDMp2 {
		t.Fatalf("unexpected first switch pair: %v -> %v", segState.LastAudioCodecSwitchFrom, segState.LastAudioCodecSwitchTo)
	}
	if segState.LastAudioCodecSwitchAt.IsZero() {
		t.Fatalf("confirmed switch must stamp LastAudioCodecSwitchAt")
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("confirmed switch must schedule discontinuity")
	}

	// Simulate transition completion before testing rollback confirmation path.
	// Rollback suppression is covered by a dedicated regression test below.
	segState.PendingAudioSwitchTransition = false

	// First reverse mismatch only seeds pending observed codec.
	sendAudio([]byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC}, 993840)
	if segState.PendingAudioSwitchRollback {
		t.Fatalf("rollback must not arm before reverse observed codec hold time")
	}

	// Force rollback hold time and confirm MP2 -> AAC switch inside rollback window.
	audio.PendingAudioCodecSince = time.Now().Add(-audioCodecSwitchRollbackWindow - 100*time.Millisecond)
	sendAudio([]byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC}, 995760)
	if !segState.PendingAudioSwitchTransition {
		t.Fatalf("reverse confirmed switch must keep transition armed")
	}
	if !segState.PendingAudioSwitchRollback {
		t.Fatalf("reverse confirmed switch inside rollback window must arm rollback")
	}
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must switch back to AAC, got %v", audio.CachedCodecID)
	}
	if segState.LastAudioCodecSwitchFrom != astiav.CodecIDMp2 || segState.LastAudioCodecSwitchTo != astiav.CodecIDAac {
		t.Fatalf("unexpected rollback switch pair: %v -> %v", segState.LastAudioCodecSwitchFrom, segState.LastAudioCodecSwitchTo)
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("codec switch sequence must keep discontinuity pending")
	}
}

func TestWritePacketAudioCodecRollbackDuringPendingTransitionIsSuppressed(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
		break
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream not initialized")
	}

	segState := &hlswriter.SegmentState{
		SegmentPublicationState: hlswriter.SegmentPublicationState{
			LastPublishedCodecSignature: "a:86018:48000:2",
		},
	}
	rt := &testRuntime{
		running: true,
		sc: &config.StreamConfig{
			StreamUID:       "uid_audio_codec_rollback_suppression",
			OutputDir:       t.TempDir(),
			SegmentDuration: 10,
		},
		segState: segState,
		streams:  streams,
	}

	sendAudio := func(payload []byte, pts int64) {
		t.Helper()
		pkt := newPacketWithPayload(t, payload)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(1920)
		if err := WritePacket(pkt, audio, rt); err != nil {
			pkt.Unref()
			pkt.Free()
			t.Fatalf("WritePacket() failed: %v", err)
		}
		pkt.Unref()
		pkt.Free()
	}

	// Confirm initial AAC -> MP2 switch.
	sendAudio(newValidMP2FramePayload(), 990000)
	audio.PendingAudioCodecSince = time.Now().Add(-stablePendingTransitionAudioMinDuration - 100*time.Millisecond)
	sendAudio(newValidMP2FramePayload(), 991920)
	if audio.CachedCodecID != astiav.CodecIDMp2 {
		t.Fatalf("cached codec must be MP2 after first confirmed switch, got %v", audio.CachedCodecID)
	}
	if !segState.PendingAudioSwitchTransition {
		t.Fatalf("first switch must arm transition state")
	}

	// Isolate rollback attempt: keep transition pending, clear previous pending discontinuity,
	// and force reverse observed codec hold to be satisfied.
	segState.PendingDiscontinuity = false
	audio.PendingAudioCodecID = astiav.CodecIDAac
	audio.PendingAudioCodecSince = time.Now().Add(-audioCodecSwitchRollbackWindow - 100*time.Millisecond)

	sendAudio([]byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC}, 993840)

	if audio.CachedCodecID != astiav.CodecIDMp2 {
		t.Fatalf("rollback during active transition must stay suppressed; codec switched to %v", audio.CachedCodecID)
	}
	if segState.PendingAudioSwitchRollback {
		t.Fatalf("rollback flag must not arm during active transition suppression")
	}
	if segState.PendingDiscontinuity {
		t.Fatalf("suppressed rollback must not re-arm discontinuity")
	}
	if segState.LastAudioCodecSwitchFrom != astiav.CodecIDAac || segState.LastAudioCodecSwitchTo != astiav.CodecIDMp2 {
		t.Fatalf("last confirmed switch must remain AAC->MP2, got %v->%v", segState.LastAudioCodecSwitchFrom, segState.LastAudioCodecSwitchTo)
	}
}

func TestWritePacketAudioCodecFlapSuppressionBlocksThirdFlipAfterRollback(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
		break
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream not initialized")
	}

	segState := &hlswriter.SegmentState{
		SegmentPublicationState: hlswriter.SegmentPublicationState{
			LastPublishedCodecSignature: "a:86018:48000:2",
		},
	}
	rt := &testRuntime{
		running: true,
		sc: &config.StreamConfig{
			StreamUID:       "uid_audio_codec_flap_suppression",
			OutputDir:       t.TempDir(),
			SegmentDuration: 10,
		},
		segState: segState,
		streams:  streams,
	}

	sendAudio := func(payload []byte, pts int64) {
		t.Helper()
		pkt := newPacketWithPayload(t, payload)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(1920)
		if err := WritePacket(pkt, audio, rt); err != nil {
			pkt.Unref()
			pkt.Free()
			t.Fatalf("WritePacket() failed: %v", err)
		}
		pkt.Unref()
		pkt.Free()
	}

	// 1) Confirm AAC -> MP2.
	sendAudio(newValidMP2FramePayload(), 990000)
	audio.PendingAudioCodecSince = time.Now().Add(-stablePendingTransitionAudioMinDuration - 100*time.Millisecond)
	sendAudio(newValidMP2FramePayload(), 991920)
	if audio.CachedCodecID != astiav.CodecIDMp2 {
		t.Fatalf("cached codec must switch to MP2, got %v", audio.CachedCodecID)
	}

	// 2) Allow rollback path and confirm MP2 -> AAC.
	segState.PendingAudioSwitchTransition = false
	sendAudio([]byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC}, 993840)
	audio.PendingAudioCodecSince = time.Now().Add(-audioCodecSwitchRollbackWindow - 100*time.Millisecond)
	sendAudio([]byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC}, 995760)
	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("cached codec must rollback to AAC, got %v", audio.CachedCodecID)
	}
	if segState.AudioCodecFlapSuppressUntil.IsZero() || !segState.AudioCodecFlapSuppressUntil.After(time.Now()) {
		t.Fatalf("rollback confirmation must arm codec flap suppression window")
	}

	// 3) Third flip attempt AAC -> MP2 must be suppressed while window is active.
	segState.PendingDiscontinuity = false
	audio.PendingAudioCodecID = astiav.CodecIDMp2
	audio.PendingAudioCodecSince = time.Now().Add(-stablePendingTransitionAudioMinDuration - 100*time.Millisecond)
	sendAudio(newValidMP2FramePayload(), 997680)

	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("third flip inside suppression window must be ignored; got %v", audio.CachedCodecID)
	}
	if segState.PendingDiscontinuity {
		t.Fatalf("suppressed third flip must not schedule discontinuity")
	}
	if segState.LastAudioCodecSwitchFrom != astiav.CodecIDMp2 || segState.LastAudioCodecSwitchTo != astiav.CodecIDAac {
		t.Fatalf("last confirmed switch must remain MP2->AAC rollback, got %v->%v", segState.LastAudioCodecSwitchFrom, segState.LastAudioCodecSwitchTo)
	}
}

func TestApplyStaticOverridesPinsPassthroughAudioCodecDuringAACMPEGMismatch(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var audioIdx int
	audioIdx = -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeAudio {
			audioIdx = idx
			ss.CachedCodecID = astiav.CodecIDAac
			ss.InputStream.CodecParameters().SetCodecID(astiav.CodecIDMp2)
		}
	}
	if audioIdx < 0 {
		t.Fatal("audio stream not initialized")
	}

	segState := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{
		StreamUID:       "uid_apply_static_overrides_pin_audio",
		SegmentDuration: 10,
	}

	applyStaticOverrides(segState, streams, sc)

	if segState.CodecOverride == nil {
		t.Fatal("CodecOverride must be initialized for pinned passthrough audio codec")
	}
	if got := segState.CodecOverride[audioIdx]; got != astiav.CodecIDAac {
		t.Fatalf("pinned passthrough codec override = %v, want %v", got, astiav.CodecIDAac)
	}
}

func TestWritePacketAudioCodecRollbackAcrossSegmentIntervalArmsSuppression(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
		break
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream not initialized")
	}

	segState := &hlswriter.SegmentState{
		SegmentPublicationState: hlswriter.SegmentPublicationState{
			LastPublishedCodecSignature: "a:86018:48000:2",
		},
	}
	rt := &testRuntime{
		running: true,
		sc: &config.StreamConfig{
			StreamUID:       "uid_audio_codec_rollback_interval",
			OutputDir:       t.TempDir(),
			SegmentDuration: 10,
		},
		segState: segState,
		streams:  streams,
	}

	sendAudio := func(payload []byte, pts int64) {
		t.Helper()
		pkt := newPacketWithPayload(t, payload)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(1920)
		if err := WritePacket(pkt, audio, rt); err != nil {
			pkt.Unref()
			pkt.Free()
			t.Fatalf("WritePacket() failed: %v", err)
		}
		pkt.Unref()
		pkt.Free()
	}

	// 1) Confirm initial AAC -> MP2 switch.
	sendAudio(newValidMP2FramePayload(), 990000)
	audio.PendingAudioCodecSince = time.Now().Add(-stablePendingTransitionAudioMinDuration - 100*time.Millisecond)
	sendAudio(newValidMP2FramePayload(), 991920)
	if audio.CachedCodecID != astiav.CodecIDMp2 {
		t.Fatalf("cached codec must switch to MP2, got %v", audio.CachedCodecID)
	}

	// Simulate a reverse switch arriving one segment later (~10s), not within the
	// old ultra-short rollback window.
	segState.PendingAudioSwitchTransition = false
	segState.LastAudioCodecSwitchAt = time.Now().Add(-10 * time.Second)

	// 2) Confirm reverse MP2 -> AAC and require rollback/suppression arming.
	sendAudio([]byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC}, 993840)
	audio.PendingAudioCodecSince = time.Now().Add(-audioCodecSwitchRollbackWindow - 100*time.Millisecond)
	sendAudio([]byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC}, 995760)

	if !segState.PendingAudioSwitchRollback {
		t.Fatalf("reverse switch across segment interval must still be treated as rollback flap")
	}
	if segState.AudioCodecFlapSuppressUntil.IsZero() || !segState.AudioCodecFlapSuppressUntil.After(time.Now()) {
		t.Fatalf("rollback across segment interval must arm codec flap suppression window")
	}

	// 3) Third flip attempt must be blocked by suppression.
	segState.PendingDiscontinuity = false
	audio.PendingAudioCodecID = astiav.CodecIDMp2
	audio.PendingAudioCodecSince = time.Now().Add(-stablePendingTransitionAudioMinDuration - 100*time.Millisecond)
	sendAudio(newValidMP2FramePayload(), 997680)

	if audio.CachedCodecID != astiav.CodecIDAac {
		t.Fatalf("third flip inside suppression window must be ignored; got %v", audio.CachedCodecID)
	}
	if segState.PendingDiscontinuity {
		t.Fatalf("suppressed third flip must not schedule discontinuity")
	}
}
