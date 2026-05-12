package packet

import (
	"testing"
	"time"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func newPacketWithPayload(t *testing.T, data []byte) *astiav.Packet {
	t.Helper()
	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	if err := pkt.FromData(data); err != nil {
		pkt.Free()
		t.Fatalf("FromData() failed: %v", err)
	}
	return pkt
}

func newValidMP2FramePayload() []byte {
	// MPEG-1 Layer II, 192 kbps, 44.1 kHz, stereo.
	frame := make([]byte, 626)
	copy(frame, []byte{0xFF, 0xFD, 0xA0, 0x00})
	return frame
}

func TestMarkAudioCodecSwitchTransitionRollback(t *testing.T) {
	segState := &hlswriter.SegmentState{}
	t0 := time.Unix(1000, 0)

	markAudioCodecSwitchTransition(segState, 2, astiav.CodecIDAac, astiav.CodecIDMp2, t0)
	if !segState.PendingAudioSwitchTransition {
		t.Fatalf("PendingAudioSwitchTransition must be true")
	}
	if segState.PendingAudioSwitchRollback {
		t.Fatalf("first switch must not be marked as rollback")
	}

	markAudioCodecSwitchTransition(segState, 2, astiav.CodecIDMp2, astiav.CodecIDAac, t0.Add(2*time.Second))
	if !segState.PendingAudioSwitchRollback {
		t.Fatalf("reverse switch in rollback window must set PendingAudioSwitchRollback")
	}
	if segState.LastAudioCodecSwitchFrom != astiav.CodecIDMp2 || segState.LastAudioCodecSwitchTo != astiav.CodecIDAac {
		t.Fatalf("unexpected last codec switch pair: %v -> %v", segState.LastAudioCodecSwitchFrom, segState.LastAudioCodecSwitchTo)
	}
}

func TestTransitionAudioPacketValidationAACRequiresPayloadADTS(t *testing.T) {
	fc := astiav.AllocFormatContext()
	if fc == nil {
		t.Fatalf("AllocFormatContext returned nil")
	}
	defer fc.Free()

	audio := fc.NewStream(nil)
	if audio == nil {
		t.Fatalf("NewStream returned nil")
	}
	audio.CodecParameters().SetMediaType(astiav.MediaTypeAudio)
	audio.CodecParameters().SetCodecID(astiav.CodecIDAac)
	audio.CodecParameters().SetSampleRate(48000)
	audio.CodecParameters().SetChannelLayout(astiav.ChannelLayoutStereo)
	if err := audio.CodecParameters().SetExtraData([]byte{0x11, 0x90}); err != nil {
		t.Fatalf("SetExtraData failed: %v", err)
	}

	segState := &hlswriter.SegmentState{}
	ss := &StreamState{
		InputStream:     audio,
		CachedMediaType: astiav.MediaTypeAudio,
		CachedCodecID:   astiav.CodecIDAac,
	}
	pkt := newPacketWithPayload(t, []byte{0x11, 0x22, 0x33, 0x44})
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	if isTransitionAudioPacketValid(segState, ss, pkt) {
		t.Fatalf("AAC config extradata must not validate a non-ADTS AAC payload")
	}
}

func TestMarkAudioCodecSwitchTransitionNoRollbackOutsideWindow(t *testing.T) {
	segState := &hlswriter.SegmentState{}
	t0 := time.Unix(2000, 0)

	markAudioCodecSwitchTransition(segState, 3, astiav.CodecIDAac, astiav.CodecIDMp2, t0)
	markAudioCodecSwitchTransition(segState, 3, astiav.CodecIDMp2, astiav.CodecIDAac, t0.Add(audioCodecSwitchRollbackDetectWindow+time.Second))
	if segState.PendingAudioSwitchRollback {
		t.Fatalf("rollback outside window must not be flagged")
	}
}

func TestTransitionAudioPacketValidationAAC(t *testing.T) {
	segState := &hlswriter.SegmentState{}
	ss := &StreamState{
		CachedMediaType: astiav.MediaTypeAudio,
		CachedCodecID:   astiav.CodecIDAac,
	}

	// ADTS: 48kHz stereo (enough for ParseADTSHeader).
	validPkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0xFF, 0xFC})
	defer func() {
		validPkt.Unref()
		validPkt.Free()
	}()
	if !isTransitionAudioPacketValid(segState, ss, validPkt) {
		t.Fatalf("valid AAC ADTS packet must pass transition validation")
	}

	invalidPkt := newPacketWithPayload(t, []byte{0x11, 0x22, 0x33, 0x44})
	defer func() {
		invalidPkt.Unref()
		invalidPkt.Free()
	}()
	if isTransitionAudioPacketValid(segState, ss, invalidPkt) {
		t.Fatalf("invalid AAC packet must fail transition validation")
	}

	badSyncPkt := newPacketWithPayload(t, []byte{0xFF, 0xFD, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	defer func() {
		badSyncPkt.Unref()
		badSyncPkt.Free()
	}()
	if isTransitionAudioPacketValid(segState, ss, badSyncPkt) {
		t.Fatalf("AAC packet with invalid ADTS syncword must fail transition validation")
	}
}

func TestTransitionAudioPacketValidationMP2(t *testing.T) {
	segState := &hlswriter.SegmentState{}
	ss := &StreamState{
		CachedMediaType: astiav.MediaTypeAudio,
		CachedCodecID:   astiav.CodecIDMp2,
	}

	validPkt := newPacketWithPayload(t, newValidMP2FramePayload())
	defer func() {
		validPkt.Unref()
		validPkt.Free()
	}()
	if !isTransitionAudioPacketValid(segState, ss, validPkt) {
		t.Fatalf("valid MP2 packet must pass transition validation")
	}

	invalidPkt := newPacketWithPayload(t, []byte{0x00, 0x00, 0x00, 0x00})
	defer func() {
		invalidPkt.Unref()
		invalidPkt.Free()
	}()
	if isTransitionAudioPacketValid(segState, ss, invalidPkt) {
		t.Fatalf("invalid MP2 packet must fail transition validation")
	}
}

func TestTransitionAudioPacketValidationMP2RejectsTruncatedFrame(t *testing.T) {
	segState := &hlswriter.SegmentState{}
	ss := &StreamState{
		CachedMediaType: astiav.MediaTypeAudio,
		CachedCodecID:   astiav.CodecIDMp2,
	}

	truncated := newPacketWithPayload(t, []byte{0xFF, 0xFD, 0xA0, 0x00, 0x11, 0x22})
	defer func() {
		truncated.Unref()
		truncated.Free()
	}()
	if isTransitionAudioPacketValid(segState, ss, truncated) {
		t.Fatalf("truncated MP2 frame must fail transition validation")
	}
}

func TestTransitionAudioPacketValidationMP2RejectsPrefixedFrame(t *testing.T) {
	segState := &hlswriter.SegmentState{}
	ss := &StreamState{
		CachedMediaType: astiav.MediaTypeAudio,
		CachedCodecID:   astiav.CodecIDMp2,
	}

	prefixed := append([]byte{0x00, 0x11}, newValidMP2FramePayload()...)
	pkt := newPacketWithPayload(t, prefixed)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()
	if isTransitionAudioPacketValid(segState, ss, pkt) {
		t.Fatalf("MP2 frame with leading junk must fail transition validation")
	}
}

func TestMarkAudioCodecSwitchTransitionSeedsBasePublishedSignature(t *testing.T) {
	segState := &hlswriter.SegmentState{
		SegmentPublicationState: hlswriter.SegmentPublicationState{
			LastPublishedCodecSignature: "a:86017:48000:2|v:27:1920:1080:77",
		},
		AudioTransitionTargetAudioSignature: "a:86016:44100:2",
		AudioTransitionTargetVideoSignature: "v:27:1280:720:100",
	}

	markAudioCodecSwitchTransition(segState, 2, astiav.CodecIDAac, astiav.CodecIDMp2, time.Unix(3000, 0))

	if segState.AudioTransitionBaseAudioSignature != "a:86017:48000:2" {
		t.Fatalf("base audio signature = %q", segState.AudioTransitionBaseAudioSignature)
	}
	if segState.AudioTransitionBaseVideoSignature != "v:27:1920:1080:77" {
		t.Fatalf("base video signature = %q", segState.AudioTransitionBaseVideoSignature)
	}
	if segState.AudioTransitionTargetAudioSignature != "" || segState.AudioTransitionTargetVideoSignature != "" {
		t.Fatalf("transition target signatures must be cleared on new audio switch")
	}
}

func TestFirstStablePendingTransitionAudioIndexFindsStableRunAfterInvalidLead(t *testing.T) {
	segState := &hlswriter.SegmentState{}
	ss := &StreamState{
		CachedMediaType: astiav.MediaTypeAudio,
		CachedCodecID:   astiav.CodecIDMp2,
		CachedTimeBase:  astiav.NewRational(1, 90000),
	}

	invalidPkt := newPacketWithPayload(t, []byte{0x00, 0x00, 0x00, 0x00})
	invalidPkt.SetDuration(2160)
	pkts := []*astiav.Packet{invalidPkt}
	for i := 0; i < 24; i++ {
		pkt := newPacketWithPayload(t, newValidMP2FramePayload())
		pkt.SetDuration(2160)
		pkts = append(pkts, pkt)
	}
	defer func() {
		for _, pkt := range pkts {
			pkt.Unref()
			pkt.Free()
		}
	}()

	idx, ok := firstStablePendingTransitionAudioIndex(segState, ss, pkts)
	if !ok {
		t.Fatalf("expected stable run to be found")
	}
	if idx != 1 {
		t.Fatalf("stable run start index = %d, want 1", idx)
	}
}
