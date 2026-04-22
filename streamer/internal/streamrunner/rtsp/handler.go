package rtsp

import (
	"bytes"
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

	if pkt.Data() == nil || len(pkt.Data()) == 0 {
		return
	}

	isKey := false
	var codecID astiav.CodecID
	if packetType == astiav.MediaTypeVideo {
		codecID = s.EffectiveCodecID()
		updateRTSPParamSets(s, codecID, pkt.Data())
		if utils.IsKeyframeAnnexB(pkt.Data(), codecID) || pkt.Flags()&1 != 0 {
			isKey = true
		}
	}

	if packetType == astiav.MediaTypeVideo && !s.SeenKeyFrame {
		if isKey {
			s.SeenKeyFrame = true
		} else {
			return
		}
	}

	pts := pkt.Pts()
	tb := s.CachedTimeBase
	num, den := safeTimeBase(tb)

	if pts <= s.LastPts || pts < 0 {
		inc := int64(1)
		if packetType == astiav.MediaTypeVideo {
			fr := s.InputStream.AvgFrameRate()
			fps := 0.0
			if fr.Den() != 0 {
				fps = float64(fr.Num()) / float64(fr.Den())
			}
			if fps > 999 || fps <= 0 {
				fps = 30
			}
			inc = den / num / int64(fps)
			if inc == 0 {
				inc = 1
			}
		} else {
			sr := int64(s.InputStream.CodecParameters().SampleRate())
			if sr == 0 {
				sr = 8000
			}
			frameSize := int64(s.InputStream.CodecParameters().FrameSize())
			if frameSize > 0 {
				inc = den * frameSize / num / sr
			} else {
				inc = den / num / 30
			}
			if inc == 0 {
				inc = 1
			}
		}
		pts = s.LastPts + inc
		pkt.SetPts(pts)
		pkt.SetDts(pts)
	}
	s.LastPts = pts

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
	rtpTs := uint32((pts * clock * num / den) & 0xffffffff)
	data := pkt.Data()

	var pkts []*rtp.Packet
	var err error
	if packetType == astiav.MediaTypeVideo {
		nalus := utils.SplitNALUsForCodec(data, s.NALULengthSize, codecID)
		if len(nalus) == 0 {
			return
		}
		if isKey && len(s.InitNALUs) > 0 && !s.SentInitNALUs && !nalusHaveParamSets(nalus, codecID) {
			combined := make([][]byte, 0, len(s.InitNALUs)+len(nalus))
			combined = append(combined, s.InitNALUs...)
			combined = append(combined, nalus...)
			pkts, err = rtputil.EncodeRTPPacketsFromNALUs(combined, rtpTs, encoder)
			s.SentInitNALUs = true
		} else {
			if isKey && len(s.InitNALUs) > 0 && !s.SentInitNALUs {
				s.SentInitNALUs = true
			}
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

func updateRTSPParamSets(s *streamstate.StreamState, codecID astiav.CodecID, data []byte) {
	if s == nil || len(data) == 0 {
		return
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
			if len(s.InitNALUs) == 0 {
				sps, pps, err := utils.ParseH264Extra(extra)
				if err == nil && len(sps) > 0 {
					s.InitNALUs = buildParamSets(codecID, nil, sps, pps)
					s.SentInitNALUs = false
				}
			}
		case astiav.CodecIDHevc:
			if s.NALULengthSize == 0 {
				s.NALULengthSize = utils.H265LengthSize(extra)
			}
			if len(s.InitNALUs) == 0 {
				vps, sps, pps, err := utils.ParseH265Extra(extra)
				if err == nil && len(sps) > 0 {
					s.InitNALUs = buildParamSets(codecID, vps, sps, pps)
					s.SentInitNALUs = false
				}
			}
		}
	}

	var foundVPS, foundSPS, foundPPS []byte
	for _, n := range utils.SplitNALUsForCodec(data, s.NALULengthSize, codecID) {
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
		s.SentInitNALUs = false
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
