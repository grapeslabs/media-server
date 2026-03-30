package streamio

import (
	"videostream/internal/config"
	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
)

// BindRTPEncoders creates and attaches RTP encoders to stream states based on manifest media.
func BindRTPEncoders(streams map[int]*streamstate.StreamState, gstream *gortsplib.ServerStream, ifc *astiav.FormatContext, sc *config.StreamConfig, isTranscode bool) error {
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
