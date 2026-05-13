package utils

import (
	"crypto/rand"
	"errors"

	"github.com/asticode/go-astiav"
)

// generates a random 32-bit unsigned integer.
func RandUint32() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// returns the start offset after an Annex-B start code, or ok=false if not found at the beginning.
func annexBStartOffset(b []byte) (int, bool) {
	n := len(b)
	if n < 4 {
		return 0, false
	}
	// Annex-B start code must be at the beginning (allowing a few leading zeros).
	for i := 0; i < 4 && i+3 <= n; i++ {
		if b[i] != 0 {
			return 0, false
		}
		if i+3 <= n && b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
			return i + 3, true
		}
		if i+4 <= n && b[i] == 0 && b[i+1] == 0 && b[i+2] == 0 && b[i+3] == 1 {
			return i + 4, true
		}
	}
	return 0, false
}

// splits a byte slice containing Annex-B NALUs into individual units.
func SplitAnnexBNALUs(b []byte) [][]byte {
	n := len(b)
	if n == 0 {
		return nil
	}

	start, ok := annexBStartOffset(b)
	if !ok {
		return nil
	}

	var nalus [][]byte
	for pos := start; pos < n; {
		j := pos
	found:
		for j < n {
			if j+3 <= n && b[j] == 0 && b[j+1] == 0 && b[j+2] == 1 {
				if pos < j {
					nalus = append(nalus, b[pos:j])
				}
				pos = j + 3
				break found
			}
			if j+4 <= n && b[j] == 0 && b[j+1] == 0 && b[j+2] == 0 && b[j+3] == 1 {
				if pos < j {
					nalus = append(nalus, b[pos:j])
				}
				pos = j + 4
				break found
			}
			j++
		}
		if j >= n {
			if pos < n {
				nalus = append(nalus, b[pos:n])
			}
			break
		}
	}
	return nalus
}

// reports whether the buffer contains an Annex-B start code.
func HasAnnexBStartCode(b []byte) bool {
	_, ok := annexBStartOffset(b)
	return ok
}

// splits a byte slice containing length-prefixed NALUs (AVCC/HEVCC) into individual units.
func SplitLengthPrefixedNALUs(b []byte) [][]byte {
	n := len(b)
	if n < 2 {
		return nil
	}
	for _, size := range []int{4, 2, 1} {
		if n < size {
			continue
		}
		var nalus [][]byte
		i := 0
		ok := true
		for i+size <= n {
			l := 0
			for j := 0; j < size; j++ {
				l = (l << 8) | int(b[i+j])
			}
			i += size
			if l <= 0 || i+l > n {
				ok = false
				break
			}
			nalus = append(nalus, b[i:i+l])
			i += l
		}
		if ok && len(nalus) > 0 {
			return nalus
		}
	}
	return nil
}

// splits a byte slice containing length-prefixed NALUs (AVCC/HEVCC) with known length size.
func SplitLengthPrefixedNALUsWithSize(b []byte, size int) [][]byte {
	n := len(b)
	if n < size || size < 1 || size > 4 {
		return nil
	}
	var nalus [][]byte
	i := 0
	for i+size <= n {
		l := 0
		for j := 0; j < size; j++ {
			l = (l << 8) | int(b[i+j])
		}
		i += size
		if l <= 0 || i+l > n {
			return nil
		}
		nalus = append(nalus, b[i:i+l])
		i += l
	}
	if len(nalus) == 0 {
		return nil
	}
	return nalus
}

// splits Annex-B or length-prefixed NALUs into individual units.
func SplitNALUs(b []byte) [][]byte {
	if HasAnnexBStartCode(b) {
		if nalus := SplitAnnexBNALUs(b); len(nalus) > 0 {
			return nalus
		}
	}
	if nalus := SplitLengthPrefixedNALUs(b); len(nalus) > 0 {
		return nalus
	}
	return nil
}

// splits NALUs using an explicit length size when provided (1..4), or Annex-B if present.
func SplitNALUsWithSize(b []byte, lengthSize int) [][]byte {
	if lengthSize >= 1 && lengthSize <= 4 {
		if nalus := SplitLengthPrefixedNALUsWithSize(b, lengthSize); len(nalus) > 0 {
			return nalus
		}
	}
	if HasAnnexBStartCode(b) {
		if nalus := SplitAnnexBNALUs(b); len(nalus) > 0 {
			return nalus
		}
	}
	return SplitLengthPrefixedNALUs(b)
}

func isAnnexBForCodec(b []byte, codecID astiav.CodecID) bool {
	start, ok := annexBStartOffset(b)
	if !ok || start >= len(b) {
		return false
	}
	h := b[start]
	if h&0x80 != 0 {
		return false
	}
	switch codecID {
	case astiav.CodecIDH264:
		typ := h & 0x1F
		return typ > 0 && typ < 24
	case astiav.CodecIDHevc:
		typ := (h >> 1) & 0x3F
		return typ < 64
	default:
		return HasAnnexBStartCode(b)
	}
}

func isValidNALUHeader(n []byte, codecID astiav.CodecID) bool {
	if len(n) == 0 {
		return false
	}
	if n[0]&0x80 != 0 {
		return false
	}
	switch codecID {
	case astiav.CodecIDH264:
		typ := n[0] & 0x1F
		return typ > 0 && typ < 24
	case astiav.CodecIDHevc:
		typ := (n[0] >> 1) & 0x3F
		return typ < 64
	default:
		return true
	}
}

func nalusValidForCodec(nalus [][]byte, codecID astiav.CodecID) bool {
	if len(nalus) == 0 {
		return false
	}
	for _, n := range nalus {
		if !isValidNALUHeader(n, codecID) {
			return false
		}
	}
	return true
}

func splitLengthPrefixedNALUsWithCandidateSizes(b []byte, sizes []int, codecID astiav.CodecID) [][]byte {
	for _, size := range sizes {
		if size < 1 || size > 4 {
			continue
		}
		if nalus := SplitLengthPrefixedNALUsWithSize(b, size); nalusValidForCodec(nalus, codecID) {
			return nalus
		}
	}
	return nil
}

// splits NALUs using codec-aware detection between Annex-B and length-prefixed.
func SplitNALUsForCodec(b []byte, lengthSize int, codecID astiav.CodecID) [][]byte {
	if isAnnexBForCodec(b, codecID) {
		if nalus := SplitAnnexBNALUs(b); nalusValidForCodec(nalus, codecID) {
			return nalus
		}
	}
	if lengthSize >= 1 && lengthSize <= 4 {
		if nalus := SplitLengthPrefixedNALUsWithSize(b, lengthSize); nalusValidForCodec(nalus, codecID) {
			return nalus
		}
	}

	// For AVC/HEVC with unknown length size, probing 1-byte lengths is unsafe:
	// raw single NAL units often start with small values and can be falsely split.
	switch codecID {
	case astiav.CodecIDH264, astiav.CodecIDHevc:
		if nalus := splitLengthPrefixedNALUsWithCandidateSizes(b, []int{4, 2}, codecID); len(nalus) > 0 {
			return nalus
		}
	default:
		if nalus := SplitLengthPrefixedNALUs(b); nalusValidForCodec(nalus, codecID) {
			return nalus
		}
	}

	// RTP depacketizers can provide a single raw NALU without Annex-B/length prefix.
	// Treat it as one unit instead of dropping a valid packet.
	if isValidNALUHeader(b, codecID) {
		return [][]byte{b}
	}
	return nil
}

// H264LengthSize returns lengthSizeMinusOne+1 from AVCC extradata, or 0.
func H264LengthSize(extra []byte) int {
	if len(extra) < 6 || extra[0] != 1 {
		return 0
	}
	size := int(extra[4]&0x03) + 1
	if size < 1 || size > 4 {
		return 0
	}
	return size
}

// H265LengthSize returns lengthSizeMinusOne+1 from HEVCC extradata, or 0.
func H265LengthSize(extra []byte) int {
	if len(extra) < 23 || extra[0] != 1 {
		return 0
	}
	size := int(extra[21]&0x03) + 1
	if size < 1 || size > 4 {
		return 0
	}
	return size
}

// returns true if the bitstream contains a random-access frame.
func IsKeyframeAnnexB(data []byte, codecID astiav.CodecID) bool {
	if len(data) == 0 {
		return false
	}
	nalus := SplitNALUsForCodec(data, 0, codecID)
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		switch codecID {
		case astiav.CodecIDH264:
			if n[0]&0x1F == 5 {
				return true
			}
		case astiav.CodecIDHevc:
			typ := (n[0] >> 1) & 0x3F
			// HEVC IRAP (random access) pictures:
			// BLA_W_LP(16), BLA_W_RADL(17), BLA_N_LP(18),
			// IDR_W_RADL(19), IDR_N_LP(20), CRA_NUT(21),
			// RSV_IRAP_VCL22(22), RSV_IRAP_VCL23(23).
			if typ >= 16 && typ <= 23 {
				return true
			}
		}
	}
	return false
}

// IsIndependentKeyframeAnnexB returns true when the bitstream carries a
// decoder-safe random-access picture for starting a new decode chain.
// For HEVC this excludes CRA/RSV IRAP to avoid opening a new chain on frames
// that can still reference pictures from the previous GOP.
func IsIndependentKeyframeAnnexB(data []byte, codecID astiav.CodecID) bool {
	if len(data) == 0 {
		return false
	}
	nalus := SplitNALUsForCodec(data, 0, codecID)
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		switch codecID {
		case astiav.CodecIDH264:
			if n[0]&0x1F == 5 {
				return true
			}
		case astiav.CodecIDHevc:
			typ := (n[0] >> 1) & 0x3F
			// BLA_W_LP(16), BLA_W_RADL(17), BLA_N_LP(18),
			// IDR_W_RADL(19), IDR_N_LP(20).
			if typ >= 16 && typ <= 20 {
				return true
			}
		default:
			return IsKeyframeAnnexB(data, codecID)
		}
	}
	return false
}

// IsBoundaryStartPacket reports whether a packet can start a new decode chain
// at ingest/hls boundaries.
func IsBoundaryStartPacket(data []byte, codecID astiav.CodecID, containerKey bool) bool {
	switch codecID {
	case astiav.CodecIDH264, astiav.CodecIDHevc:
		return IsIndependentKeyframeAnnexB(data, codecID)
	default:
		return IsKeyframeAnnexB(data, codecID) || containerKey
	}
}

// calculates the RTP timestamp from PTS and timebase.
func GetRtpTimestamp(pts int64, tb astiav.Rational) uint32 {
	num := int64(tb.Num())
	den := int64(tb.Den())
	if den == 0 {
		den = 1
	}
	v := pts * 90000 * num / den
	return uint32(v & 0xffffffff)
}

// extracts SPS and PPS from H264 extradata (AVCC or Annex-B).
func ParseH264Extra(extra []byte) (sps, pps []byte, err error) {
	if len(extra) < 4 {
		return nil, nil, errors.New("extradata too short")
	}
	if extra[0] == 1 {
		if len(extra) < 8 {
			return nil, nil, errors.New("invalid H264 AVCC extradata")
		}
		// AVCDecoderConfigurationRecord layout:
		// [0]=version [1]=profile [2]=compat [3]=level [4]=lengthSizeMinusOne [5]=numOfSPS
		// then SPS arrays start at byte 6.
		pos := 5
		if pos >= len(extra) {
			return nil, nil, errors.New("invalid H264 AVCC extradata")
		}
		numSPS := int(extra[pos] & 0x1F)
		pos++
		for i := 0; i < numSPS; i++ {
			if pos+2 > len(extra) {
				return nil, nil, errors.New("truncated SPS in H264 extradata")
			}
			spsLen := int(extra[pos])<<8 | int(extra[pos+1])
			pos += 2
			if pos+spsLen > len(extra) {
				return nil, nil, errors.New("truncated SPS data in H264 extradata")
			}
			sps = extra[pos : pos+spsLen]
			pos += spsLen
		}
		if len(sps) == 0 {
			return nil, nil, errors.New("no SPS found in H264 extradata")
		}
		if pos >= len(extra) {
			return sps, nil, nil
		}
		numPPS := int(extra[pos])
		pos++
		for i := 0; i < numPPS; i++ {
			if pos+2 > len(extra) {
				return sps, nil, nil
			}
			ppsLen := int(extra[pos])<<8 | int(extra[pos+1])
			pos += 2
			if pos+ppsLen > len(extra) {
				return sps, nil, nil
			}
			pps = extra[pos : pos+ppsLen]
			pos += ppsLen
		}
		return sps, pps, nil
	}

	nalus := SplitAnnexBNALUs(extra)
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		typ := n[0] & 0x1F
		if typ == 7 && len(sps) == 0 {
			sps = n
		} else if typ == 8 && len(pps) == 0 {
			pps = n
		}
	}
	if len(sps) == 0 {
		return nil, nil, errors.New("no SPS found in H264 extradata")
	}
	return sps, pps, nil
}

var aacSampleRates = []int{
	96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050,
	16000, 12000, 11025, 8000, 7350,
}

var mpeg1SampleRates = []int{44100, 48000, 32000}
var mpeg2SampleRates = []int{22050, 24000, 16000}
var mpeg25SampleRates = []int{11025, 12000, 8000}

// ParseADTSHeader extracts sample rate and channel count from an ADTS header.
func ParseADTSHeader(data []byte) (sampleRate int, channels int, ok bool) {
	n := len(data)
	if n < 7 {
		return 0, 0, false
	}
	if data[0] != 0xFF || (data[1]&0xF0) != 0xF0 {
		return 0, 0, false
	}
	if data[1]&0x06 != 0 {
		return 0, 0, false
	}
	sfIdx := (data[2] & 0x3C) >> 2
	if int(sfIdx) >= len(aacSampleRates) {
		return 0, 0, false
	}
	ch := int(((data[2] & 0x1) << 2) | ((data[3] & 0xC0) >> 6))
	if ch <= 0 {
		return 0, 0, false
	}
	frameLen := int(data[3]&0x03)<<11 | int(data[4])<<3 | int(data[5]&0xE0)>>5
	if frameLen < 7 || frameLen > n {
		return 0, 0, false
	}
	sr := aacSampleRates[sfIdx]
	if sr <= 0 {
		return 0, 0, false
	}
	return sr, ch, true
}

// ParseMPEGAudioHeader extracts sample rate and channel count from an MPEG audio frame header (MP2/MP3).
func ParseMPEGAudioHeader(data []byte) (sampleRate int, channels int, ok bool) {
	n := len(data)
	if n < 4 {
		return 0, 0, false
	}
	maxScan := n
	if maxScan > 64 {
		maxScan = 64
	}
	for i := 0; i+4 <= maxScan; i++ {
		if data[i] != 0xFF || (data[i+1]&0xE0) != 0xE0 {
			continue
		}
		versionID := (data[i+1] >> 3) & 0x03
		layer := (data[i+1] >> 1) & 0x03
		if versionID == 0x01 || layer == 0x00 {
			continue
		}
		srIdx := (data[i+2] >> 2) & 0x03
		if srIdx == 0x03 {
			continue
		}
		var sr int
		switch versionID {
		case 0x03: // MPEG-1
			sr = mpeg1SampleRates[srIdx]
		case 0x02: // MPEG-2
			sr = mpeg2SampleRates[srIdx]
		case 0x00: // MPEG-2.5
			sr = mpeg25SampleRates[srIdx]
		default:
			continue
		}
		mode := (data[i+3] >> 6) & 0x03
		ch := 2
		if mode == 0x03 {
			ch = 1
		}
		if sr > 0 {
			return sr, ch, true
		}
	}
	return 0, 0, false
}

// extracts VPS, SPS, and PPS from H265 extradata (HEVCC or Annex-B).
func ParseH265Extra(extra []byte) (vps, sps, pps []byte, err error) {
	if len(extra) < 4 {
		return nil, nil, nil, errors.New("extradata too short")
	}
	if extra[0] == 1 {
		if len(extra) < 23 {
			return nil, nil, nil, errors.New("invalid H265 HEVCC extradata")
		}
		pos := 22
		if pos >= len(extra) {
			return nil, nil, nil, errors.New("invalid H265 HEVCC extradata")
		}
		numArrays := int(extra[pos])
		pos++
		for i := 0; i < numArrays; i++ {
			if pos+3 > len(extra) {
				break
			}
			nalType := extra[pos] & 0x3F
			pos++
			if pos+2 > len(extra) {
				break
			}
			numNAL := int(extra[pos])<<8 | int(extra[pos+1])
			pos += 2
			for j := 0; j < numNAL; j++ {
				if pos+2 > len(extra) {
					break
				}
				nalLen := int(extra[pos])<<8 | int(extra[pos+1])
				pos += 2
				if pos+nalLen > len(extra) {
					break
				}
				nal := extra[pos : pos+nalLen]
				pos += nalLen
				switch nalType {
				case 32:
					if len(vps) == 0 {
						vps = nal
					}
				case 33:
					if len(sps) == 0 {
						sps = nal
					}
				case 34:
					if len(pps) == 0 {
						pps = nal
					}
				}
			}
		}
		if len(vps) == 0 || len(sps) == 0 || len(pps) == 0 {
			return nil, nil, nil, errors.New("missing VPS/SPS/PPS in H265 extradata")
		}
		return vps, sps, pps, nil
	}

	nalus := SplitAnnexBNALUs(extra)
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		typ := (n[0] >> 1) & 0x3F
		if typ == 32 && len(vps) == 0 {
			vps = n
		} else if typ == 33 && len(sps) == 0 {
			sps = n
		} else if typ == 34 && len(pps) == 0 {
			pps = n
		}
	}
	if len(vps) == 0 || len(sps) == 0 || len(pps) == 0 {
		return nil, nil, nil, errors.New("missing VPS/SPS/PPS in H265 extradata")
	}
	return vps, sps, pps, nil
}
