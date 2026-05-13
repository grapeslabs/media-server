package utils

import (
	"bytes"
	"testing"

	"github.com/asticode/go-astiav"
)

func TestSplitAnnexBNALUsAndHasStartCode(t *testing.T) {
	data := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1E,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xCE, 0x06, 0xE2,
	}

	if !HasAnnexBStartCode(data) {
		t.Fatal("expected annexb start code to be detected")
	}

	nalus := SplitAnnexBNALUs(data)
	if len(nalus) != 2 {
		t.Fatalf("expected 2 nalus, got %d", len(nalus))
	}
	if !bytes.Equal(nalus[0], []byte{0x67, 0x42, 0x00, 0x1E}) {
		t.Fatalf("unexpected first nalu: %x", nalus[0])
	}
	if !bytes.Equal(nalus[1], []byte{0x68, 0xCE, 0x06, 0xE2}) {
		t.Fatalf("unexpected second nalu: %x", nalus[1])
	}

	if HasAnnexBStartCode([]byte{0x67, 0x42, 0x00, 0x1E}) {
		t.Fatal("unexpected annexb detection without start code")
	}
	if got := SplitAnnexBNALUs([]byte{0x67, 0x42}); got != nil {
		t.Fatalf("expected nil for invalid annexb, got %v", got)
	}
}

func TestSplitLengthPrefixedNALUs(t *testing.T) {
	data4 := []byte{
		0x00, 0x00, 0x00, 0x02, 0x67, 0x01,
		0x00, 0x00, 0x00, 0x02, 0x68, 0x02,
	}
	nalus := SplitLengthPrefixedNALUs(data4)
	if len(nalus) != 2 {
		t.Fatalf("expected 2 nalus for 4-byte lengths, got %d", len(nalus))
	}

	data2 := []byte{
		0x00, 0x02, 0x67, 0x01,
		0x00, 0x02, 0x68, 0x02,
	}
	nalus = SplitLengthPrefixedNALUs(data2)
	if len(nalus) != 2 {
		t.Fatalf("expected 2 nalus for 2-byte lengths, got %d", len(nalus))
	}

	nalus = SplitLengthPrefixedNALUsWithSize(data4, 4)
	if len(nalus) != 2 {
		t.Fatalf("expected 2 nalus with explicit size, got %d", len(nalus))
	}

	if got := SplitLengthPrefixedNALUsWithSize([]byte{0x00, 0x00, 0x00, 0x10, 0x67}, 4); got != nil {
		t.Fatalf("expected nil for broken length-prefixed payload, got %v", got)
	}
}

func TestSplitNALUsHelpers(t *testing.T) {
	annexB := []byte{
		0x00, 0x00, 0x01, 0x67, 0x01,
		0x00, 0x00, 0x01, 0x68, 0x02,
	}
	if got := SplitNALUs(annexB); len(got) != 2 {
		t.Fatalf("expected SplitNALUs to parse annexb, got %d", len(got))
	}

	avcc := []byte{
		0x00, 0x00, 0x00, 0x02, 0x67, 0x01,
		0x00, 0x00, 0x00, 0x02, 0x68, 0x02,
	}
	if got := SplitNALUsWithSize(avcc, 4); len(got) != 2 {
		t.Fatalf("expected SplitNALUsWithSize to parse AVCC, got %d", len(got))
	}

	if got := SplitNALUsForCodec(annexB, 0, astiav.CodecIDH264); len(got) != 2 {
		t.Fatalf("expected codec-aware split for h264 annexb, got %d", len(got))
	}
	if got := SplitNALUsForCodec(avcc, 4, astiav.CodecIDH264); len(got) != 2 {
		t.Fatalf("expected codec-aware split for h264 avcc, got %d", len(got))
	}

	hevcType0AnnexB := []byte{
		0x00, 0x00, 0x01, 0x00, 0x01, // HEVC type 0 is valid.
		0x00, 0x00, 0x01, 0x02, 0x01,
	}
	if got := SplitNALUsForCodec(hevcType0AnnexB, 0, astiav.CodecIDHevc); len(got) != 2 {
		t.Fatalf("expected codec-aware split for hevc type0 annexb, got %d", len(got))
	}

	hevcRawSingleNAL := []byte{0x26, 0x01, 0x9a, 0xbb} // HEVC IDR NAL without start code.
	if got := SplitNALUsForCodec(hevcRawSingleNAL, 0, astiav.CodecIDHevc); len(got) != 1 {
		t.Fatalf("expected codec-aware split for raw single HEVC NAL, got %d", len(got))
	}

}

func TestLengthSizeHelpers(t *testing.T) {
	h264Extra := []byte{
		0x01, 0x64, 0x00, 0x1F, 0xFF, 0xE1,
		0x00, 0x04, 0x67, 0x42, 0x00, 0x1E,
		0x01, 0x00, 0x04, 0x68, 0xCE, 0x06, 0xE2,
	}
	if got := H264LengthSize(h264Extra); got != 4 {
		t.Fatalf("expected h264 length size 4, got %d", got)
	}
	if got := H264LengthSize([]byte{0x00}); got != 0 {
		t.Fatalf("expected invalid h264 extra to return 0, got %d", got)
	}

	h265Extra := make([]byte, 23)
	h265Extra[0] = 1
	h265Extra[21] = 0xFF // lengthSizeMinusOne=3 => 4
	if got := H265LengthSize(h265Extra); got != 4 {
		t.Fatalf("expected h265 length size 4, got %d", got)
	}
	if got := H265LengthSize([]byte{0x00}); got != 0 {
		t.Fatalf("expected invalid h265 extra to return 0, got %d", got)
	}
}

func TestIsKeyframeAnnexB(t *testing.T) {
	h264IDR := []byte{
		0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1E,
		0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	}
	if !IsKeyframeAnnexB(h264IDR, astiav.CodecIDH264) {
		t.Fatal("expected h264 idr to be keyframe")
	}

	h264NonIDR := []byte{
		0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1E,
		0x00, 0x00, 0x01, 0x61, 0x88, 0x84,
	}
	if IsKeyframeAnnexB(h264NonIDR, astiav.CodecIDH264) {
		t.Fatal("expected non-idr h264 payload to be non-keyframe")
	}

	h265IDR := []byte{
		0x00, 0x00, 0x01, 0x26, 0x01, // type 19
	}
	if !IsKeyframeAnnexB(h265IDR, astiav.CodecIDHevc) {
		t.Fatal("expected h265 idr to be keyframe")
	}

	h265CRA := []byte{
		0x00, 0x00, 0x01, 0x2a, 0x01, // type 21 (CRA)
	}
	if !IsKeyframeAnnexB(h265CRA, astiav.CodecIDHevc) {
		t.Fatal("expected h265 CRA to be keyframe")
	}

	h265NonIRAP := []byte{
		0x00, 0x00, 0x01, 0x02, 0x01, // type 1
	}
	if IsKeyframeAnnexB(h265NonIRAP, astiav.CodecIDHevc) {
		t.Fatal("expected non-IRAP h265 payload to be non-keyframe")
	}
}

func TestIsIndependentKeyframeAnnexB(t *testing.T) {
	h264IDR := []byte{
		0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	}
	if !IsIndependentKeyframeAnnexB(h264IDR, astiav.CodecIDH264) {
		t.Fatal("expected h264 IDR to be independent keyframe")
	}

	h265IDR := []byte{
		0x00, 0x00, 0x01, 0x26, 0x01, // type 19
	}
	if !IsIndependentKeyframeAnnexB(h265IDR, astiav.CodecIDHevc) {
		t.Fatal("expected h265 IDR to be independent keyframe")
	}

	h265CRA := []byte{
		0x00, 0x00, 0x01, 0x2a, 0x01, // type 21 (CRA)
	}
	if IsIndependentKeyframeAnnexB(h265CRA, astiav.CodecIDHevc) {
		t.Fatal("expected h265 CRA to be non-independent keyframe")
	}
}

func TestIsBoundaryStartPacketMatrix(t *testing.T) {
	h264IDR := []byte{
		0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	}
	h264NonIDR := []byte{
		0x00, 0x00, 0x01, 0x61, 0x88, 0x84,
	}
	h265IDR := []byte{
		0x00, 0x00, 0x01, 0x26, 0x01, // type 19
	}
	h265CRA := []byte{
		0x00, 0x00, 0x01, 0x2a, 0x01, // type 21
	}

	if !IsBoundaryStartPacket(h264IDR, astiav.CodecIDH264, false) {
		t.Fatal("expected h264 IDR to be boundary start")
	}
	if IsBoundaryStartPacket(h264NonIDR, astiav.CodecIDH264, true) {
		t.Fatal("container key flag must not override h264 non-independent payload")
	}
	if !IsBoundaryStartPacket(h265IDR, astiav.CodecIDHevc, false) {
		t.Fatal("expected h265 IDR to be boundary start")
	}
	if IsBoundaryStartPacket(h265CRA, astiav.CodecIDHevc, true) {
		t.Fatal("container key flag must not override h265 CRA payload")
	}
	if !IsBoundaryStartPacket(nil, astiav.CodecIDMpeg2Video, true) {
		t.Fatal("non-h26x codecs may use container key flag as fallback")
	}
}

func TestGetRtpTimestamp(t *testing.T) {
	got := GetRtpTimestamp(90000, astiav.NewRational(1, 90000))
	if got != 90000 {
		t.Fatalf("expected rtp ts 90000, got %d", got)
	}
}

func TestParseH264Extra(t *testing.T) {
	sps := []byte{0x67, 0x42, 0x00, 0x1E}
	pps := []byte{0x68, 0xCE, 0x06, 0xE2}
	avcc := []byte{
		0x01, 0x64, 0x00, 0x1F, 0xFF, 0xE1,
		0x00, 0x04, 0x67, 0x42, 0x00, 0x1E,
		0x01, 0x00, 0x04, 0x68, 0xCE, 0x06, 0xE2,
	}

	gotSPS, gotPPS, err := ParseH264Extra(avcc)
	if err != nil {
		t.Fatalf("ParseH264Extra(avcc) failed: %v", err)
	}
	if !bytes.Equal(gotSPS, sps) {
		t.Fatalf("unexpected SPS: %x", gotSPS)
	}
	if !bytes.Equal(gotPPS, pps) {
		t.Fatalf("unexpected PPS: %x", gotPPS)
	}

	annexB := []byte{
		0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x1E,
		0x00, 0x00, 0x01, 0x68, 0xCE, 0x06, 0xE2,
	}
	gotSPS, gotPPS, err = ParseH264Extra(annexB)
	if err != nil {
		t.Fatalf("ParseH264Extra(annexb) failed: %v", err)
	}
	if !bytes.Equal(gotSPS, sps) || !bytes.Equal(gotPPS, pps) {
		t.Fatalf("unexpected annexb parse result sps=%x pps=%x", gotSPS, gotPPS)
	}

	if _, _, err := ParseH264Extra([]byte{0x00, 0x00, 0x01, 0x68}); err == nil {
		t.Fatal("expected error when SPS is missing")
	}
}

func TestParseADTSHeader(t *testing.T) {
	// AAC LC, 44.1kHz, stereo
	adts := []byte{0xFF, 0xF1, 0x50, 0x80, 0x00, 0xFF, 0xFC}
	sr, ch, ok := ParseADTSHeader(adts)
	if !ok {
		t.Fatal("expected valid ADTS header")
	}
	if sr != 44100 || ch != 2 {
		t.Fatalf("unexpected ADTS parse result sr=%d ch=%d", sr, ch)
	}

	if _, _, ok := ParseADTSHeader([]byte{0x00, 0x11, 0x22}); ok {
		t.Fatal("expected invalid ADTS header to fail")
	}

	if _, _, ok := ParseADTSHeader([]byte{0xFF, 0xFD, 0x4C, 0x80, 0x00, 0x1F, 0xFC}); ok {
		t.Fatal("expected ADTS header with invalid layer bits to fail")
	}

	if _, _, ok := ParseADTSHeader(append([]byte{0x00}, adts...)); ok {
		t.Fatal("expected ADTS header with leading junk to fail")
	}
}

func TestParseMPEGAudioHeader(t *testing.T) {
	// MPEG-1 Layer III, 44.1kHz, stereo
	hdr := []byte{0xFF, 0xFB, 0x90, 0x64}
	sr, ch, ok := ParseMPEGAudioHeader(hdr)
	if !ok {
		t.Fatal("expected valid MPEG audio header")
	}
	if sr != 44100 || ch != 2 {
		t.Fatalf("unexpected MPEG audio parse result sr=%d ch=%d", sr, ch)
	}

	if _, _, ok := ParseMPEGAudioHeader([]byte{0x00, 0x11, 0x22, 0x33}); ok {
		t.Fatal("expected invalid MPEG audio header to fail")
	}
}

func buildHEVCCExtra(vps, sps, pps []byte) []byte {
	out := make([]byte, 0, 64)
	header := make([]byte, 23)
	header[0] = 1
	header[21] = 0xFF // lengthSizeMinusOne=3
	header[22] = 3    // num arrays
	out = append(out, header...)
	addArray := func(nalType byte, nal []byte) {
		out = append(out, nalType&0x3F)
		out = append(out, 0x00, 0x01) // num NALs
		out = append(out, byte(len(nal)>>8), byte(len(nal)))
		out = append(out, nal...)
	}
	addArray(32, vps)
	addArray(33, sps)
	addArray(34, pps)
	return out
}

func TestParseH265Extra(t *testing.T) {
	vps := []byte{0x40, 0x01}
	sps := []byte{0x42, 0x01}
	pps := []byte{0x44, 0x01}

	hevcc := buildHEVCCExtra(vps, sps, pps)
	gotVPS, gotSPS, gotPPS, err := ParseH265Extra(hevcc)
	if err != nil {
		t.Fatalf("ParseH265Extra(hevcc) failed: %v", err)
	}
	if !bytes.Equal(gotVPS, vps) || !bytes.Equal(gotSPS, sps) || !bytes.Equal(gotPPS, pps) {
		t.Fatalf("unexpected HEVCC parse result vps=%x sps=%x pps=%x", gotVPS, gotSPS, gotPPS)
	}

	annexB := []byte{
		0x00, 0x00, 0x01, 0x40, 0x01, // vps type 32
		0x00, 0x00, 0x01, 0x42, 0x01, // sps type 33
		0x00, 0x00, 0x01, 0x44, 0x01, // pps type 34
	}
	gotVPS, gotSPS, gotPPS, err = ParseH265Extra(annexB)
	if err != nil {
		t.Fatalf("ParseH265Extra(annexb) failed: %v", err)
	}
	if !bytes.Equal(gotVPS, vps) || !bytes.Equal(gotSPS, sps) || !bytes.Equal(gotPPS, pps) {
		t.Fatalf("unexpected AnnexB parse result vps=%x sps=%x pps=%x", gotVPS, gotSPS, gotPPS)
	}

	if _, _, _, err := ParseH265Extra([]byte{0x00, 0x00, 0x01, 0x42, 0x01}); err == nil {
		t.Fatal("expected error when VPS/PPS are missing")
	}
}
