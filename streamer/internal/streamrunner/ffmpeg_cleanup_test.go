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
	ffmpegClassKeyToLabels = map[string]string{}
	ffmpegCodecNameByCtx = map[*astiav.CodecContext]string{}
	ffmpegCodecNameLabels = map[string]map[string]int{}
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

	ffmpegCtxMu.Lock()
	ffmpegClassKeyToLabels["ctx-a"] = "uid:uid-a idx:0 media:video role:decoder"
	ffmpegClassKeyToLabels["ctx-b"] = "uid:uid-b idx:0 media:video role:decoder"
	ffmpegCodecNameLabels["h264"] = map[string]int{
		"uid:uid-a idx:0 media:video role:decoder": 1,
		"uid:uid-b idx:0 media:video role:decoder": 1,
	}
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
	if _, ok := ffmpegClassKeyToLabels["ctx-a"]; ok {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-a context label must be removed")
	}
	if _, ok := ffmpegClassKeyToLabels["ctx-b"]; !ok {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-b context label must remain")
	}
	if labels := ffmpegCodecNameLabels["h264"]; labels["uid:uid-a idx:0 media:video role:decoder"] != 0 {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-a codec label must be removed")
	}
	if labels := ffmpegCodecNameLabels["h264"]; labels["uid:uid-b idx:0 media:video role:decoder"] != 1 {
		ffmpegCtxMu.RUnlock()
		t.Fatalf("uid-b codec label must remain")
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

