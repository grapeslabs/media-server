package hls

import (
	"strings"
	"testing"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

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
