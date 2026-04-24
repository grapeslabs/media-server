package packet

import (
	"testing"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
)

type runtimeReplayMuxProgress struct {
	lastPts int64
	lastDts int64
}

func runRuntimeReplayBoundaryStep(
	t *testing.T,
	streams map[int]*StreamState,
	streamIdx int,
	segState *hlswriter.SegmentState,
	sc *config.StreamConfig,
	now time.Time,
	base int64,
	progress *runtimeReplayMuxProgress,
) (bool, bool) {
	t.Helper()

	pkt := newReconnectBoundaryVideoPacket(t, base, base)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	_, _, timingDiscontinuity, updatedNeedDiscontinuity := applyWritePacketAVSyncPolicy(
		pkt,
		streams[streamIdx],
		segState,
		sc,
		true,
		true,
		false,
		1,
		90000,
		now,
		false,
	)

	nextPts, nextDts := normalizeMuxerTimestamps(pkt.Pts(), pkt.Dts(), progress.lastPts, progress.lastDts, true, 3600)
	if nextDts <= progress.lastDts {
		t.Fatalf("nextDts=%d lastDts=%d: mux DTS must stay strictly monotonic", nextDts, progress.lastDts)
	}
	if nextPts < nextDts {
		t.Fatalf("nextPts=%d nextDts=%d: mux PTS must stay >= DTS", nextPts, nextDts)
	}

	progress.lastPts = nextPts
	progress.lastDts = nextDts
	return timingDiscontinuity, updatedNeedDiscontinuity
}

func driveRuntimeReplayRecoveryToClear(
	t *testing.T,
	streams map[int]*StreamState,
	streamIdx int,
	segState *hlswriter.SegmentState,
	sc *config.StreamConfig,
	activatedAt time.Time,
	progress *runtimeReplayMuxProgress,
) {
	t.Helper()

	tl := segState.Timeline[streamIdx]
	start := activatedAt.Add(timeline_recovery_hold_min + 250*time.Millisecond)
	for i := 0; i < timeline_recovery_hold_packets; i++ {
		base := tl.LastInPts + 3600
		switch i % 4 {
		case 1:
			base = tl.LastInPts + 3300
		case 2:
			base = tl.LastInPts + 3900
		}

		now := start.Add(time.Duration(i) * 12 * time.Millisecond)
		timingDiscontinuity, updatedNeedDiscontinuity := runRuntimeReplayBoundaryStep(
			t,
			streams,
			streamIdx,
			segState,
			sc,
			now,
			base,
			progress,
		)
		if timingDiscontinuity {
			t.Fatalf("step=%d timingDiscontinuity = true, want false while recovery hold converges", i)
		}
		if updatedNeedDiscontinuity {
			t.Fatalf("step=%d updatedNeedDiscontinuity = true, want false while recovery hold converges", i)
		}
		if i < timeline_recovery_hold_packets-1 && !tl.DiscActive {
			t.Fatalf("step=%d DiscActive = false, want true until both recovery hold thresholds are satisfied", i)
		}
	}

	if tl.DiscActive {
		t.Fatalf("DiscActive = true, want false after hold packet and hold time thresholds are met")
	}
	if tl.DiscStablePackets != 0 {
		t.Fatalf("DiscStablePackets = %d, want 0 after recovery clear", tl.DiscStablePackets)
	}
}

func TestRuntimeReplayReconnectBoundaryRecoveryHoldBlocksImmediateReentry(t *testing.T) {
	activatedAt := time.Unix(7900, 0)
	fc, streams, streamIdx, segState := newReconnectBoundaryState(t, activatedAt)
	defer fc.Free()

	sc := &config.StreamConfig{StreamUID: "uid_runtime_replay_recovery_hold_reentry_guard"}
	progress := &runtimeReplayMuxProgress{}
	driveRuntimeReplayRecoveryToClear(t, streams, streamIdx, segState, sc, activatedAt, progress)

	tl := segState.Timeline[streamIdx]
	postRecoveryStart := activatedAt.Add(timeline_recovery_hold_min + 3*time.Second)
	for i := 0; i < 20; i++ {
		base := tl.LastInPts + 3600
		switch i % 5 {
		case 1:
			base = tl.LastInPts + 3100
		case 2:
			base = tl.LastInPts + 4200
		case 3:
			base = tl.LastInPts + 3000
		}

		now := postRecoveryStart.Add(time.Duration(i) * 25 * time.Millisecond)
		timingDiscontinuity, updatedNeedDiscontinuity := runRuntimeReplayBoundaryStep(
			t,
			streams,
			streamIdx,
			segState,
			sc,
			now,
			base,
			progress,
		)

		if timingDiscontinuity {
			t.Fatalf("step=%d timingDiscontinuity = true, want false after recovery marker", i)
		}
		if updatedNeedDiscontinuity {
			t.Fatalf("step=%d updatedNeedDiscontinuity = true, want false after recovery marker", i)
		}
		if tl.DiscActive {
			t.Fatalf("step=%d DiscActive = true, want false (no immediate reconnect-loop re-entry after recovery)", i)
		}
		if segState.NeedInputReconnect {
			t.Fatalf("step=%d NeedInputReconnect = true, want false during stable post-recovery replay window", i)
		}
	}
}

func TestRuntimeReplayReconnectBoundaryRecoveryHoldKeepsMuxForward(t *testing.T) {
	activatedAt := time.Unix(8000, 0)
	fc, streams, streamIdx, segState := newReconnectBoundaryState(t, activatedAt)
	defer fc.Free()

	sc := &config.StreamConfig{StreamUID: "uid_runtime_replay_recovery_hold_monotonic_mux"}
	progress := &runtimeReplayMuxProgress{}
	driveRuntimeReplayRecoveryToClear(t, streams, streamIdx, segState, sc, activatedAt, progress)

	tl := segState.Timeline[streamIdx]
	sequence := []int64{
		3600,
		2500,
		4600,
		3400,
		2800,
		3900,
		3600,
		3200,
		4100,
		3000,
	}

	for i, delta := range sequence {
		now := activatedAt.Add(timeline_recovery_hold_min + 4*time.Second + time.Duration(i)*30*time.Millisecond)
		base := tl.LastInPts + delta
		timingDiscontinuity, updatedNeedDiscontinuity := runRuntimeReplayBoundaryStep(
			t,
			streams,
			streamIdx,
			segState,
			sc,
			now,
			base,
			progress,
		)
		if timingDiscontinuity {
			t.Fatalf("step=%d timingDiscontinuity = true, want false for bounded replay deltas", i)
		}
		if updatedNeedDiscontinuity {
			t.Fatalf("step=%d updatedNeedDiscontinuity = true, want false for bounded replay deltas", i)
		}
		if tl.DiscActive {
			t.Fatalf("step=%d DiscActive = true, want false once recovery hold has cleared", i)
		}
	}
}
