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
