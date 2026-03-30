package mediaaudio

import (
	"strings"

	"github.com/asticode/go-astiav"
)

func ResolveCodecID(name string) astiav.CodecID {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "aac":
		return astiav.CodecIDAac
	case "opus":
		return astiav.CodecIDOpus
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
	default:
		return 0
	}
}

func AACSampleRateIndex(sampleRate int) int {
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

func AACSampleRateFromIndex(idx int) int {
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

func BuildAACAudioSpecificConfig(sampleRate int, channels int) []byte {
	if sampleRate <= 0 {
		sampleRate = 8000
	}
	if channels <= 0 {
		channels = 1
	}
	if channels > 7 {
		channels = 2
	}
	idx := AACSampleRateIndex(sampleRate)
	if idx < 0 {
		idx = AACSampleRateIndex(8000)
	}
	if idx < 0 {
		return nil
	}

	const objectTypeAACLC = 2
	b0 := byte((objectTypeAACLC << 3) | (idx >> 1))
	b1 := byte(((idx & 0x1) << 7) | ((channels & 0x0f) << 3))
	return []byte{b0, b1}
}

func ParseAACAudioSpecificConfig(extra []byte) (int, int, bool) {
	if len(extra) < 2 {
		return 0, 0, false
	}
	srIdx := int(((extra[0] & 0x07) << 1) | ((extra[1] >> 7) & 0x01))
	channels := int((extra[1] >> 3) & 0x0F)
	if channels <= 0 || srIdx == 0x0F {
		return 0, 0, false
	}
	sr := AACSampleRateFromIndex(srIdx)
	if sr <= 0 {
		return 0, 0, false
	}
	return sr, channels, true
}

func ChannelLayoutFromCount(ch int) astiav.ChannelLayout {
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
