package streamrunner

import (
	"testing"
	"time"

	"github.com/asticode/go-astiav"
)

func TestShouldPaceInput(t *testing.T) {
	if shouldPaceInput("rtsp://example.local/live") {
		t.Fatalf("rtsp input must not be paced")
	}
	if shouldPaceInput("rtsps://example.local/live") {
		t.Fatalf("rtsps input must not be paced")
	}
	if !shouldPaceInput("http://example.local/live.ts") {
		t.Fatalf("http input must be paced")
	}
	if !shouldPaceInput("file:///var/data/loop.ts") {
		t.Fatalf("file input must be paced")
	}
}

func TestInputPacerDelayForAheadMediaTime(t *testing.T) {
	p := newInputPacer("http://example.local/live.ts")
	t0 := time.Unix(1700, 0)

	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 0, t0); d != 0 {
		t.Fatalf("first packet delay=%s, want 0", d)
	}
	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 1, t0); d != time.Second {
		t.Fatalf("second packet delay=%s, want 1s", d)
	}
}

func TestInputPacerPromotesClockFromAudioToVideo(t *testing.T) {
	p := newInputPacer("http://example.local/live.ts")
	t0 := time.Unix(1800, 0)

	if d := p.delayForMediaTime(1, astiav.MediaTypeAudio, 0, t0); d != 0 {
		t.Fatalf("audio anchor delay=%s, want 0", d)
	}
	if d := p.delayForMediaTime(1, astiav.MediaTypeAudio, 1, t0); d != time.Second {
		t.Fatalf("audio pacing delay=%s, want 1s", d)
	}
	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 50, t0); d != 0 {
		t.Fatalf("video promotion must reanchor delay=%s, want 0", d)
	}
	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 51, t0); d != time.Second {
		t.Fatalf("video pacing delay after promotion=%s, want 1s", d)
	}
}

func TestInputPacerResetsOnLargeJumpOrLag(t *testing.T) {
	p := newInputPacer("http://example.local/live.ts")
	t0 := time.Unix(1900, 0)

	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 100, t0); d != 0 {
		t.Fatalf("anchor delay=%s, want 0", d)
	}
	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 101, t0.Add(500*time.Millisecond)); d != 500*time.Millisecond {
		t.Fatalf("expected half-second pace, got %s", d)
	}
	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 80, t0.Add(time.Second)); d != 0 {
		t.Fatalf("large backward jump must reanchor delay=%s, want 0", d)
	}

	p.reset()
	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 0, t0); d != 0 {
		t.Fatalf("anchor delay=%s, want 0", d)
	}
	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 1, t0.Add(7*time.Second)); d != 0 {
		t.Fatalf("lag reset must return 0 delay, got %s", d)
	}
}

func TestInputPacerCapsSingleDelay(t *testing.T) {
	p := newInputPacer("http://example.local/live.ts")
	t0 := time.Unix(2000, 0)

	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 0, t0); d != 0 {
		t.Fatalf("anchor delay=%s, want 0", d)
	}
	if d := p.delayForMediaTime(0, astiav.MediaTypeVideo, 7, t0); d != inputPacerMaxSingleDelay {
		t.Fatalf("capped delay=%s, want %s", d, inputPacerMaxSingleDelay)
	}
}
