package hls

import (
	"strings"

	"github.com/asticode/go-astiav"
)

func aacSampleRateIndex(sampleRate int) int {
	switch sampleRate {
	case 96000:
		return 0
	case 88200:
		return 1
	case 64000:
		return 2
	case 48000:
		return 3
	case 44100:
		return 4
	case 32000:
		return 5
	case 24000:
		return 6
	case 22050:
		return 7
	case 16000:
		return 8
	case 12000:
		return 9
	case 11025:
		return 10
	case 8000:
		return 11
	case 7350:
		return 12
	default:
		return -1
	}
}

func buildAACAudioSpecificConfig(sampleRate int, channels int) []byte {
	if sampleRate <= 0 {
		sampleRate = 8000
	}
	if channels <= 0 {
		channels = 1
	}
	if channels > 7 {
		channels = 2
	}
	idx := aacSampleRateIndex(sampleRate)
	if idx < 0 {
		idx = aacSampleRateIndex(8000)
	}
	if idx < 0 {
		return nil
	}

	const objectTypeAACLC = 2
	b0 := byte((objectTypeAACLC << 3) | (idx >> 1))
	b1 := byte(((idx & 0x1) << 7) | ((channels & 0x0f) << 3))
	return []byte{b0, b1}
}

func aacSampleRateFromIndex(idx int) int {
	switch idx {
	case 0:
		return 96000
	case 1:
		return 88200
	case 2:
		return 64000
	case 3:
		return 48000
	case 4:
		return 44100
	case 5:
		return 32000
	case 6:
		return 24000
	case 7:
		return 22050
	case 8:
		return 16000
	case 9:
		return 12000
	case 10:
		return 11025
	case 11:
		return 8000
	case 12:
		return 7350
	default:
		return 0
	}
}

func parseAACAudioSpecificConfig(extra []byte) (int, int, bool) {
	if len(extra) < 2 {
		return 0, 0, false
	}
	srIdx := int(((extra[0] & 0x07) << 1) | ((extra[1] >> 7) & 0x01))
	channels := int((extra[1] >> 3) & 0x0F)
	if channels <= 0 {
		return 0, 0, false
	}
	if srIdx == 0x0F {
		return 0, 0, false
	}
	sr := aacSampleRateFromIndex(srIdx)
	if sr <= 0 {
		return 0, 0, false
	}
	return sr, channels, true
}

func channelLayoutFromCount(ch int) astiav.ChannelLayout {
	switch ch {
	case 1:
		return astiav.ChannelLayoutMono
	case 2:
		return astiav.ChannelLayoutStereo
	case 3:
		return astiav.ChannelLayoutSurround
	case 4:
		return astiav.ChannelLayoutQuad
	case 5:
		return astiav.ChannelLayout5Point0
	case 6:
		return astiav.ChannelLayout5Point1
	case 7:
		return astiav.ChannelLayout6Point1
	case 8:
		return astiav.ChannelLayout7Point1
	default:
		return astiav.ChannelLayout{}
	}
}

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
	if sr, ch, ok := parseAACAudioSpecificConfig(extra); ok {
		if sampleRate <= 0 {
			sampleRate = sr
		}
		if channels <= 0 {
			channels = ch
		}
	}

	asc := buildAACAudioSpecificConfig(sampleRate, channels)
	if len(asc) == 0 {
		return 0, 0, nil, false
	}
	if sr, ch, ok := parseAACAudioSpecificConfig(asc); ok {
		sampleRate = sr
		channels = ch
	}
	if sampleRate <= 0 || channels <= 0 {
		return 0, 0, nil, false
	}
	return sampleRate, channels, asc, true
}

func resolveConfiguredAudioCodecForHLS(name string, fallback astiav.CodecID) astiav.CodecID {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "copy":
		return fallback
	case "aac":
		return astiav.CodecIDAac
	case "pcma", "pcm_alaw":
		return astiav.CodecIDPcmAlaw
	case "pcmu", "pcm_mulaw":
		return astiav.CodecIDPcmMulaw
	case "mp2":
		return astiav.CodecIDMp2
	case "mp3":
		return astiav.CodecIDMp3
	case "ac3":
		return astiav.CodecIDAc3
	case "eac3":
		return astiav.CodecIDEac3
	case "opus":
		return astiav.CodecIDOpus
	default:
		return fallback
	}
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
