package stream

import (
	"videostream/internal/config"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph265"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpmpeg4audio"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpsimpleaudio"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtplpcm"
	"github.com/pion/rtp"
)

// bindRTPEncoders creates and attaches RTP encoders to stream states based on manifest media.
func bindRTPEncoders(streams map[int]*StreamState, gstream *gortsplib.ServerStream, ifc *astiav.FormatContext, sc *config.StreamConfig, isTranscode bool) error {
	if !sc.EnableRTSP {
		return nil
	}

	used := make([]bool, len(gstream.Desc.Medias))
	for _, is := range ifc.Streams() {
		ss, ok := streams[is.Index()]
		if !ok {
			continue
		}
		for mi, med := range gstream.Desc.Medias {
			if used[mi] {
				continue
			}
			if med.Type == description.MediaTypeVideo && is.CodecParameters().MediaType() == astiav.MediaTypeVideo {
				if len(med.Formats) > 0 {
					switch f := med.Formats[0].(type) {
					case *format.H264:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						if isTranscode {
							ss.TranscodeRTPEncoder = enc
							ss.TranscodeClockRate = 90000
							ss.TranscodeDescMedia = med
						} else {
							ss.RTPEncoder = enc
							ss.ClockRate = 90000
							ss.DescMedia = med
						}
						used[mi] = true
						goto next
					case *format.H265:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						if isTranscode {
							ss.TranscodeRTPEncoder = enc
							ss.TranscodeClockRate = 90000
							ss.TranscodeDescMedia = med
						} else {
							ss.RTPEncoder = enc
							ss.ClockRate = 90000
							ss.DescMedia = med
						}
						used[mi] = true
						goto next
					}
				}
			}
			if med.Type == description.MediaTypeAudio && is.CodecParameters().MediaType() == astiav.MediaTypeAudio {
				if len(med.Formats) > 0 {
					switch f := med.Formats[0].(type) {
					case *format.MPEG4Audio:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						clock := int64(is.CodecParameters().SampleRate())
						if clock == 0 {
							clock = 48000
						}
						if isTranscode {
							ss.TranscodeRTPEncoder = enc
							ss.TranscodeClockRate = clock
							ss.TranscodeDescMedia = med
						} else {
							ss.RTPEncoder = enc
							ss.ClockRate = clock
							ss.DescMedia = med
						}
						used[mi] = true
						goto next
					case *format.Opus:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						clock := int64(is.CodecParameters().SampleRate())
						if clock == 0 {
							clock = 48000
						}
						if isTranscode {
							ss.TranscodeRTPEncoder = enc
							ss.TranscodeClockRate = clock
							ss.TranscodeDescMedia = med
						} else {
							ss.RTPEncoder = enc
							ss.ClockRate = clock
							ss.DescMedia = med
						}
						used[mi] = true
						goto next
					case *format.G711:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						clock := int64(is.CodecParameters().SampleRate())
						if clock == 0 {
							clock = 8000
						}
						if isTranscode {
							ss.TranscodeRTPEncoder = enc
							ss.TranscodeClockRate = clock
							ss.TranscodeDescMedia = med
						} else {
							ss.RTPEncoder = enc
							ss.ClockRate = clock
							ss.DescMedia = med
						}
						used[mi] = true
						goto next
					}
				}
			}
		next:
		}
	}
	return nil
}

// encodeRTPPacketsFromNALUs converts a NALU list into RTP packets.
func encodeRTPPacketsFromNALUs(nalus [][]byte, rtpTs uint32, enc interface{}) ([]*rtp.Packet, error) {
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

// encodeRTPPackets converts raw media data into a slice of RTP packets.
func encodeRTPPackets(data []byte, rtpTs uint32, enc interface{}) ([]*rtp.Packet, error) {
	switch enc.(type) {
	case *rtph264.Encoder:
		nalus := utils.SplitNALUsForCodec(data, 0, astiav.CodecIDH264)
		return encodeRTPPacketsFromNALUs(nalus, rtpTs, enc)
	case *rtph265.Encoder:
		nalus := utils.SplitNALUsForCodec(data, 0, astiav.CodecIDHevc)
		return encodeRTPPacketsFromNALUs(nalus, rtpTs, enc)
	case *rtpmpeg4audio.Encoder:
		aus := [][]byte{data}
		return encodeRTPPacketsFromNALUs(aus, rtpTs, enc)
	case *rtpsimpleaudio.Encoder:
		return encodeRTPPacketsFromNALUs([][]byte{data}, rtpTs, enc)
	case *rtplpcm.Encoder:
		return encodeRTPPacketsFromNALUs([][]byte{data}, rtpTs, enc)
	default:
		return nil, nil
	}
}
