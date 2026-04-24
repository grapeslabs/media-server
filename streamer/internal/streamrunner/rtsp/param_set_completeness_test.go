package rtsp

import (
	"testing"
	streamhlsruntime "videostream/internal/streamhls/runtime"
	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
)

func buildHEVCCExtra(vps, sps, pps []byte) []byte {
	out := make([]byte, 0, 64)
	header := make([]byte, 23)
	header[0] = 1
	header[21] = 0xFF // lengthSizeMinusOne=3
	header[22] = 3    // num arrays
	out = append(out, header...)
	addArray := func(nalType byte, nal []byte) {
		out = append(out, nalType&0x3F)
		out = append(out, 0x00, 0x01)
		out = append(out, byte(len(nal)>>8), byte(len(nal)))
		out = append(out, nal...)
	}
	addArray(32, vps)
	addArray(33, sps)
	addArray(34, pps)
	return out
}

func TestHEVCParamSetCompletenessRequiresVpsSpsPps(t *testing.T) {
	s := &streamstate.StreamState{CachedCodecID: astiav.CodecIDHevc}

	updateRTSPParamSets(s, astiav.CodecIDHevc, []byte{0x00, 0x00, 0x01, 0x42, 0x01}) // SPS
	if s.HasCompleteVideoParamSets(astiav.CodecIDHevc) {
		t.Fatalf("HEVC completeness must remain false with SPS only")
	}

	updateRTSPParamSets(s, astiav.CodecIDHevc, []byte{0x00, 0x00, 0x01, 0x44, 0x01}) // PPS
	if s.HasCompleteVideoParamSets(astiav.CodecIDHevc) {
		t.Fatalf("HEVC completeness must remain false with SPS+PPS only")
	}

	updateRTSPParamSets(s, astiav.CodecIDHevc, []byte{0x00, 0x00, 0x01, 0x26, 0x01}) // IDR
	if s.HasCompleteVideoParamSets(astiav.CodecIDHevc) {
		t.Fatalf("HEVC completeness must ignore non-param-set NALs")
	}

	updateRTSPParamSets(s, astiav.CodecIDHevc, []byte{0x00, 0x00, 0x01, 0x40, 0x01}) // VPS
	if !s.HasCompleteVideoParamSets(astiav.CodecIDHevc) {
		t.Fatalf("HEVC completeness must require VPS+SPS+PPS before becoming true")
	}
}

func TestH264ParamSetCompletenessRequiresSpsPps(t *testing.T) {
	s := &streamstate.StreamState{CachedCodecID: astiav.CodecIDH264}

	updateRTSPParamSets(s, astiav.CodecIDH264, []byte{0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F}) // SPS
	if s.HasCompleteVideoParamSets(astiav.CodecIDH264) {
		t.Fatalf("H264 completeness must remain false with SPS only")
	}

	updateRTSPParamSets(s, astiav.CodecIDH264, []byte{0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80}) // PPS
	if !s.HasCompleteVideoParamSets(astiav.CodecIDH264) {
		t.Fatalf("H264 completeness must become true with SPS+PPS")
	}
}

func TestHEVCParamSetCompletenessFromExtradataAndReset(t *testing.T) {
	vps := []byte{0x40, 0x01}
	sps := []byte{0x42, 0x01}
	pps := []byte{0x44, 0x01}
	s := &streamstate.StreamState{
		CachedCodecID:      astiav.CodecIDHevc,
		UseTranscode:       true,
		TranscodeExtraData: buildHEVCCExtra(vps, sps, pps),
	}

	updateRTSPParamSets(s, astiav.CodecIDHevc, nil)
	if !s.HasCompleteVideoParamSets(astiav.CodecIDHevc) {
		t.Fatalf("HEVC completeness must be satisfied by full extradata")
	}

	streamhlsruntime.ResetStreamRuntimeState(s)
	if s.HasCompleteVideoParamSets(astiav.CodecIDHevc) {
		t.Fatalf("HEVC completeness must be invalidated after runtime reset")
	}
	if s.ObservedVideoParamSets != 0 {
		t.Fatalf("ObservedVideoParamSets must be reset")
	}
	if s.RequiredVideoParamSets != streamstate.RequiredVideoParamSets(astiav.CodecIDHevc) {
		t.Fatalf("RequiredVideoParamSets must stay mapped to active codec after reset")
	}
}

func TestInitNALUsBoundaryPrependRequiresCompleteParamSets(t *testing.T) {
	enc := &rtph264.Encoder{PayloadType: 96}
	if err := enc.Init(); err != nil {
		t.Fatalf("rtph264 encoder init failed: %v", err)
	}

	s := &streamstate.StreamState{
		RTPEncoder:      enc,
		DescMedia:       &description.Media{Type: description.MediaTypeVideo},
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDH264,
		CachedTimeBase:  astiav.NewRational(1, 90000),
		IngestReadiness: streamstate.IngestReady,
		SentInitNALUs:   true,
	}

	// Incomplete refresh (SPS only) must not re-arm prepend.
	updateRTSPParamSets(s, astiav.CodecIDH264, []byte{0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F})
	if !s.SentInitNALUs {
		t.Fatalf("incomplete param-set refresh must not re-arm InitNALUs prepend")
	}
	if s.HasCompleteVideoParamSets(astiav.CodecIDH264) {
		t.Fatalf("SPS-only state must stay incomplete")
	}

	boundary := astiav.AllocPacket()
	if boundary == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	defer func() {
		boundary.Unref()
		boundary.Free()
	}()
	if err := boundary.FromData([]byte{0x00, 0x00, 0x01, 0x65, 0x88}); err != nil {
		t.Fatalf("FromData failed: %v", err)
	}
	boundary.SetPts(900)
	boundary.SetDts(900)

	// Even with unsent flag false, incomplete InitNALUs must not be emitted.
	s.SentInitNALUs = false
	(&Handler{}).HandlePacket(boundary, s, rtspRuntimeStub{})
	if s.SentInitNALUs {
		t.Fatalf("boundary packet must not consume InitNALUs when param-set state is incomplete")
	}

	// Complete refresh (PPS) must re-arm prepend.
	updateRTSPParamSets(s, astiav.CodecIDH264, []byte{0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80})
	if !s.HasCompleteVideoParamSets(astiav.CodecIDH264) {
		t.Fatalf("SPS+PPS state must be complete")
	}
	if s.SentInitNALUs {
		t.Fatalf("complete param-set refresh must re-arm InitNALUs prepend")
	}

	(&Handler{}).HandlePacket(boundary, s, rtspRuntimeStub{})
	if !s.SentInitNALUs {
		t.Fatalf("first boundary after complete refresh must consume InitNALUs prepend")
	}
}
