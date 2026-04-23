package streamtranscode

import (
	"testing"
	"time"

	"github.com/asticode/go-astiav"
)

type transcodeRuntimeStub struct {
	uid string
}

func (r transcodeRuntimeStub) StreamUID() string {
	return r.uid
}

func (transcodeRuntimeStub) RequestInputReconnectHard(string) {}

func (transcodeRuntimeStub) ReconnectRequested() bool {
	return false
}

func TestShouldReportTranscodeNoOutput(t *testing.T) {
	now := time.Now()
	threshold := 30 * time.Second
	warnInterval := 10 * time.Second

	tests := []struct {
		name          string
		noOutputSince time.Time
		lastWarnAt    time.Time
		wantReport    bool
	}{
		{
			name:          "report when no output after threshold",
			noOutputSince: now.Add(-35 * time.Second),
			lastWarnAt:    time.Time{},
			wantReport:    true,
		},
		{
			name:          "do not report before threshold",
			noOutputSince: now.Add(-5 * time.Second),
			lastWarnAt:    time.Time{},
			wantReport:    false,
		},
		{
			name:          "do not report when warn was recently emitted",
			noOutputSince: now.Add(-60 * time.Second),
			lastWarnAt:    now.Add(-5 * time.Second),
			wantReport:    false,
		},
		{
			name:          "do not report without no-output window",
			noOutputSince: time.Time{},
			lastWarnAt:    time.Time{},
			wantReport:    false,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got, _ := shouldReportTranscodeNoOutput(
				now,
				testCase.noOutputSince,
				testCase.lastWarnAt,
				threshold,
				warnInterval,
			)
			if got != testCase.wantReport {
				t.Fatalf("shouldReportTranscodeNoOutput() = %v, want %v", got, testCase.wantReport)
			}
		})
	}
}

func TestConsumeWaitingForKeyframeDropsNonKeyPacket(t *testing.T) {
	w := &streamWorker{
		s: &StreamState{
			CachedMediaType: astiav.MediaTypeVideo,
			CachedCodecID:   astiav.CodecIDH264,
		},
		waitingForKeyframe: true,
	}
	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatal("AllocPacket() returned nil")
	}
	defer pkt.Free()

	drop := w.consumeWaitingForKeyframe(pkt, "")
	if !drop {
		t.Fatal("consumeWaitingForKeyframe() must drop non-key packet while waiting")
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.waitingForKeyframe {
		t.Fatal("waitingForKeyframe must remain true after non-key drop")
	}
	if w.forceKeyframe || w.flushDecoder {
		t.Fatal("forceKeyframe/flushDecoder must not toggle on non-key drop")
	}
}

func TestConsumeWaitingForKeyframeResumesOnKeyPacket(t *testing.T) {
	w := &streamWorker{
		s: &StreamState{
			CachedMediaType: astiav.MediaTypeVideo,
			CachedCodecID:   astiav.CodecIDH264,
		},
		waitingForKeyframe: true,
	}
	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatal("AllocPacket() returned nil")
	}
	defer pkt.Free()
	pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagKey))

	drop := w.consumeWaitingForKeyframe(pkt, "")
	if drop {
		t.Fatal("consumeWaitingForKeyframe() must not drop key packet")
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.waitingForKeyframe {
		t.Fatal("waitingForKeyframe must clear on key packet")
	}
	if !w.forceKeyframe || !w.flushDecoder {
		t.Fatal("forceKeyframe/flushDecoder must be armed on key packet")
	}
}

func TestMarkStopTimedOutPreservesRuntimePointerForStillRunningWorker(t *testing.T) {
	runtime := transcodeRuntimeStub{uid: "stream-test"}
	w := &streamWorker{r: runtime}

	w.markStopTimedOut()

	if !w.hasStopTimedOut() {
		t.Fatal("worker must record stop timeout")
	}
	if got := streamUID(nil, w.r); got != "stream-test" {
		t.Fatalf("runtime pointer must stay available for still-running worker, got uid=%q", got)
	}
}
