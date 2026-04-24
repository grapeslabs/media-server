package packet

import (
	"bytes"
	"testing"

	"videostream/internal/hlswriter"
	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
)

func annexB(nalus ...[]byte) []byte {
	out := make([]byte, 0, len(nalus)*8)
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		out = append(out, 0x00, 0x00, 0x00, 0x01)
		out = append(out, n...)
	}
	return out
}

func hevcVPS() []byte { return []byte{0x40, 0x01} }
func hevcSPS() []byte { return []byte{0x42, 0x01} }
func hevcPPS() []byte { return []byte{0x44, 0x01} }
func hevcIDR() []byte { return []byte{0x26, 0x01, 0x9a} }

func TestPacketHasCompleteParamSetsRequiresFullHEVCChain(t *testing.T) {
	partial := annexB(hevcSPS())
	complete := annexB(hevcVPS(), hevcSPS(), hevcPPS())

	if packetHasCompleteParamSets(partial, astiav.CodecIDHevc, 0) {
		t.Fatalf("partial HEVC param-set refresh must not count as complete decoder init chain")
	}
	if !packetHasParamSets(partial, astiav.CodecIDHevc, 0) {
		t.Fatalf("partial HEVC refresh must still be detected as carrying param sets")
	}
	if !packetHasCompleteParamSets(complete, astiav.CodecIDHevc, 0) {
		t.Fatalf("full HEVC VPS/SPS/PPS chain must count as complete")
	}
}

func TestHasUsableCachedVideoParamPrefixRejectsIncompleteHEVCPrefix(t *testing.T) {
	s := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDHevc,
		NALULengthSize:  4,
	}
	s.LastVideoParamSetPrefix = annexB(hevcSPS())
	s.LastVideoParamSetCodecID = astiav.CodecIDHevc
	s.ResetVideoParamSetState(astiav.CodecIDHevc)
	s.ObservedVideoParamSets = streamstate.RequiredVideoParamSets(astiav.CodecIDHevc)

	if hasUsableCachedVideoParamPrefix(s) {
		t.Fatalf("incomplete cached HEVC prefix must not be treated as usable even when observed state is complete")
	}
}

func TestPrependVideoParamSetsIfNeededMergesPartialHEVCRefreshWithCachedCompletePrefix(t *testing.T) {
	s := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDHevc,
		NALULengthSize:  4,
	}
	s.LastVideoParamSetPrefix = annexB(hevcVPS(), hevcSPS(), hevcPPS())
	s.LastVideoParamSetCodecID = astiav.CodecIDHevc
	s.ResetVideoParamSetState(astiav.CodecIDHevc)
	s.MarkObservedVideoParamSetsFromNALUs(astiav.CodecIDHevc, [][]byte{hevcVPS(), hevcSPS(), hevcPPS()})

	pkt := newPacketWithPayload(t, annexB(hevcSPS(), hevcIDR()))
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	segState := &hlswriter.SegmentState{}
	withPrefix, ok := prependVideoParamSetsIfNeeded(pkt, s, segState)
	if !ok || withPrefix == nil {
		t.Fatalf("partial HEVC boundary refresh must prepend cached complete VPS/SPS/PPS prefix")
	}
	defer func() {
		withPrefix.Unref()
		withPrefix.Free()
	}()

	if !packetHasCompleteParamSets(withPrefix.Data(), astiav.CodecIDHevc, 0) {
		t.Fatalf("prepended HEVC packet must carry a complete decoder init chain")
	}
	if !bytes.Contains(withPrefix.Data(), annexB(hevcVPS())) {
		t.Fatalf("prepended packet must include cached VPS")
	}
	if !bytes.Contains(withPrefix.Data(), annexB(hevcPPS())) {
		t.Fatalf("prepended packet must include cached PPS")
	}
}

func TestIsVideoBoundaryStartPacketRequiresCompleteHEVCInitChain(t *testing.T) {
	partialBoundary := newPacketWithPayload(t, annexB(hevcSPS(), hevcIDR()))
	partialBoundary.SetFlags(astiav.PacketFlags(1))
	defer func() {
		partialBoundary.Unref()
		partialBoundary.Free()
	}()

	noCache := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDHevc,
		NALULengthSize:  4,
	}
	if isVideoBoundaryStartPacket(partialBoundary, noCache) {
		t.Fatalf("HEVC boundary with partial in-band param sets and no cache must be rejected")
	}

	withCompleteCache := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDHevc,
		NALULengthSize:  4,
	}
	withCompleteCache.LastVideoParamSetPrefix = annexB(hevcVPS(), hevcSPS(), hevcPPS())
	withCompleteCache.LastVideoParamSetCodecID = astiav.CodecIDHevc
	withCompleteCache.ResetVideoParamSetState(astiav.CodecIDHevc)
	withCompleteCache.MarkObservedVideoParamSetsFromNALUs(astiav.CodecIDHevc, [][]byte{hevcVPS(), hevcSPS(), hevcPPS()})
	if !isVideoBoundaryStartPacket(partialBoundary, withCompleteCache) {
		t.Fatalf("HEVC boundary must be accepted when cached prefix can complete the decoder init chain")
	}
}

func TestUpdateCachedVideoParamSetPrefixPreservesCompleteHEVCChainOnPartialRefresh(t *testing.T) {
	s := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDHevc,
		NALULengthSize:  4,
	}
	s.LastVideoParamSetPrefix = annexB(hevcVPS(), hevcSPS(), hevcPPS())
	s.LastVideoParamSetCodecID = astiav.CodecIDHevc

	updateCachedVideoParamSetPrefix(s, astiav.CodecIDHevc, annexB(hevcSPS()))

	if !packetHasCompleteParamSets(s.LastVideoParamSetPrefix, astiav.CodecIDHevc, 0) {
		t.Fatalf("partial HEVC refresh must not degrade cached full prefix into an incomplete chain")
	}
}
