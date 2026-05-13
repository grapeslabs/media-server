package hls

import (
	"os"
	"strings"
	"testing"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func newWatchdogCodecStream(t *testing.T, ctx *astiav.FormatContext, mediaType astiav.MediaType, codecID astiav.CodecID) *astiav.Stream {
	t.Helper()

	stream := ctx.NewStream(nil)
	if stream == nil {
		t.Fatal("NewStream() returned nil")
	}
	cp := stream.CodecParameters()
	if cp == nil {
		t.Fatal("CodecParameters() returned nil")
	}
	cp.SetMediaType(mediaType)
	cp.SetCodecID(codecID)
	return stream
}

func startWatchdogTestSegment(t *testing.T, sc *config.StreamConfig, startPts float64) *hlswriter.SegmentState {
	t.Helper()

	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatal("AllocFormatContext() returned nil")
	}
	t.Cleanup(func() {
		ctx.Free()
	})

	video := newWatchdogCodecStream(t, ctx, astiav.MediaTypeVideo, astiav.CodecIDH264)
	video.SetTimeBase(astiav.NewRational(1, 90000))
	video.CodecParameters().SetWidth(1920)
	video.CodecParameters().SetHeight(1080)
	video.CodecParameters().SetProfile(astiav.ProfileH264Main)

	streams := map[int]*astiav.Stream{0: video}
	state := &hlswriter.SegmentState{}
	if err := hlswriter.StartNewSegment(startPts, streams, sc, state); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	t.Cleanup(func() {
		hlswriter.AbortCurrentSegment(state)
	})
	return state
}

func seedWatchdogSegmentForClose(t *testing.T, state *hlswriter.SegmentState, dur float64) {
	t.Helper()

	if state.File == nil {
		t.Fatal("segment file is nil")
	}
	payload := []byte(strings.Repeat("x", 188))
	if _, err := state.File.Write(payload); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	state.BytesWritten += int64(len(payload))

	now := time.Now()
	state.LastPTS = state.StartPTS + dur
	state.LastWriteTime = now
	state.SegmentStartTime = now.Add(-time.Duration(dur * float64(time.Second)))
	state.SegmentVideoPkts = 1
	state.SegmentFirstVideo = state.StartPTS
	state.SegmentLastVideo = state.LastPTS
	state.SegmentFirstVideoWritten = true
	state.SegmentFirstVideoHasParamSets = true
	state.SegmentFirstVideoIsKey = true
}

func TestWatchdogPublishProgressStallTriggersHardReconnect(t *testing.T) {
	logBuf, restore := withCapturedWatchdogLogs(t)
	defer restore()

	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatal("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	now := time.Now()
	host := newWatchdogTestHost()
	host.sc = &config.StreamConfig{StreamUID: "watchdog_publish_uid", SegmentDuration: 10}
	host.segState = &hlswriter.SegmentState{
		Ctx:              ctx,
		BytesWritten:     2048,
		SegmentStartTime: now.Add(-25 * time.Second),
		LastWriteTime:    now.Add(-time.Second),
		SegmentPublicationState: hlswriter.SegmentPublicationState{
			LastCompletedAt: now.Add(-25 * time.Second),
		},
	}

	if !maybeRequestPublishProgressRecovery(now, host, host.segState) {
		t.Fatalf("watchdog must force hard recovery on published-progress stall")
	}
	if len(host.hardReasons) != 1 {
		t.Fatalf("expected one hard reconnect request, got %d", len(host.hardReasons))
	}

	out := logBuf.String()
	if !strings.Contains(out, "published progress stalled") {
		t.Fatalf("expected publish-stall watchdog log, got: %q", out)
	}
	if !strings.Contains(host.hardReasons[0], "watchdog published progress stalled") {
		t.Fatalf("unexpected reconnect reason: %q", host.hardReasons[0])
	}
}

func TestWatchdogPublishProgressStallStaysSoftWithinBudget(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatal("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	now := time.Now()
	host := newWatchdogTestHost()
	host.sc = &config.StreamConfig{StreamUID: "watchdog_publish_budget_uid", SegmentDuration: 12}
	host.segState = &hlswriter.SegmentState{
		Ctx:              ctx,
		BytesWritten:     1024,
		SegmentStartTime: now.Add(-20 * time.Second),
		LastWriteTime:    now.Add(-1500 * time.Millisecond),
		SegmentPublicationState: hlswriter.SegmentPublicationState{
			LastCompletedAt: now.Add(-20 * time.Second),
		},
	}

	if maybeRequestPublishProgressRecovery(now, host, host.segState) {
		t.Fatalf("watchdog must not reconnect while publication is still within budget")
	}
	if len(host.hardReasons) != 0 {
		t.Fatalf("unexpected hard reconnect requests: %v", host.hardReasons)
	}
}

func TestWatchdogPublishProgressStallExtendsBudgetDuringRecentAudioSwitchRecovery(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatal("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	now := time.Now()
	host := newWatchdogTestHost()
	host.sc = &config.StreamConfig{StreamUID: "watchdog_audio_switch_uid", SegmentDuration: 10}
	host.segState = &hlswriter.SegmentState{
		Ctx:                         ctx,
		BytesWritten:                1024,
		SegmentStartTime:            now.Add(-25 * time.Second),
		LastWriteTime:               now.Add(-time.Second),
		LastAudioCodecSwitchAt:      now.Add(-10 * time.Second),
		AudioCodecFlapSuppressUntil: now.Add(10 * time.Second),
		SegmentPublicationState: hlswriter.SegmentPublicationState{
			LastCompletedAt: now.Add(-25 * time.Second),
		},
	}

	if maybeRequestPublishProgressRecovery(now, host, host.segState) {
		t.Fatalf("watchdog must stay soft while recent audio-switch recovery is within extended budget")
	}
	if len(host.hardReasons) != 0 {
		t.Fatalf("unexpected hard reconnect requests: %v", host.hardReasons)
	}
}

func TestWatchdogClosesDoomedTransitionSegmentSoftly(t *testing.T) {
	logBuf, restore := withCapturedWatchdogLogs(t)
	defer restore()

	sc := &config.StreamConfig{
		StreamUID:       "watchdog_soft_transition_uid",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	state := startWatchdogTestSegment(t, sc, 144.753333)
	tmpPath := state.TmpPath
	seedWatchdogSegmentForClose(t, state, 5.0)
	state.SegmentTransitionAudioSwitch = true
	state.SegmentTransitionRollback = true
	state.SegmentVideoTSCorrections = 1

	host := newWatchdogTestHost()
	host.sc = sc
	host.segState = state

	if !maybeCloseDoomedTransitionSegment(time.Now(), host, state) {
		t.Fatalf("watchdog must soft-close doomed dirty transition segment")
	}
	if len(host.hardReasons) != 0 {
		t.Fatalf("soft transition close must not request hard reconnect, got %v", host.hardReasons)
	}
	if state.Ctx != nil {
		t.Fatalf("segment context must be closed after soft transition abort")
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("soft transition close must arm discontinuity")
	}
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("soft transition close must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, ".tmp")); !os.IsNotExist(err) {
		t.Fatalf("soft transition close must not publish final file by generic suffix trim, err=%v", err)
	}

	out := logBuf.String()
	if !strings.Contains(out, "closing doomed transition segment") {
		t.Fatalf("expected watchdog soft-close log, got: %q", out)
	}
}
