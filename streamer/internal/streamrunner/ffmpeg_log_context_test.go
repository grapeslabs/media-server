package streamrunner

import (
	"strings"
	"testing"

	"github.com/asticode/go-astiav"
)

func TestFFmpegSourceLabelRequiresExactCodecBinding(t *testing.T) {
	resetFFmpegCleanupState()

	dec := astiav.FindDecoder(astiav.CodecIDH264)
	if dec == nil {
		t.Skip("h264 decoder is unavailable in this build")
	}

	knownCtx := astiav.AllocCodecContext(dec)
	if knownCtx == nil {
		t.Skip("alloc known h264 codec context failed")
	}
	defer knownCtx.Free()

	unknownCtx := astiav.AllocCodecContext(dec)
	if unknownCtx == nil {
		t.Skip("alloc unknown h264 codec context failed")
	}
	defer unknownCtx.Free()

	registerFFmpegCodecContext(knownCtx, "uid-a", 0, astiav.MediaTypeVideo, "decoder")
	defer unregisterFFmpegCodecContext(knownCtx)

	if got := ffmpegSourceLabel(knownCtx); got != "uid:uid-a idx:0 media:video role:decoder" {
		t.Fatalf("ffmpegSourceLabel(knownCtx) = %q, want exact uid label", got)
	}

	gotUnknown := ffmpegSourceLabel(unknownCtx)
	if strings.Contains(gotUnknown, "uid:") {
		t.Fatalf("ffmpegSourceLabel(unknownCtx) must not guess uid, got %q", gotUnknown)
	}
}
