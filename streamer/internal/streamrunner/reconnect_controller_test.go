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

	if c.attemptCount() != 1 {
		t.Fatalf("reconnect attempt counter must count the reconnect session, got %d", c.attemptCount())
	}
	if c.reopenAttemptCount() != 1 {
		t.Fatalf("reopen attempt counter must count failed reopen attempts, got %d", c.reopenAttemptCount())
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
	if c.reopenAttemptCount() != 0 {
		t.Fatalf("reopen attempt counter must be reset, got %d", c.reopenAttemptCount())
	}
}

func TestReconnectControllerSeparatesReconnectAndReopenAttempts(t *testing.T) {
	t0 := time.Unix(3500, 0)
	c := newReconnectController()

	c.noteFailure(t0)
	for i := 0; i < 3; i++ {
		c.noteOpenFailure(t0.Add(time.Duration(i+1) * time.Second))
	}

	if c.attemptCount() != 1 {
		t.Fatalf("reconnect attempt counter must stay per session, got %d", c.attemptCount())
	}
	if c.reopenAttemptCount() != 3 {
		t.Fatalf("reopen attempt counter must count failed open attempts, got %d", c.reopenAttemptCount())
	}

	c.markReconnectSuccess(t0.Add(4 * time.Second))
	if c.reopenAttemptCount() != 0 {
		t.Fatalf("reopen attempt counter must reset after reopen success, got %d", c.reopenAttemptCount())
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
