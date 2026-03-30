package hlswriter

import (
	"testing"

	"github.com/asticode/go-astiav"
)

func newCodecSignatureTestStream(t *testing.T, ctx *astiav.FormatContext, mediaType astiav.MediaType, codecID astiav.CodecID) *astiav.Stream {
	t.Helper()

	stream := ctx.NewStream(nil)
	if stream == nil {
		t.Fatalf("NewStream() returned nil")
	}
	cp := stream.CodecParameters()
	if cp == nil {
		t.Fatalf("CodecParameters() returned nil")
	}
	cp.SetMediaType(mediaType)
	cp.SetCodecID(codecID)
	return stream
}

func TestSegmentCodecSignatureFromStateIgnoresParamHashOnlyChanges(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	video := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeVideo, astiav.CodecIDH264)
	video.CodecParameters().SetWidth(1920)
	video.CodecParameters().SetHeight(1080)
	video.CodecParameters().SetProfile(astiav.ProfileH264Main)

	audio := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeAudio, astiav.CodecIDAac)
	audio.CodecParameters().SetSampleRate(48000)
	audio.CodecParameters().SetChannelLayout(astiav.ChannelLayoutStereo)

	state := &SegmentState{
		StreamMap: map[int]*astiav.Stream{
			5: video,
			9: audio,
		},
		OutStreamMedia: map[int]astiav.MediaType{
			video.Index(): astiav.MediaTypeVideo,
			audio.Index(): astiav.MediaTypeAudio,
		},
		LastParamHash: map[int]uint64{
			5: 0x1111,
		},
	}

	sigA := segmentCodecSignatureFromState(state)
	state.LastParamHash[5] = 0x2222
	sigB := segmentCodecSignatureFromState(state)

	if sigA != sigB {
		t.Fatalf("param-hash-only change must not alter published codec signature: %q != %q", sigA, sigB)
	}
}

func TestSegmentCodecSignatureFromStateTracksVideoProfileChange(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	video := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeVideo, astiav.CodecIDH264)
	video.CodecParameters().SetWidth(1920)
	video.CodecParameters().SetHeight(1080)
	video.CodecParameters().SetProfile(astiav.ProfileH264Main)

	state := &SegmentState{
		StreamMap: map[int]*astiav.Stream{
			0: video,
		},
		OutStreamMedia: map[int]astiav.MediaType{
			video.Index(): astiav.MediaTypeVideo,
		},
	}

	sigA := segmentCodecSignatureFromState(state)
	video.CodecParameters().SetProfile(astiav.ProfileH264High)
	sigB := segmentCodecSignatureFromState(state)

	if sigA == sigB {
		t.Fatalf("video profile change must alter published codec signature")
	}
}
