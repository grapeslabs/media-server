package hlswriter

import (
	"videostream/internal/mediaaudio"

	"github.com/asticode/go-astiav"
)

func resolveAACSegmentConfig(inIdx int, inStream *astiav.Stream, state *SegmentState) (int, int, []byte, bool) {
	if inStream == nil || inStream.CodecParameters() == nil {
		return 0, 0, nil, false
	}

	sampleRate := 0
	channels := 0
	extra := []byte(nil)

	if state != nil {
		if state.AudioSampleRateOverride != nil {
			if sr, ok := state.AudioSampleRateOverride[inIdx]; ok && sr > 0 {
				sampleRate = sr
			}
		}
		if state.AudioChannelLayoutOverride != nil {
			if layout, ok := state.AudioChannelLayoutOverride[inIdx]; ok && layout.Channels() > 0 {
				channels = int(layout.Channels())
			}
		}
		if state.ExtraDataOverride != nil {
			if cfg, ok := state.ExtraDataOverride[inIdx]; ok && len(cfg) > 0 {
				extra = cfg
			}
		}
	}

	inCP := inStream.CodecParameters()
	if sampleRate <= 0 {
		sampleRate = int(inCP.SampleRate())
	}
	if channels <= 0 {
		channels = int(inCP.ChannelLayout().Channels())
	}
	if len(extra) == 0 {
		extra = inCP.ExtraData()
	}
	if sr, ch, ok := mediaaudio.ParseAACAudioSpecificConfig(extra); ok {
		if sampleRate <= 0 {
			sampleRate = sr
		}
		if channels <= 0 {
			channels = ch
		}
	}

	asc := mediaaudio.BuildAACAudioSpecificConfig(sampleRate, channels)
	if len(asc) == 0 {
		return 0, 0, nil, false
	}
	if sr, ch, ok := mediaaudio.ParseAACAudioSpecificConfig(asc); ok {
		sampleRate = sr
		channels = ch
	}
	if sampleRate <= 0 || channels <= 0 {
		return 0, 0, nil, false
	}
	return sampleRate, channels, asc, true
}

func isSupportedHLSTSAudioCodec(codecID astiav.CodecID) bool {
	switch codecID {
	case astiav.CodecIDAac,
		astiav.CodecIDMp2,
		astiav.CodecIDMp3,
		astiav.CodecIDAc3,
		astiav.CodecIDEac3:
		return true
	default:
		return false
	}
}
