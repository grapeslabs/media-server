package rtsp

import (
	"errors"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
)

func TestIsQueueFullWriteError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "write queue full", err: errors.New("write queue is full"), want: true},
		{name: "queue full generic", err: errors.New("Queue is Full"), want: true},
		{name: "other", err: errors.New("connection reset by peer"), want: false},
	}

	for _, tc := range tests {
		if got := isQueueFullWriteError(tc.err); got != tc.want {
			t.Fatalf("%s: expected %v, got %v", tc.name, tc.want, got)
		}
	}
}

func TestSessionKickPendingDedup(t *testing.T) {
	h := &ServerHandler{}
	s := &gortsplib.ServerSession{}

	if !h.markSessionKickPending(s) {
		t.Fatal("first kick marker must succeed")
	}
	if h.markSessionKickPending(s) {
		t.Fatal("second kick marker must be suppressed by cooldown")
	}

	h.clearSessionKickPending(s)
	if !h.markSessionKickPending(s) {
		t.Fatal("kick marker must succeed again after clear")
	}
}

func TestOnStreamWriteErrorNilSafe(t *testing.T) {
	h := &ServerHandler{}

	h.OnStreamWriteError(nil)
	h.OnStreamWriteError(&gortsplib.ServerHandlerOnStreamWriteErrorCtx{})
	h.OnStreamWriteError(&gortsplib.ServerHandlerOnStreamWriteErrorCtx{
		Error: errors.New("write queue is full"),
	})
}

func TestNoteSlowClientBackpressureDisconnectsOnlyAfterGrace(t *testing.T) {
	h := &ServerHandler{}
	s := &gortsplib.ServerSession{}
	now := time.Now()

	// Keep queue-full events continuous (no idle reset), but younger than grace window.
	for i := 0; i < slowClientMinEventsBeforeDisconnect-1; i++ {
		ts := now.Add(time.Duration(i) * (slowClientDisconnectAfter / slowClientMinEventsBeforeDisconnect))
		_, _, shouldDisconnect := h.noteSlowClientBackpressure(s, ts)
		if shouldDisconnect {
			t.Fatal("must not disconnect before grace period elapses")
		}
	}

	// Final event arrives past grace window, still without long idle gap.
	state, _, shouldDisconnect := h.noteSlowClientBackpressure(s, now.Add(slowClientDisconnectAfter))
	if !shouldDisconnect {
		t.Fatal("must disconnect after persistent queue-full events past grace period")
	}
	if state.Events < slowClientMinEventsBeforeDisconnect {
		t.Fatalf("expected at least %d events, got %d", slowClientMinEventsBeforeDisconnect, state.Events)
	}
}

func TestNoteSlowClientBackpressureResetsAfterIdle(t *testing.T) {
	h := &ServerHandler{}
	s := &gortsplib.ServerSession{}
	now := time.Now()

	for i := 0; i < 10; i++ {
		h.noteSlowClientBackpressure(s, now.Add(time.Duration(i)*time.Second))
	}

	// Ensure the gap is measured from the last event, not from the first one.
	last := now.Add(9 * time.Second)
	state, _, shouldDisconnect := h.noteSlowClientBackpressure(s, last.Add(slowClientResetAfterIdle+time.Second))
	if shouldDisconnect {
		t.Fatal("must not disconnect after idle reset")
	}
	if state.Events != 1 {
		t.Fatalf("expected fresh state after idle reset, got events=%d", state.Events)
	}
}
