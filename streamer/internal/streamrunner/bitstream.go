package streamrunner

import (
	"errors"
	"fmt"
	"videostream/internal/logging"
	"videostream/internal/rtputil"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/streamhls"
	runnerhls "videostream/internal/streamrunner/hls"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph265"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtplpcm"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpmpeg4audio"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpsimpleaudio"
)

type bitStreamFilterContext interface {
	SendPacket(*astiav.Packet) error
	ReceivePacket(*astiav.Packet) error
}

// filterBitStream applies bitstream filters to a packet and handles the output.
func filterBitStream(pkt *astiav.Packet, s *StreamState, segState *hlswriter.SegmentState, sc *config.StreamConfig, r *StreamRunner) error {
	if s.BSFCtx == nil {
		return nil
	}
	return filterBitStreamWithContext(s.BSFCtx, pkt, s, segState, r)
}

func videoPacketBaseTimestamp(pkt *astiav.Packet) int64 {
	if pkt == nil {
		return -1
	}
	if dts := pkt.Dts(); dts >= 0 {
		return dts
	}
	if pts := pkt.Pts(); pts >= 0 {
		return pts
	}
	return -1
}

func normalizeAUPayload(data []byte) []byte {
	if len(data) == 0 {
		return nil
	}
	out := make([]byte, 0, len(data)+4)
	if !utils.HasAnnexBStartCode(data) {
		out = append(out, 0x00, 0x00, 0x00, 0x01)
	}
	out = append(out, data...)
	return out
}

func appendAUPayload(dst []byte, src []byte) []byte {
	if len(src) == 0 {
		return dst
	}
	if len(dst) == 0 {
		return normalizeAUPayload(src)
	}
	if !utils.HasAnnexBStartCode(src) {
		dst = append(dst, 0x00, 0x00, 0x00, 0x01)
	}
	dst = append(dst, src...)
	return dst
}

func clearPendingVideoAU(s *StreamState) {
	if s == nil {
		return
	}
	s.PendingVideoAUReady = false
	s.PendingVideoAUPTS = 0
	s.PendingVideoAUDTS = 0
	s.PendingVideoAUBaseTS = 0
	s.PendingVideoAUDuration = 0
	s.PendingVideoAUFlags = 0
	s.PendingVideoAUData = nil
}

func startPendingVideoAU(s *StreamState, pkt *astiav.Packet, base int64) {
	if s == nil || pkt == nil {
		return
	}
	s.PendingVideoAUReady = true
	s.PendingVideoAUPTS = pkt.Pts()
	s.PendingVideoAUDTS = pkt.Dts()
	s.PendingVideoAUBaseTS = base
	s.PendingVideoAUDuration = pkt.Duration()
	s.PendingVideoAUFlags = pkt.Flags()
	s.PendingVideoAUData = normalizeAUPayload(pkt.Data())
}

func buildPendingVideoAUPacket(s *StreamState, streamIndex int) (*astiav.Packet, error) {
	if s == nil || !s.PendingVideoAUReady || len(s.PendingVideoAUData) == 0 {
		return nil, nil
	}
	out := astiav.AllocPacket()
	if out == nil {
		return nil, fmt.Errorf("alloc pending video AU packet failed")
	}
	if err := out.FromData(s.PendingVideoAUData); err != nil {
		out.Unref()
		out.Free()
		return nil, err
	}
	out.SetPts(s.PendingVideoAUPTS)
	out.SetDts(s.PendingVideoAUDTS)
	out.SetDuration(s.PendingVideoAUDuration)
	out.SetFlags(s.PendingVideoAUFlags)
	out.SetStreamIndex(streamIndex)
	return out, nil
}

func collectVideoAUPacketForDispatch(s *StreamState, pkt *astiav.Packet, streamIndex int) (*astiav.Packet, bool, error) {
	if s == nil || pkt == nil || s.CachedMediaType != astiav.MediaTypeVideo {
		return nil, false, nil
	}
	data := pkt.Data()
	if len(data) == 0 {
		return nil, true, nil
	}

	base := videoPacketBaseTimestamp(pkt)
	if base < 0 {
		if s.PendingVideoAUReady {
			out, err := buildPendingVideoAUPacket(s, streamIndex)
			if err != nil {
				return nil, false, err
			}
			clearPendingVideoAU(s)
			// Drop timestamp-unknown packet to avoid contaminating AU state
			// after flushing the last complete pending unit.
			return out, true, nil
		}
		// Cannot reliably group packets without timestamps.
		return nil, true, nil
	}
	isBoundaryStart := isIndependentBoundaryVideoPacket(pkt, s.EffectiveCodecID())
	if !s.PendingVideoAUReady {
		startPendingVideoAU(s, pkt, base)
		return nil, true, nil
	}
	if s.PendingVideoAUBaseTS < 0 {
		out, err := buildPendingVideoAUPacket(s, streamIndex)
		if err != nil {
			return nil, false, err
		}
		startPendingVideoAU(s, pkt, base)
		return out, true, nil
	}
	if isBoundaryStart {
		out, err := buildPendingVideoAUPacket(s, streamIndex)
		if err != nil {
			return nil, false, err
		}
		startPendingVideoAU(s, pkt, base)
		return out, true, nil
	}

	sameAU := base == s.PendingVideoAUBaseTS
	if sameAU {
		s.PendingVideoAUData = appendAUPayload(s.PendingVideoAUData, data)
		s.PendingVideoAUFlags |= pkt.Flags()
		return nil, true, nil
	}

	out, err := buildPendingVideoAUPacket(s, streamIndex)
	if err != nil {
		return nil, false, err
	}
	startPendingVideoAU(s, pkt, base)
	return out, true, nil
}

func dispatchFilteredPacket(pkt *astiav.Packet, s *StreamState, segState *hlswriter.SegmentState, r *StreamRunner) error {
	if pkt == nil || s == nil {
		return nil
	}

	streamIndex := pkt.StreamIndex()
	if s.InputStream != nil {
		streamIndex = s.InputStream.Index()
	}
	pkt.SetStreamIndex(streamIndex)

	if s.CachedMediaType == astiav.MediaTypeVideo {
		isBoundary := isIndependentBoundaryVideoPacket(pkt, s.EffectiveCodecID())
		s.AdvanceIngestReadinessOnVideoPacket(isBoundary)
	}

	if r != nil && len(r.Handlers) > 0 {
		if r.SC != nil && r.SC.EnableHLS {
			r.HandlerMu.Lock()
			if r.SegState == nil {
				r.SegState = &hlswriter.SegmentState{}
			}
			r.HandlerMu.Unlock()
		}

		for _, h := range r.Handlers {
			clone := astiav.AllocPacket()
			if clone == nil {
				return errors.New("alloc clone failed")
			}
			if err := clone.Ref(pkt); err != nil {
				clone.Unref()
				clone.Free()
				return err
			}
			clone.SetStreamIndex(streamIndex)
			h.HandlePacket(clone, s, r)
			clone.Unref()
			clone.Free()
		}
		return nil
	}

	if segState == nil {
		return nil
	}

	clone := astiav.AllocPacket()
	if clone == nil {
		logging.Warn("HLS: alloc clone failed - skipping write")
		return nil
	}
	if err := clone.Ref(pkt); err != nil {
		clone.Unref()
		clone.Free()
		logging.Warnf("HLS: clone Ref failed: %v - skipping write", err)
		return nil
	}
	clone.SetStreamIndex(streamIndex)
	if err := streamhls.WritePacket(clone, s, runnerhls.NewRuntime(r)); err != nil {
		clone.Unref()
		clone.Free()
		return err
	}
	clone.Unref()
	clone.Free()
	return nil
}

func isIndependentBoundaryVideoPacket(pkt *astiav.Packet, codecID astiav.CodecID) bool {
	if pkt == nil {
		return false
	}
	data := pkt.Data()
	if len(data) > 0 {
		if codecID == astiav.CodecIDH264 || codecID == astiav.CodecIDHevc {
			return utils.IsIndependentKeyframeAnnexB(data, codecID)
		}
		if utils.IsKeyframeAnnexB(data, codecID) {
			return true
		}
	}
	return pkt.Flags()&1 != 0
}

func filterBitStreamWithContext(ctx bitStreamFilterContext, pkt *astiav.Packet, s *StreamState, segState *hlswriter.SegmentState, r *StreamRunner) error {
	if pkt != nil {
		if err := ctx.SendPacket(pkt); err != nil && !errors.Is(err, astiav.ErrEagain) {
			return err
		}
	}
	for {
		if s.BSFPkt == nil {
			s.BSFPkt = astiav.AllocPacket()
			if s.BSFPkt == nil {
				return fmt.Errorf("alloc bsfpkt failed")
			}
		}
		if err := ctx.ReceivePacket(s.BSFPkt); err != nil {
			if errors.Is(err, astiav.ErrEof) || errors.Is(err, astiav.ErrEagain) {
				break
			}
			s.BSFPkt.Unref()
			clearPendingVideoAU(s)
			return err
		}

		streamIndex := s.BSFPkt.StreamIndex()
		if s.InputStream != nil {
			streamIndex = s.InputStream.Index()
		}

		out, consumed, err := collectVideoAUPacketForDispatch(s, s.BSFPkt, streamIndex)
		if err != nil {
			s.BSFPkt.Unref()
			clearPendingVideoAU(s)
			return err
		}
		if out != nil {
			if err := dispatchFilteredPacket(out, s, segState, r); err != nil {
				out.Unref()
				out.Free()
				s.BSFPkt.Unref()
				return err
			}
			out.Unref()
			out.Free()
		}
		if !consumed {
			if err := dispatchFilteredPacket(s.BSFPkt, s, segState, r); err != nil {
				s.BSFPkt.Unref()
				return err
			}
		}

		s.BSFPkt.Unref()
	}
	return nil
}

// packetizeAndSend encodes raw data into RTP packets and sends them via RTSP.
func packetizeAndSend(data []byte, rtpTs uint32, enc interface{}, gstream *gortsplib.ServerStream, medi *description.Media) error {
	switch e := enc.(type) {
	case *rtph264.Encoder:
		nalus := utils.SplitAnnexBNALUs(data)
		if len(nalus) == 0 {
			return nil
		}
		pkts, err := e.Encode(nalus)
		if err != nil {
			return err
		}
		for _, p := range pkts {
			if p == nil {
				continue
			}
			p.Header.Timestamp = rtpTs
			if err := gstream.WritePacketRTP(medi, p); err != nil && !rtputil.IsNetErrorTemporary(err) {
				return err
			}
		}
	case *rtph265.Encoder:
		nalus := utils.SplitAnnexBNALUs(data)
		if len(nalus) == 0 {
			return nil
		}
		pkts, err := e.Encode(nalus)
		if err != nil {
			return err
		}
		for _, p := range pkts {
			if p == nil {
				continue
			}
			p.Header.Timestamp = rtpTs
			if err := gstream.WritePacketRTP(medi, p); err != nil && !rtputil.IsNetErrorTemporary(err) {
				return err
			}
		}
	case *rtpmpeg4audio.Encoder:
		aus := [][]byte{data}
		pkts, err := e.Encode(aus)
		if err != nil {
			return err
		}
		for _, p := range pkts {
			if p == nil {
				continue
			}
			p.Header.Timestamp = rtpTs
			if err := gstream.WritePacketRTP(medi, p); err != nil && !rtputil.IsNetErrorTemporary(err) {
				return err
			}
		}
	case *rtpsimpleaudio.Encoder:
		p, err := e.Encode(data)
		if err != nil {
			return err
		}
		if p != nil {
			p.Header.Timestamp = rtpTs
			if err := gstream.WritePacketRTP(medi, p); err != nil && !rtputil.IsNetErrorTemporary(err) {
				return err
			}
		}
	case *rtplpcm.Encoder:
		pkts, err := e.Encode(data)
		if err != nil {
			return err
		}
		for _, p := range pkts {
			if p == nil {
				continue
			}
			p.Header.Timestamp = rtpTs
			if err := gstream.WritePacketRTP(medi, p); err != nil && !rtputil.IsNetErrorTemporary(err) {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported RTP encoder type: %T", enc)
	}
	return nil
}
