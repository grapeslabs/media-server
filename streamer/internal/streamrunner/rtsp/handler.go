package rtsp

import (
	"bytes"
	"math"
	"videostream/internal/logging"
	"videostream/internal/rtputil"
	"videostream/internal/streamstate"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/pion/rtp"
)

// Runtime exposes the minimal StreamRunner surface required by RTSP handling.
type Runtime interface {
	StreamUID() string
	PrimaryStream() *gortsplib.ServerStream
	TranscodeStream() *gortsplib.ServerStream
	LockPrimaryStream()
	UnlockPrimaryStream()
	LockTranscodeStream()
	UnlockTranscodeStream()
}

type Handler struct {
	IsTranscode bool
}

func safeTimeBase(tb astiav.Rational) (num int64, den int64) {
	num = int64(tb.Num())
	den = int64(tb.Den())
	if num <= 0 || den <= 0 {
		return 1, 90000
	}
	return num, den
}

func estimateVideoFPS(s *streamstate.StreamState) float64 {
	if s == nil || s.InputStream == nil {
		return 0
	}
	fr := s.InputStream.AvgFrameRate()
	if fr.Den() != 0 {
		fps := float64(fr.Num()) / float64(fr.Den())
		if fps > 1 && fps <= 240 {
			return fps
		}
	}
	rfr := s.InputStream.RFrameRate()
	if rfr.Den() != 0 {
		fps := float64(rfr.Num()) / float64(rfr.Den())
		if fps > 1 && fps <= 240 {
			return fps
		}
	}
	return 0
}

func expectedInputTimestampDelta(s *streamstate.StreamState, packetType astiav.MediaType, num, den int64) int64 {
	if num <= 0 || den <= 0 {
		return 1
	}
	if packetType == astiav.MediaTypeVideo {
		fps := estimateVideoFPS(s)
		if fps <= 0 {
			fps = 25
		}
		unitsPerSecond := float64(den) / float64(num)
		delta := int64(math.Round(unitsPerSecond / fps))
		if delta < 1 {
			return 1
		}
		return delta
	}
	if s != nil && s.InputStream != nil && s.InputStream.CodecParameters() != nil {
		cp := s.InputStream.CodecParameters()
		sr := cp.SampleRate()
		frameSize := cp.FrameSize()
		if sr > 0 && frameSize > 0 {
			delta := int64(math.Round((float64(den) * float64(frameSize)) / (float64(num) * float64(sr))))
			if delta > 0 {
				return delta
			}
		}
	}
	return 1
}

func expectedRTPTimestampDelta(s *streamstate.StreamState, packetType astiav.MediaType, clock int64) int64 {
	if clock <= 0 {
		return 1
	}
	if packetType == astiav.MediaTypeVideo {
		fps := estimateVideoFPS(s)
		if fps <= 0 {
			fps = 25
		}
		delta := int64(math.Round(float64(clock) / fps))
		if delta < 1 {
			return 1
		}
		return delta
	}
	if s != nil && s.InputStream != nil && s.InputStream.CodecParameters() != nil {
		cp := s.InputStream.CodecParameters()
		sr := cp.SampleRate()
		frameSize := cp.FrameSize()
		if sr > 0 && frameSize > 0 {
			delta := int64(math.Round((float64(clock) * float64(frameSize)) / float64(sr)))
			if delta > 0 {
				return delta
			}
		}
	}
	return 1
}

func normalizeRTSPRtpTimestamp(s *streamstate.StreamState, raw int64, minDelta int64) int64 {
	if s == nil {
		return raw
	}
	if minDelta < 1 {
		minDelta = 1
	}
	if raw < 0 {
		raw = 0
	}
	if !s.HasLastRTSPRtpTs {
		s.LastRTSPRtpTs = raw
		s.HasLastRTSPRtpTs = true
		return raw
	}

	// Keep RTP timestamp progression strictly monotonic to avoid downstream
	// DTS equality/regression chains in long-running proxy sessions.
	if raw <= s.LastRTSPRtpTs {
		raw = s.LastRTSPRtpTs + minDelta
	}
	s.LastRTSPRtpTs = raw
	return raw
}

// HandlePacket encodes and sends media packets to RTSP clients.
func (h *Handler) HandlePacket(pkt *astiav.Packet, s *streamstate.StreamState, r Runtime) {
	if r == nil {
		return
	}

	var gstream *gortsplib.ServerStream
	var encoder interface{}
	var clockRate int64
	var descMedia *description.Media
	useTranscode := h != nil && h.IsTranscode

	if useTranscode {
		encoder = s.TranscodeRTPEncoder
		clockRate = s.TranscodeClockRate
		descMedia = s.TranscodeDescMedia
	} else {
		encoder = s.RTPEncoder
		clockRate = s.ClockRate
		descMedia = s.DescMedia
	}

	if encoder == nil || descMedia == nil {
		return
	}

	packetType := s.CachedMediaType
	if (descMedia.Type == description.MediaTypeVideo && packetType == astiav.MediaTypeAudio) ||
		(descMedia.Type == description.MediaTypeAudio && packetType == astiav.MediaTypeVideo) {
		return
	}

	if pkt.Flags().Has(astiav.PacketFlagCorrupt) {
		if packetType == astiav.MediaTypeVideo {
			s.SetIngestNotReady("corrupt_video_packet")
		}
		return
	}

	if pkt.Data() == nil || len(pkt.Data()) == 0 {
		return
	}

	isKey := false
	var codecID astiav.CodecID
	if packetType == astiav.MediaTypeVideo {
		codecID = s.EffectiveCodecID()
		updateRTSPParamSets(s, codecID, pkt.Data())
		isKey = isVideoBoundaryPacket(pkt, codecID)
	}

	if packetType == astiav.MediaTypeVideo && !s.IsIngestReady() {
		return
	}

	tsBase := pkt.Pts()
	if packetType == astiav.MediaTypeVideo {
		if dts := pkt.Dts(); dts >= 0 {
			tsBase = dts
		}
	} else if tsBase < 0 {
		tsBase = pkt.Dts()
	}
	tb := s.CachedTimeBase
	num, den := safeTimeBase(tb)
	minInputDelta := expectedInputTimestampDelta(s, packetType, num, den)
	if minInputDelta < 1 {
		minInputDelta = 1
	}

	// Keep input timestamp base strictly monotonic even when demuxed packets
	// temporarily come without PTS/DTS.
	if tsBase < 0 {
		if s.LastPts >= 0 {
			tsBase = s.LastPts + minInputDelta
		} else {
			tsBase = 0
		}
	} else if s.LastPts >= 0 && tsBase <= s.LastPts {
		tsBase = s.LastPts + minInputDelta
	}
	s.LastPts = tsBase

	clock := int64(90000)
	if packetType == astiav.MediaTypeAudio {
		if sr := int64(s.InputStream.CodecParameters().SampleRate()); sr > 0 {
			clock = sr
		} else if clockRate > 0 {
			clock = clockRate
		} else {
			clock = 8000
		}
	}
	rtpTsRaw := tsBase * clock * num / den
	rtpMinDelta := expectedRTPTimestampDelta(s, packetType, clock)
	rtpTsRaw = normalizeRTSPRtpTimestamp(s, rtpTsRaw, rtpMinDelta)
	rtpTs := uint32(rtpTsRaw & 0xffffffff)
	data := pkt.Data()

	var pkts []*rtp.Packet
	var err error
	if packetType == astiav.MediaTypeVideo {
		nalus := utils.SplitNALUsForCodec(data, s.NALULengthSize, codecID)
		if len(nalus) == 0 {
			return
		}
		readyInitNALUs := hasCompleteRTSPInitNALUs(s, codecID)
		hasInBandParamSets := nalusHaveParamSets(nalus, codecID)
		// Do not start/continue proxy video output without a complete decoder
		// initialization set for AVC/HEVC.
		if (codecID == astiav.CodecIDH264 || codecID == astiav.CodecIDHevc) && !readyInitNALUs {
			return
		}
		if isKey && readyInitNALUs && !s.SentInitNALUs && !hasInBandParamSets {
			combined := make([][]byte, 0, len(s.InitNALUs)+len(nalus))
			combined = append(combined, s.InitNALUs...)
			combined = append(combined, nalus...)
			pkts, err = rtputil.EncodeRTPPacketsFromNALUs(combined, rtpTs, encoder)
		} else {
			pkts, err = rtputil.EncodeRTPPacketsFromNALUs(nalus, rtpTs, encoder)
		}
	} else {
		pkts, err = rtputil.EncodeRTPPackets(data, rtpTs, encoder)
	}
	if err != nil {
		return
	}
	if len(pkts) == 0 {
		return
	}
	if packetType == astiav.MediaTypeVideo && isKey && !s.SentInitNALUs {
		// Mark init-NALs as sent only after successful encoding.
		// This prevents permanently suppressing init-NAL delivery if the encode step fails.
		s.SentInitNALUs = true
	}

	if useTranscode {
		r.LockTranscodeStream()
		defer r.UnlockTranscodeStream()
		gstream = r.TranscodeStream()
	} else {
		r.LockPrimaryStream()
		defer r.UnlockPrimaryStream()
		gstream = r.PrimaryStream()
	}

	if gstream == nil {
		return
	}

	for _, p := range pkts {
		if p == nil {
			continue
		}
		p.Header.Timestamp = rtpTs
		if err := gstream.WritePacketRTP(descMedia, p); err != nil {
			if rtputil.IsNetErrorTemporary(err) {
				// Temporary per-session failures are handled by RTSP server callbacks.
				return
			}
			uid := r.StreamUID()
			if h != nil && h.IsTranscode {
				logging.Errorf("RTSP: write failed (uid:%s transcode err:%v)", uid, err)
			} else {
				logging.Errorf("RTSP: write failed (uid:%s err:%v)", uid, err)
			}
			return
		}
	}
}

func (h *Handler) Flush(r Runtime) {}

func isVideoBoundaryPacket(pkt *astiav.Packet, codecID astiav.CodecID) bool {
	if pkt == nil {
		return false
	}
	return utils.IsBoundaryStartPacket(pkt.Data(), codecID, pkt.Flags()&1 != 0)
}

func nalusHaveParamSets(nalus [][]byte, codecID astiav.CodecID) bool {
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		switch codecID {
		case astiav.CodecIDH264:
			typ := n[0] & 0x1F
			if typ == 7 || typ == 8 {
				return true
			}
		case astiav.CodecIDHevc:
			typ := (n[0] >> 1) & 0x3F
			if typ == 32 || typ == 33 || typ == 34 {
				return true
			}
		}
	}
	return false
}

func hasCompleteRTSPInitNALUs(s *streamstate.StreamState, codecID astiav.CodecID) bool {
	if s == nil || len(s.InitNALUs) == 0 {
		return false
	}
	required := streamstate.RequiredVideoParamSets(codecID)
	if required == 0 {
		return true
	}
	return s.HasCompleteVideoParamSets(codecID)
}

func rearmRTSPInitNALUsIfComplete(s *streamstate.StreamState, codecID astiav.CodecID) {
	if s == nil {
		return
	}
	if len(s.InitNALUs) == 0 {
		s.SentInitNALUs = true
		return
	}
	if hasCompleteRTSPInitNALUs(s, codecID) {
		s.SentInitNALUs = false
	}
}

func updateRTSPParamSets(s *streamstate.StreamState, codecID astiav.CodecID, data []byte) {
	if s == nil {
		return
	}
	required := streamstate.RequiredVideoParamSets(codecID)
	if s.RequiredVideoParamSets != required {
		s.ResetVideoParamSetState(codecID)
	}
	if required == 0 {
		return
	}
	if len(s.InitNALUs) > 0 {
		s.MarkObservedVideoParamSetsFromNALUs(codecID, s.InitNALUs)
	}

	var extra []byte
	if s.UseTranscode {
		extra = s.TranscodeExtraData
	} else if s.InputStream != nil && s.InputStream.CodecParameters() != nil {
		extra = s.InputStream.CodecParameters().ExtraData()
	}
	if len(extra) > 0 {
		switch codecID {
		case astiav.CodecIDH264:
			if s.NALULengthSize == 0 {
				s.NALULengthSize = utils.H264LengthSize(extra)
			}
			sps, pps, err := utils.ParseH264Extra(extra)
			if err == nil && len(sps) > 0 {
				s.MarkObservedVideoParamSetsFromNALUs(codecID, buildParamSets(codecID, nil, sps, pps))
			}
			if len(s.InitNALUs) == 0 {
				if err == nil && len(sps) > 0 {
					s.InitNALUs = buildParamSets(codecID, nil, sps, pps)
					rearmRTSPInitNALUsIfComplete(s, codecID)
				}
			}
		case astiav.CodecIDHevc:
			if s.NALULengthSize == 0 {
				s.NALULengthSize = utils.H265LengthSize(extra)
			}
			vps, sps, pps, err := utils.ParseH265Extra(extra)
			if err == nil {
				s.MarkObservedVideoParamSetsFromNALUs(codecID, buildParamSets(codecID, vps, sps, pps))
			}
			if len(s.InitNALUs) == 0 {
				if err == nil && len(sps) > 0 {
					s.InitNALUs = buildParamSets(codecID, vps, sps, pps)
					rearmRTSPInitNALUsIfComplete(s, codecID)
				}
			}
		}
	}

	if len(data) == 0 {
		return
	}
	if (codecID == astiav.CodecIDH264 || codecID == astiav.CodecIDHevc) &&
		!utils.HasAnnexBStartCode(data) &&
		!(s.NALULengthSize >= 1 && s.NALULengthSize <= 4) {
		// Packet payload format is unknown (neither Annex-B nor known length-prefixed).
		// Skip in-band param-set extraction to avoid poisoning cached VPS/SPS/PPS.
		return
	}

	nalus := utils.SplitNALUsForCodec(data, s.NALULengthSize, codecID)
	s.MarkObservedVideoParamSetsFromNALUs(codecID, nalus)

	var foundVPS, foundSPS, foundPPS []byte
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		switch codecID {
		case astiav.CodecIDH264:
			typ := n[0] & 0x1F
			if typ == 7 {
				foundSPS = append([]byte(nil), n...)
			} else if typ == 8 {
				foundPPS = append([]byte(nil), n...)
			}
		case astiav.CodecIDHevc:
			typ := (n[0] >> 1) & 0x3F
			if typ == 32 {
				foundVPS = append([]byte(nil), n...)
			} else if typ == 33 {
				foundSPS = append([]byte(nil), n...)
			} else if typ == 34 {
				foundPPS = append([]byte(nil), n...)
			}
		}
	}

	if foundVPS == nil && foundSPS == nil && foundPPS == nil {
		return
	}

	curVPS, curSPS, curPPS := splitParamSets(codecID, s.InitNALUs)
	if foundVPS != nil {
		curVPS = foundVPS
	}
	if foundSPS != nil {
		curSPS = foundSPS
	}
	if foundPPS != nil {
		curPPS = foundPPS
	}

	next := buildParamSets(codecID, curVPS, curSPS, curPPS)
	if !equalNALUs(s.InitNALUs, next) {
		s.InitNALUs = next
		rearmRTSPInitNALUsIfComplete(s, codecID)
	}
}

func splitParamSets(codecID astiav.CodecID, nalus [][]byte) ([]byte, []byte, []byte) {
	var vps, sps, pps []byte
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		switch codecID {
		case astiav.CodecIDH264:
			typ := n[0] & 0x1F
			if typ == 7 && sps == nil {
				sps = n
			} else if typ == 8 && pps == nil {
				pps = n
			}
		case astiav.CodecIDHevc:
			typ := (n[0] >> 1) & 0x3F
			if typ == 32 && vps == nil {
				vps = n
			} else if typ == 33 && sps == nil {
				sps = n
			} else if typ == 34 && pps == nil {
				pps = n
			}
		}
	}
	return vps, sps, pps
}

func buildParamSets(codecID astiav.CodecID, vps, sps, pps []byte) [][]byte {
	if codecID == astiav.CodecIDHevc {
		var out [][]byte
		if len(vps) > 0 {
			out = append(out, vps)
		}
		if len(sps) > 0 {
			out = append(out, sps)
		}
		if len(pps) > 0 {
			out = append(out, pps)
		}
		return out
	}
	var out [][]byte
	if len(sps) > 0 {
		out = append(out, sps)
	}
	if len(pps) > 0 {
		out = append(out, pps)
	}
	return out
}

func equalNALUs(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func prependAnnexBNALUs(nalus [][]byte, data []byte) []byte {
	if len(nalus) == 0 {
		return data
	}
	out := make([]byte, 0, len(data)+len(nalus)*6)
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		out = append(out, 0, 0, 0, 1)
		out = append(out, n...)
	}
	out = append(out, data...)
	return out
}
