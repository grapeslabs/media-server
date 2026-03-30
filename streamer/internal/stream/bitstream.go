package stream

import (
	"errors"
	"fmt"
	"videostream/internal/logging"
	"net"
	"strings"

	"videostream/internal/config"
	"videostream/internal/hls"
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

// filterBitStream applies bitstream filters to a packet and handles the output.
func filterBitStream(pkt *astiav.Packet, s *StreamState, streams map[int]*StreamState, rtspStream *gortsplib.ServerStream, segState *hls.SegmentState, sc *config.StreamConfig, r *StreamRunner) error {
	if s.BSFCtx == nil {
		return nil
	}
	if pkt != nil {
		if err := s.BSFCtx.SendPacket(pkt); err != nil && !errors.Is(err, astiav.ErrEagain) {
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
		if err := s.BSFCtx.ReceivePacket(s.BSFPkt); err != nil {
			if errors.Is(err, astiav.ErrEof) || errors.Is(err, astiav.ErrEagain) {
				break
			}
			return err
		}

		if r != nil && len(r.Handlers) > 0 {
			if r.SC != nil && r.SC.EnableHLS {
				r.HandlerMu.Lock()
				if r.SegState == nil {
					r.SegState = &hls.SegmentState{}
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
				if err := writePacket(clone, s, r); err != nil {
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
			if err := gstream.WritePacketRTP(medi, p); err != nil && !isNetErrorTemporary(err) {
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
			if err := gstream.WritePacketRTP(medi, p); err != nil && !isNetErrorTemporary(err) {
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
			if err := gstream.WritePacketRTP(medi, p); err != nil && !isNetErrorTemporary(err) {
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
			if err := gstream.WritePacketRTP(medi, p); err != nil && !isNetErrorTemporary(err) {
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
			if err := gstream.WritePacketRTP(medi, p); err != nil && !isNetErrorTemporary(err) {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported RTP encoder type: %T", enc)
	}
	return nil
}

// isNetErrorTemporary checks if a network error is transient or retryable.
func isNetErrorTemporary(err error) bool {
	if err == nil {
		return false
	}
	if nerr, ok := err.(net.Error); ok {
		return nerr.Temporary() || nerr.Timeout()
	}
	lerr := strings.ToLower(err.Error())
	if strings.Contains(lerr, "no readers") ||
		strings.Contains(lerr, "invalid argument") ||
		strings.Contains(lerr, "write queue is full") ||
		strings.Contains(lerr, "queue is full") {
		return true
	}
	return false
}

