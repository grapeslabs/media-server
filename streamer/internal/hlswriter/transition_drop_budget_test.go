package hlswriter

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestCloseCurrentSegmentEscalatesReconnectAfterTransitionDropBudgetExhausted(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 200.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentTransitionAudioSwitch = true
	state.SegmentFirstVideoHasParamSets = false
	state.TransitionDropStreak = transitionDropReconnectAfter - 1
	state.TransitionDropSince = time.Now().Add(-5 * time.Second)
	state.LastCompletedAt = time.Now().Add(-5 * time.Second)

	CloseCurrentSegment(state, sc, 204.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("budget-exhausted transition drop must remove temp file, err=%v", err)
	}
	if !state.NeedInputReconnect {
		t.Fatalf("transition-drop streak exhaustion must arm reconnect")
	}
	if !strings.Contains(state.NeedInputReconnectInfo, "transition drop budget exhausted") {
		t.Fatalf("unexpected reconnect reason: %q", state.NeedInputReconnectInfo)
	}
	if state.PendingAudioSwitchTransition {
		t.Fatalf("budget-exhausted drop must stop re-arming transition loop")
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("transition drop must keep discontinuity armed")
	}
}

func TestCloseCurrentSegmentEscalatesReconnectAfterTransitionRecoveryStall(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 240.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentTransitionAudioSwitch = true
	state.SegmentFirstVideoHasParamSets = false
	state.TransitionDropStreak = 1
	state.TransitionDropSince = time.Now().Add(-2 * time.Second)
	state.LastCompletedAt = time.Now().Add(-PublishedProgressTimeout(sc) - time.Second)

	CloseCurrentSegment(state, sc, 244.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("stalled transition drop must remove temp file, err=%v", err)
	}
	if !state.NeedInputReconnect {
		t.Fatalf("stalled transition recovery must arm reconnect")
	}
	if !strings.Contains(state.NeedInputReconnectInfo, "transition recovery stalled") {
		t.Fatalf("unexpected reconnect reason: %q", state.NeedInputReconnectInfo)
	}
	if state.PendingAudioSwitchTransition {
		t.Fatalf("stalled transition recovery must stop re-arming transition loop")
	}
}

func TestCloseCurrentSegmentKeepsSoftRecoveryDuringRecentAudioSwitchStallWindow(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 260.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentTransitionAudioSwitch = true
	state.SegmentFirstVideoHasParamSets = false
	state.TransitionDropStreak = 1
	state.TransitionDropSince = time.Now().Add(-2 * time.Second)
	state.LastCompletedAt = time.Now().Add(-PublishedProgressTimeout(sc) - 5*time.Second)
	state.LastAudioCodecSwitchAt = time.Now().Add(-10 * time.Second)
	state.AudioCodecFlapSuppressUntil = time.Now().Add(10 * time.Second)

	CloseCurrentSegment(state, sc, 264.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("soft transition drop must remove temp file, err=%v", err)
	}
	if state.NeedInputReconnect {
		t.Fatalf("recent audio-switch recovery must stay soft, got reconnect info=%q", state.NeedInputReconnectInfo)
	}
	if !state.PendingAudioSwitchTransition {
		t.Fatalf("soft audio-switch recovery must keep transition re-armed")
	}
}

func TestCloseCurrentSegmentKeepsSoftRecoveryDuringRecentAudioSwitchBudgetExhaustion(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 280.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentTransitionAudioSwitch = true
	state.SegmentFirstVideoHasParamSets = false
	state.TransitionDropStreak = transitionDropReconnectAfter - 1
	state.TransitionDropSince = time.Now().Add(-5 * time.Second)
	state.LastCompletedAt = time.Now().Add(-5 * time.Second)
	state.LastAudioCodecSwitchAt = time.Now().Add(-10 * time.Second)

	CloseCurrentSegment(state, sc, 284.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("soft budget-exhausted transition drop must remove temp file, err=%v", err)
	}
	if state.NeedInputReconnect {
		t.Fatalf("recent audio-switch recovery must stay soft on drop-budget exhaustion, got reconnect info=%q", state.NeedInputReconnectInfo)
	}
	if !state.PendingAudioSwitchTransition {
		t.Fatalf("soft budget-exhausted recovery must keep transition re-armed")
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("transition drop must keep discontinuity armed")
	}
}
