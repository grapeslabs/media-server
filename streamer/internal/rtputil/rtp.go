package rtputil

import (
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph265"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtplpcm"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpmpeg4audio"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpsimpleaudio"
	"github.com/pion/rtp"
)

// EncodeRTPPacketsFromNALUs converts a NALU list into RTP packets.
func EncodeRTPPacketsFromNALUs(nalus [][]byte, _ uint32, enc interface{}) ([]*rtp.Packet, error) {
	switch e := enc.(type) {
	case *rtph264.Encoder:
		if len(nalus) == 0 {
			return nil, nil
		}
		return e.Encode(nalus)
	case *rtph265.Encoder:
		if len(nalus) == 0 {
			return nil, nil
		}
		return e.Encode(nalus)
	case *rtpmpeg4audio.Encoder:
		aus := [][]byte{nil}
		if len(nalus) > 0 {
			aus[0] = nalus[0]
		}
		return e.Encode(aus)
	case *rtpsimpleaudio.Encoder:
		if len(nalus) == 0 {
			return nil, nil
		}
		p, err := e.Encode(nalus[0])
		if err != nil {
			return nil, err
		}
		if p == nil {
			return nil, nil
		}
		return []*rtp.Packet{p}, nil
	case *rtplpcm.Encoder:
		if len(nalus) == 0 {
			return nil, nil
		}
		return e.Encode(nalus[0])
	default:
		return nil, nil
	}
}

// EncodeRTPPackets converts raw media data into a slice of RTP packets.
func EncodeRTPPackets(data []byte, rtpTs uint32, enc interface{}) ([]*rtp.Packet, error) {
	switch enc.(type) {
	case *rtph264.Encoder:
		nalus := utils.SplitNALUsForCodec(data, 0, astiav.CodecIDH264)
		return EncodeRTPPacketsFromNALUs(nalus, rtpTs, enc)
	case *rtph265.Encoder:
		nalus := utils.SplitNALUsForCodec(data, 0, astiav.CodecIDHevc)
		return EncodeRTPPacketsFromNALUs(nalus, rtpTs, enc)
	case *rtpmpeg4audio.Encoder:
		aus := [][]byte{data}
		return EncodeRTPPacketsFromNALUs(aus, rtpTs, enc)
	case *rtpsimpleaudio.Encoder:
		return EncodeRTPPacketsFromNALUs([][]byte{data}, rtpTs, enc)
	case *rtplpcm.Encoder:
		return EncodeRTPPacketsFromNALUs([][]byte{data}, rtpTs, enc)
	default:
		return nil, nil
	}
}
