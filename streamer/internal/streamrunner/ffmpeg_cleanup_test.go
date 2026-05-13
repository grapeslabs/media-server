package streamrunner

import (
	"testing"
	"time"

	"github.com/asticode/go-astiav"
)

func resetFFmpegCleanupState() {
	ffmpegLogMu.Lock()
	ffmpegLogLast = map[string]time.Time{}
	ffmpegLogMu.Unlock()

	ffmpegBadCseqMu.Lock()
	ffmpegBadCseqByUID = map[string]*ffmpegErrorWindow{}
	ffmpegBadCseqMu.Unlock()

	ffmpegCtxMu.Lock()
	ffmpegCodecCtxLabels = map[*astiav.CodecContext]string{}
	ffmpegFormatCtxLabels = map[*astiav.FormatContext]string{}
	ffmpegFormatCtxRunner = map[*astiav.FormatContext]*StreamRunner{}
	ffmpegClassLabels = map[string]string{}
	ffmpegCtxMu.Unlock()

}

func TestClearFFmpegThrottleByUID(t *testing.T) {
	resetFFmpegCleanupState()

	now := time.Now()
	ffmpegLogMu.Lock()
	ffmpegLogLast["uid-a|src|h264_illegal_reordering_pic_nums"] = now
	ffmpegLogLast["uid-b|src|h264_illegal_reordering_pic_nums"] = now
	ffmpegLogMu.Unlock()

	clearFFmpegThrottleByUID("uid-a")

	ffmpegLogMu.Lock()
	defer ffmpegLogMu.Unlock()
	if _, ok := ffmpegLogLast["uid-a|src|h264_illegal_reordering_pic_nums"]; ok {
		t.Fatalf("uid-a throttle entry must be removed")
	}
	if _, ok := ffmpegLogLast["uid-b|src|h264_illegal_reordering_pic_nums"]; !ok {
		t.Fatalf("uid-b throttle entry must remain")
	}
}

func TestCleanupFFmpegRuntimeForUIDClearsPerUIDState(t *testing.T) {
	resetFFmpegCleanupState()

	fcA := new(astiav.FormatContext)
	fcB := new(astiav.FormatContext)
	ccA := new(astiav.CodecContext)
	ccB := new(astiav.CodecContext)

	ffmpegCtxMu.Lock()
	ffmpegFormatCtxLabels[fcA] = "uid:uid-a"
	ffmpegFormatCtxLabels[fcB] = "uid:uid-b"
	ffmpegCodecCtxLabels[ccA] = "uid:uid-a idx:0 media:video role:decoder"
	ffmpegCodecCtxLabels[ccB] = "uid:uid-b idx:0 media:video role:decoder"
	ffmpegFormatCtxRunner[fcA] = &StreamRunner{}
	ffmpegFormatCtxRunner[fcB] = &StreamRunner{}
	ffmpegCtxMu.Unlock()

	ffmpegLogMu.Lock()
	ffmpegLogLast["uid-a|src|hevc_ref_poc_missing"] = time.Now()
	ffmpegLogLast["uid-b|src|hevc_ref_poc_missing"] = time.Now()
	ffmpegLogMu.Unlock()

	ffmpegBadCseqMu.Lock()
	ffmpegBadCseqByUID["uid-a"] = &ffmpegErrorWindow{first: time.Now()}
	ffmpegBadCseqByUID["uid-b"] = &ffmpegErrorWindow{first: time.Now()}
	ffmpegBadCseqMu.Unlock()

	cleanupFFmpegRuntimeForUID("uid-a", nil)

	ffmpegCtxMu.RLock()
	if _, ok := ffmpegFormatCtxLabels[fcA]; ok {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-a format context label must be removed")
	}
	if _, ok := ffmpegFormatCtxLabels[fcB]; !ok {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-b format context label must remain")
	}
	if _, ok := ffmpegCodecCtxLabels[ccA]; ok {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-a codec label must be removed")
	}
	if _, ok := ffmpegCodecCtxLabels[ccB]; !ok {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-b codec label must remain")
	}
	if _, ok := ffmpegFormatCtxRunner[fcA]; ok {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-a format runner binding must be removed")
	}
	if _, ok := ffmpegFormatCtxRunner[fcB]; !ok {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-b format runner binding must remain")
	}
	ffmpegCtxMu.RUnlock()

	ffmpegLogMu.Lock()
	if _, ok := ffmpegLogLast["uid-a|src|hevc_ref_poc_missing"]; ok {
		ffmpegLogMu.Unlock()
		t.Fatalf("uid-a throttle state must be removed")
	}
	if _, ok := ffmpegLogLast["uid-b|src|hevc_ref_poc_missing"]; !ok {
		ffmpegLogMu.Unlock()
		t.Fatalf("uid-b throttle state must remain")
	}
	ffmpegLogMu.Unlock()

	ffmpegBadCseqMu.Lock()
	if _, ok := ffmpegBadCseqByUID["uid-a"]; ok {
		ffmpegBadCseqMu.Unlock()
		t.Fatalf("uid-a bad-cseq state must be removed")
	}
	if _, ok := ffmpegBadCseqByUID["uid-b"]; !ok {
		ffmpegBadCseqMu.Unlock()
		t.Fatalf("uid-b bad-cseq state must remain")
	}
	ffmpegBadCseqMu.Unlock()
}
