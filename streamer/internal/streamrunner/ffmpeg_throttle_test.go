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

	msg := "Could not find ref with POC 12"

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

func TestShouldLogFFmpegMessageThrottlesKnownDecoderNoise(t *testing.T) {
	resetFFmpegThrottleState()

	if !shouldLogFFmpegMessage("uid-noise", "h264/AVCodecContext", "non-existing PPS 0 referenced") {
		t.Fatalf("expected first PPS decoder warning to be logged")
	}
	if shouldLogFFmpegMessage("uid-noise", "h264/AVCodecContext", "non-existing PPS 0 referenced") {
		t.Fatalf("expected repeated PPS decoder warning for same stream/source to be throttled")
	}
	if !shouldLogFFmpegMessage("uid-other", "h264/AVCodecContext", "no frame!") {
		t.Fatalf("expected first decoder warning for another stream to be logged")
	}
	if !shouldLogFFmpegMessage("uid-noise", "h264/AVCodecContext", "sps_id 0 out of range") {
		t.Fatalf("expected distinct H264 decoder warning category to be logged")
	}
}

func TestShouldLogFFmpegMessageThrottlesH264DecoderCorruption(t *testing.T) {
	resetFFmpegThrottleState()

	if !shouldLogFFmpegMessage("uid-h264", "h264/AVCodecContext", "illegal reordering_of_pic_nums_idc 5") {
		t.Fatalf("expected first H264 reordering warning to be logged")
	}
	if shouldLogFFmpegMessage("uid-h264", "h264/AVCodecContext", "illegal reordering_of_pic_nums_idc 5") {
		t.Fatalf("expected repeated H264 reordering warning to be throttled")
	}
	if !shouldLogFFmpegMessage("uid-h264", "h264/AVCodecContext", "reference count 1 overflow") {
		t.Fatalf("expected first H264 reference-count warning to be logged")
	}
	if shouldLogFFmpegMessage("uid-h264", "h264/AVCodecContext", "reference count 1 overflow") {
		t.Fatalf("expected repeated H264 reference-count warning to be throttled")
	}
}

func TestShouldLogFFmpegMessageScopesThrottleBySource(t *testing.T) {
	resetFFmpegThrottleState()

	msg := "Could not find ref with POC 12"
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

func TestShouldLogFFmpegMessageThrottlesRepeatedTransportTimeouts(t *testing.T) {
	resetFFmpegThrottleState()

	if !shouldLogFFmpegMessage("uid-transport", "tcp/URLContext", "Connection timed out") {
		t.Fatalf("expected first TCP timeout to remain loggable")
	}
	if shouldLogFFmpegMessage("uid-transport", "tcp/URLContext", "Connection timed out") {
		t.Fatalf("expected repeated TCP timeout to be throttled")
	}
	if !shouldLogFFmpegMessage("uid-transport-other", "tcp/URLContext", "Connection timed out") {
		t.Fatalf("expected TCP timeout for another stream to remain loggable")
	}
	if !shouldLogFFmpegMessage("uid-transport", "rtp/AVFormatContext", "RTP: bad cseq 123 expected=456") {
		t.Fatalf("expected RTP transport warning to remain loggable")
	}
}
