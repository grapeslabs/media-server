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
			return err
		}

		if r != nil && len(r.Handlers) > 0 {
			if r.SC != nil && r.SC.EnableHLS {
				r.HandlerMu.Lock()
				if r.SegState == nil {
					r.SegState = &hlswriter.SegmentState{}
				}
				r.HandlerMu.Unlock()
			}
			s.BSFPkt.SetStreamIndex(s.InputStream.Index())
			r.Handlers[0].HandlePacket(s.BSFPkt, s, r)
		} else {
			if segState != nil {
				clone := astiav.AllocPacket()
				if clone == nil {
					logging.Warn("HLS: alloc clone failed - skipping write")
					s.BSFPkt.Unref()
					continue
				}
				if err := clone.Ref(s.BSFPkt); err != nil {
					clone.Unref()
					clone.Free()
					logging.Warnf("HLS: clone Ref failed: %v - skipping write", err)
					s.BSFPkt.Unref()
					continue
				}
				if err := streamhls.WritePacket(clone, s, runnerhls.NewRuntime(r)); err != nil {
					clone.Unref()
					clone.Free()
					s.BSFPkt.Unref()
					return err
				}
				clone.Unref()
				clone.Free()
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
