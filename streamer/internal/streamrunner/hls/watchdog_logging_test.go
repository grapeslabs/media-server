package hls

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"

	"github.com/asticode/go-astiav"
)

type watchdogTestHost struct {
	done               chan struct{}
	hlsStop            chan struct{}
	running            bool
	generation         int64
	segState           *hlswriter.SegmentState
	sc                 *config.StreamConfig
	tryLock            bool
	writerProgressNs   int64
	reconnectRequested bool
	hlsQueueUsed       int
	hlsQueueCap        int
	transWorkers       int
	transQueueUsed     int
	transQueueCap      int
	hardReasons        []string
}

func newWatchdogTestHost() *watchdogTestHost {
	return &watchdogTestHost{
		done:     make(chan struct{}),
		hlsStop:  make(chan struct{}),
		running:  true,
		tryLock:  true,
		segState: &hlswriter.SegmentState{},
		sc:       &config.StreamConfig{StreamUID: "watchdog_uid"},
	}
}

func (h *watchdogTestHost) DoneChan() <-chan struct{} { return h.done }

func (h *watchdogTestHost) HLSStopChan() <-chan struct{} { return h.hlsStop }

func (h *watchdogTestHost) IsRunning() bool { return h.running }

func (h *watchdogTestHost) GenerationValue() int64 { return h.generation }

func (h *watchdogTestHost) HlsSegmentState() *hlswriter.SegmentState { return h.segState }

func (h *watchdogTestHost) StreamConfig() *config.StreamConfig { return h.sc }

func (h *watchdogTestHost) TryLockHLSWrite() bool { return h.tryLock }

func (h *watchdogTestHost) UnlockHLSWrite() {}

func (h *watchdogTestHost) WriterProgressNs() int64 { return h.writerProgressNs }

func (h *watchdogTestHost) ReconnectRequested() bool { return h.reconnectRequested }

func (h *watchdogTestHost) RequestInputReconnectHard(reason string) {
	h.hardReasons = append(h.hardReasons, reason)
}

func (h *watchdogTestHost) HLSQueueStats() (used int, cap int) {
	return h.hlsQueueUsed, h.hlsQueueCap
}

func (h *watchdogTestHost) TranscodeWorkerStats() (workers int, queueUsed int, queueCap int) {
	return h.transWorkers, h.transQueueUsed, h.transQueueCap
}

func withCapturedWatchdogLogs(t *testing.T) (*bytes.Buffer, func()) {
	t.Helper()

	var buf bytes.Buffer
	prevWriter := log.Writer()
	prevFlags := log.Flags()
	prevPrefix := log.Prefix()
	prevLevel := logging.GetLevel()

	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	logging.SetLevel(logging.LevelDebug)

	return &buf, func() {
		log.SetOutput(prevWriter)
		log.SetFlags(prevFlags)
		log.SetPrefix(prevPrefix)
		logging.SetLevel(prevLevel)
	}
}

func TestWatchdogNoSegmentOutputLogsDiagnosticPayload(t *testing.T) {
	logBuf, restore := withCapturedWatchdogLogs(t)
	defer restore()

	now := time.Now()
	host := newWatchdogTestHost()
	host.writerProgressNs = now.Add(-40 * time.Second).UnixNano()
	host.hlsQueueUsed = 4
	host.hlsQueueCap = 16
	host.transWorkers = 3
	host.transQueueUsed = 5
	host.transQueueCap = 12
	host.segState = &hlswriter.SegmentState{
		StartupWaitSince:     now.Add(-7 * time.Second),
		WaitingForAudioSync:  true,
		WaitingForKeyframe:   true,
		PendingVideo:         map[int][]*astiav.Packet{0: {new(astiav.Packet), new(astiav.Packet)}},
		PendingAudio:         map[int][]*astiav.Packet{1: {new(astiav.Packet)}},
		LastWriteTime:        now.Add(-41 * time.Second),
		WaitingAudioSince:    now.Add(-7 * time.Second),
		WaitingKeyframeSince: now.Add(-7 * time.Second),
		SegmentPublicationState: hlswriter.SegmentPublicationState{
			LastCompletedAt: now.Add(-36 * time.Second),
		},
	}

	updatedProgress := maybeRequestNoOutputRecovery(now, host, host.segState, now.Add(-35*time.Second))

	if !updatedProgress.Equal(now) {
		t.Fatalf("expected watchdog to advance progress timestamp after forced recovery")
	}
	if len(host.hardReasons) != 1 {
		t.Fatalf("expected one hard reconnect request, got %d", len(host.hardReasons))
	}

	out := logBuf.String()
	if !strings.Contains(out, "HLS watchdog: no segment output progress") {
		t.Fatalf("expected no-output watchdog log, got: %q", out)
	}
	for _, want := range []string{
		"(uid:watchdog_uid)",
		"writer_idle=",
		"startup_wait=",
		"wait_audio_sync=true",
		"wait_keyframe=true",
		"pending_video=2",
		"pending_audio=1",
		"hls_q=4/16",
		"trans_workers=3",
		"trans_q=5/12",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected watchdog log to contain %q, got: %q", want, out)
		}
	}

	reason := host.hardReasons[0]
	for _, want := range []string{
		"watchdog no segment output progress",
		"writer_idle=",
		"startup_wait=",
		"wait_audio_sync=true",
		"wait_keyframe=true",
		"pending_video=2",
		"pending_audio=1",
		"hls_q=4/16",
		"trans_workers=3",
		"trans_q=5/12",
	} {
		if !strings.Contains(reason, want) {
			t.Fatalf("expected reconnect reason to contain %q, got: %q", want, reason)
		}
	}
}

func TestWatchdogLockHangRequestsHardReconnectReason(t *testing.T) {
	now := time.Now()
	host := newWatchdogTestHost()
	host.tryLock = false

	updatedLock := maybeRequestLockHangRecovery(now, host, host.segState, now.Add(-46*time.Second))

	if !updatedLock.Equal(now) {
		t.Fatalf("expected watchdog to reset lock timer after hard reconnect")
	}
	if len(host.hardReasons) != 1 {
		t.Fatalf("expected one hard reconnect request, got %d", len(host.hardReasons))
	}
	if !strings.Contains(host.hardReasons[0], "watchdog lock hang") {
		t.Fatalf("expected lock hang reconnect reason, got %q", host.hardReasons[0])
	}
}

func TestWatchdogLockHangDoesNotCloseSegmentFileOutsideWriterLock(t *testing.T) {
	now := time.Now()
	host := newWatchdogTestHost()
	host.tryLock = false
	tmpFile, err := os.CreateTemp(t.TempDir(), "watchdog-segment-*.tmp")
	if err != nil {
		t.Fatalf("CreateTemp() failed: %v", err)
	}
	defer tmpFile.Close()

	host.segState = &hlswriter.SegmentState{File: tmpFile}

	_ = maybeRequestLockHangRecovery(now, host, host.segState, now.Add(-46*time.Second))

	if _, err := tmpFile.Write([]byte("still-open")); err != nil {
		t.Fatalf("watchdog must not close segment file outside writer lock: %v", err)
	}
}
