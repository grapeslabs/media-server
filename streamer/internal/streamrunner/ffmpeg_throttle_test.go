package streamrunner

import (
	"testing"
	"time"
)

func resetFFmpegThrottleState() {
	ffmpegLogMu.Lock()
	defer ffmpegLogMu.Unlock()
	ffmpegLogLast = map[string]time.Time{}
}

func TestShouldLogFFmpegMessageThrottlesPerStream(t *testing.T) {
	resetFFmpegThrottleState()

	msg := "illegal reordering_of_pic_nums_idc 5"

	if !shouldLogFFmpegMessage("uid-1", "h264/AVCodecContext", msg) {
		t.Fatalf("expected first message to be logged")
	}
	if shouldLogFFmpegMessage("uid-1", "h264/AVCodecContext", msg) {
		t.Fatalf("expected second message for same stream/source to be throttled")
	}
	if !shouldLogFFmpegMessage("uid-2", "h264/AVCodecContext", msg) {
		t.Fatalf("expected same message from different stream to be logged")
	}
}

func TestShouldLogFFmpegMessageSuppressesKnownNoise(t *testing.T) {
	resetFFmpegThrottleState()

	if shouldLogFFmpegMessage("uid-noise", "h264/AVCodecContext", "non-existing PPS 0 referenced") {
		t.Fatalf("expected known PPS noise to be suppressed")
	}
	if shouldLogFFmpegMessage("uid-noise", "h264/AVCodecContext", "sps_id 0 out of range") {
		t.Fatalf("expected known SPS noise to be suppressed")
	}
	if shouldLogFFmpegMessage("uid-noise", "h264/AVCodecContext", "no frame!") {
		t.Fatalf("expected known no-frame noise to be suppressed")
	}
}

func TestShouldLogFFmpegMessageScopesThrottleBySource(t *testing.T) {
	resetFFmpegThrottleState()

	msg := "illegal reordering_of_pic_nums_idc 5"
	uid := "uid-source-scope"

	if !shouldLogFFmpegMessage(uid, "h264/AVCodecContext", msg) {
		t.Fatalf("expected first message for source #1 to pass")
	}
	if !shouldLogFFmpegMessage(uid, "hevc/AVCodecContext", msg) {
		t.Fatalf("expected same message for different source to pass")
	}
	if shouldLogFFmpegMessage(uid, "hevc/AVCodecContext", msg) {
		t.Fatalf("expected second message for source #2 to be throttled")
	}
}
