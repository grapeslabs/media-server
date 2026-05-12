package streamrunner

import (
	"testing"
	"time"
)

func TestReconnectControllerDelayCurve(t *testing.T) {
	now := time.Unix(1000, 0)
	c := newReconnectController()

	c.noteFailure(now)

	want := []time.Duration{
		0,
		500 * time.Millisecond,
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		32 * time.Second,
		64 * time.Second,
		128 * time.Second,
		256 * time.Second,
		512 * time.Second,
		1024 * time.Second,
		2048 * time.Second,
		3600 * time.Second,
		3600 * time.Second,
	}

	for i, w := range want {
		if got := c.currentDelay(); got != w {
			t.Fatalf("step %d: delay=%s, want %s", i+1, got, w)
		}
		c.noteOpenFailure(now)
	}
}

func TestReconnectControllerRapidStreakTriggersHard(t *testing.T) {
	t0 := time.Unix(2000, 0)
	c := newReconnectController()

	c.noteFailure(t0)
	c.markReconnectSuccess(t0.Add(100 * time.Millisecond))

	c.noteFailure(t0.Add(1 * time.Second))
	if c.rapidCount() != 1 {
		t.Fatalf("rapid streak must be 1, got %d", c.rapidCount())
	}
	c.markReconnectSuccess(t0.Add(1100 * time.Millisecond))

	c.noteFailure(t0.Add(2 * time.Second))
	if c.rapidCount() != 2 {
		t.Fatalf("rapid streak must be 2, got %d", c.rapidCount())
	}
	c.markReconnectSuccess(t0.Add(2100 * time.Millisecond))

	c.noteFailure(t0.Add(3 * time.Second))
	if c.rapidCount() != 3 {
		t.Fatalf("rapid streak must be 3, got %d", c.rapidCount())
	}
	if !c.shouldHardReconnect() {
		t.Fatalf("expected hard reconnect on rapid streak 3")
	}
}

func TestReconnectControllerResetsAfterStabilityWindow(t *testing.T) {
	t0 := time.Unix(3000, 0)
	c := newReconnectController()
	c.noteFailure(t0)
	c.noteOpenFailure(t0.Add(1 * time.Second))

	if c.attemptCount() < 2 {
		t.Fatalf("attempt counter must grow before reset")
	}

	resetAt := t0.Add(reconnectStableResetWindow + time.Second)
	if !c.maybeResetForStability(resetAt) {
		t.Fatalf("expected stability reset")
	}
	if c.attemptCount() != 0 {
		t.Fatalf("attempt counter must be reset, got %d", c.attemptCount())
	}
	if c.rapidCount() != 0 {
		t.Fatalf("rapid streak must be reset, got %d", c.rapidCount())
	}
}

func TestReconnectControllerBoundsOpenFailureWarnings(t *testing.T) {
	t0 := time.Unix(3500, 0)
	c := newReconnectController()

	if ok, suppressed := c.shouldWarnOpenFailure(t0); !ok || suppressed != 0 {
		t.Fatalf("first open failure must warn without suppressed count: ok=%t suppressed=%d", ok, suppressed)
	}
	if ok, suppressed := c.shouldWarnOpenFailure(t0.Add(time.Minute)); ok || suppressed != 0 {
		t.Fatalf("second open failure inside interval must be suppressed: ok=%t suppressed=%d", ok, suppressed)
	}
	if ok, suppressed := c.shouldWarnOpenFailure(t0.Add(2 * time.Minute)); ok || suppressed != 0 {
		t.Fatalf("third open failure inside interval must be suppressed: ok=%t suppressed=%d", ok, suppressed)
	}
	if ok, suppressed := c.shouldWarnOpenFailure(t0.Add(reconnectOpenFailureWarnInterval + time.Second)); !ok || suppressed != 2 {
		t.Fatalf("open failure after interval must warn with suppressed count: ok=%t suppressed=%d", ok, suppressed)
	}

	c.markReconnectSuccess(t0.Add(reconnectOpenFailureWarnInterval + 2*time.Second))
	if ok, suppressed := c.shouldWarnOpenFailure(t0.Add(reconnectOpenFailureWarnInterval + 3*time.Second)); !ok || suppressed != 0 {
		t.Fatalf("success must reset open failure warning state: ok=%t suppressed=%d", ok, suppressed)
	}
}

func TestReconnectDelayWithJitterBounds(t *testing.T) {
	base := 10 * time.Second
	now := time.Unix(4000, 123)
	got := reconnectDelayWithJitter(base, now)
	min := base - base/5
	max := base + base/5
	if got < min || got > max {
		t.Fatalf("jittered delay out of bounds: got=%s range=[%s,%s]", got, min, max)
	}
}

func TestReconnectFirstReadFailureSpreadDelay(t *testing.T) {
	if got := reconnectFirstReadFailureSpreadDelay("uid-a", "read-frame-failure", false, 1); got < reconnectFirstReadFailureSpreadMin || got > reconnectFirstReadFailureSpreadMax {
		t.Fatalf("unexpected spread delay bounds: got=%s range=[%s,%s]", got, reconnectFirstReadFailureSpreadMin, reconnectFirstReadFailureSpreadMax)
	}
	if got := reconnectFirstReadFailureSpreadDelay("uid-a", "read-frame-failure", false, 1); got != reconnectFirstReadFailureSpreadDelay("uid-a", "read-frame-failure", false, 1) {
		t.Fatalf("expected deterministic delay for same uid")
	}
	if got := reconnectFirstReadFailureSpreadDelay("uid-a", "request", false, 1); got != 0 {
		t.Fatalf("expected no spread for non read-frame trigger, got %s", got)
	}
	if got := reconnectFirstReadFailureSpreadDelay("uid-a", "read-frame-failure", true, 1); got != 0 {
		t.Fatalf("expected no spread for hard reconnect, got %s", got)
	}
	if got := reconnectFirstReadFailureSpreadDelay("uid-a", "read-frame-failure", false, 2); got != 0 {
		t.Fatalf("expected no spread after first attempt, got %s", got)
	}
}
