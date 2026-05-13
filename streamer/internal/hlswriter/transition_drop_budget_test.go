package hlswriter

import (
	"os"
	"testing"
	"time"
)

func TestCloseCurrentSegmentRequestsHardReconnectAfterTransitionDropBudgetExhausted(t *testing.T) {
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
	if !state.NeedInputHardReconnect {
		t.Fatalf("transition-drop budget exhaustion must request hard reconnect")
	}
	if state.NeedInputHardReconnectInfo == "" {
		t.Fatalf("NeedInputHardReconnectInfo must describe the transition-drop budget")
	}
	if state.PendingAudioSwitchTransition {
		t.Fatalf("budget-exhausted drop must stop soft transition recovery")
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("transition drop must keep discontinuity armed")
	}
}

func TestCloseCurrentSegmentRequestsHardReconnectAfterTransitionRecoveryStall(t *testing.T) {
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
	if !state.NeedInputHardReconnect {
		t.Fatalf("stalled transition recovery must request hard reconnect")
	}
	if state.NeedInputHardReconnectInfo == "" {
		t.Fatalf("NeedInputHardReconnectInfo must describe the transition recovery stall")
	}
	if state.PendingAudioSwitchTransition {
		t.Fatalf("stalled transition recovery must stop soft transition recovery")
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

func TestCloseCurrentSegmentRequestsHardReconnectDuringRecentAudioSwitchBudgetExhaustion(t *testing.T) {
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
	if !state.NeedInputHardReconnect {
		t.Fatalf("recent audio-switch budget exhaustion must request hard reconnect")
	}
	if state.NeedInputHardReconnectInfo == "" {
		t.Fatalf("NeedInputHardReconnectInfo must describe the transition-drop budget")
	}
	if state.PendingAudioSwitchTransition {
		t.Fatalf("budget-exhausted audio-switch recovery must stop soft transition recovery")
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("transition drop must keep discontinuity armed")
	}
}

func TestCloseCurrentSegmentRequestsHardReconnectAfterRepeatedShortDrops(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 300.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 0.04, false)
	state.RepeatedSegmentDropStreak = transitionDropReconnectAfter - 1
	state.RepeatedSegmentDropSince = time.Now().Add(-5 * time.Second)
	state.LastRepeatedSegmentDrop = time.Now().Add(-time.Second)

	CloseCurrentSegment(state, sc, 300.04)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("budget-exhausted short segment drop must remove temp file, err=%v", err)
	}
	if !state.NeedInputHardReconnect {
		t.Fatalf("repeated short segment drops must request hard reconnect")
	}
	if state.NeedInputHardReconnectInfo == "" {
		t.Fatalf("NeedInputHardReconnectInfo must describe repeated segment drops")
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("short drop must keep discontinuity armed")
	}
}
