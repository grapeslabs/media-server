package packet

import (
	"testing"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
)

func TestMissingTSEscalationSwitchesToWallclockWithoutReconnect(t *testing.T) {
	idx := 3
	t0 := time.Unix(7000, 0)
	seg := &hlswriter.SegmentState{
		Timeline: map[int]*hlswriter.TimelineState{
			idx: &hlswriter.TimelineState{
				Init: true,
			},
		},
		NoTSVideoStreak: map[int]int64{
			idx: missing_ts_streak_limit - 1,
		},
		NoTSVideoFirstAt: map[int]time.Time{
			idx: t0,
		},
	}
	sc := &config.StreamConfig{StreamUID: "uid_missing_ts_escalation"}

	_ = synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0.Add(100*time.Millisecond), 3000)

	if !seg.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = false, want true")
	}
	if !seg.PreferWallclockVideoTS {
		t.Fatalf("PreferWallclockVideoTS = false, want true")
	}
	if seg.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect = true, want false")
	}
	if seg.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo = %q, want empty", seg.NeedInputReconnectInfo)
	}
	if !seg.Timeline[idx].DiscActive {
		t.Fatalf("timeline discontinuity must be armed on escalation")
	}
	if got := seg.NoTSReconnectLastStreak[idx]; got != missing_ts_streak_limit {
		t.Fatalf("NoTSReconnectLastStreak[%d] = %d, want %d", idx, got, missing_ts_streak_limit)
	}
}

func TestMissingTSEscalationByWindow(t *testing.T) {
	idx := 4
	t0 := time.Unix(7100, 0)
	seg := &hlswriter.SegmentState{
		NoTSVideoFirstAt: map[int]time.Time{
			idx: t0.Add(-missing_ts_window_limit),
		},
	}
	sc := &config.StreamConfig{StreamUID: "uid_missing_ts_window_escalation"}

	_ = synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0, 3000)

	if !seg.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = false, want true")
	}
	if !seg.PreferWallclockVideoTS {
		t.Fatalf("PreferWallclockVideoTS = false, want true")
	}
	if seg.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect = true, want false")
	}
	if seg.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo = %q, want empty", seg.NeedInputReconnectInfo)
	}
}

func TestMissingTSEscalationKeepsExistingReconnectReason(t *testing.T) {
	idx := 5
	t0 := time.Unix(7200, 0)
	seg := &hlswriter.SegmentState{
		NoTSVideoStreak: map[int]int64{
			idx: missing_ts_streak_limit,
		},
		NoTSVideoFirstAt: map[int]time.Time{
			idx: t0,
		},
		SegmentHealthState: hlswriter.SegmentHealthState{
			NeedInputReconnect:     true,
			NeedInputReconnectInfo: "existing reconnect reason",
		},
	}
	sc := &config.StreamConfig{StreamUID: "uid_missing_ts_preserve_reason"}

	_ = synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0.Add(100*time.Millisecond), 3000)

	if seg.NeedInputReconnectInfo != "existing reconnect reason" {
		t.Fatalf("NeedInputReconnectInfo = %q, want existing reconnect reason", seg.NeedInputReconnectInfo)
	}
	if !seg.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = false, want true")
	}
}

func TestMissingTSEscalationCooldownSuppressesReconnectRearm(t *testing.T) {
	idx := 6
	now := time.Unix(7300, 0)
	seg := &hlswriter.SegmentState{
		NoTSVideoStreak: map[int]int64{
			idx: missing_ts_streak_limit - 1,
		},
		NoTSVideoFirstAt: map[int]time.Time{
			idx: now,
		},
		NoTSReconnectSuppressUntil: map[int]time.Time{
			idx: now.Add(10 * time.Second),
		},
		NoTSReconnectLastStreak: map[int]int64{
			idx: 0,
		},
	}

	_ = synthesizeVideoBaseFromWall(seg, &config.StreamConfig{StreamUID: "uid_missing_ts_cooldown"}, idx, 1, 90000, now.Add(50*time.Millisecond), 3000)

	if !seg.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = false, want true")
	}
	if seg.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect = true, want false during cooldown")
	}
	if seg.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo = %q, want empty while cooldown suppresses re-arm", seg.NeedInputReconnectInfo)
	}
}

func TestMissingTSEscalationCooldownRefreshesBookkeepingWithoutReconnect(t *testing.T) {
	idx := 7
	now := time.Unix(7400, 0)
	lastStreak := missing_ts_streak_limit - missing_ts_reconnect_min_new_packets - 1
	seg := &hlswriter.SegmentState{
		NoTSVideoStreak: map[int]int64{
			idx: missing_ts_streak_limit - 1,
		},
		NoTSVideoFirstAt: map[int]time.Time{
			idx: now,
		},
		NoTSReconnectSuppressUntil: map[int]time.Time{
			idx: now.Add(-time.Second),
		},
		NoTSReconnectLastStreak: map[int]int64{
			idx: lastStreak,
		},
	}

	_ = synthesizeVideoBaseFromWall(seg, &config.StreamConfig{StreamUID: "uid_missing_ts_cooldown_rearm"}, idx, 1, 90000, now.Add(50*time.Millisecond), 3000)

	if seg.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect = true, want false after cooldown expires")
	}
	if seg.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo = %q, want empty", seg.NeedInputReconnectInfo)
	}
	wantSuppressUntil := now.Add(50*time.Millisecond + missing_ts_reconnect_rearm_cooldown)
	if got := seg.NoTSReconnectSuppressUntil[idx]; !got.Equal(wantSuppressUntil) {
		t.Fatalf("NoTSReconnectSuppressUntil[%d] = %s, want %s", idx, got.Format(time.RFC3339Nano), wantSuppressUntil.Format(time.RFC3339Nano))
	}
	if got := seg.NoTSReconnectLastStreak[idx]; got != missing_ts_streak_limit {
		t.Fatalf("NoTSReconnectLastStreak[%d] = %d, want %d", idx, got, missing_ts_streak_limit)
	}
}

func TestRuntimeReplayMissingTSChurnDoesNotRearmWithinCooldown(t *testing.T) {
	idx := 8
	now := time.Unix(7500, 0)
	initialStreak := missing_ts_streak_limit - 1
	suppressUntil := now.Add(20 * time.Second)
	seg := &hlswriter.SegmentState{
		Timeline: map[int]*hlswriter.TimelineState{
			idx: {
				Init:         true,
				LastInPts:    90000,
				LastOutPts:   90000,
				LastOutDelta: 3000,
			},
		},
		NoTSVideoStreak: map[int]int64{
			idx: initialStreak,
		},
		NoTSVideoFirstAt: map[int]time.Time{
			idx: now,
		},
		NoTSReconnectSuppressUntil: map[int]time.Time{
			idx: suppressUntil,
		},
		NoTSReconnectLastStreak: map[int]int64{
			idx: initialStreak,
		},
	}

	lastSynthBase := int64(0)
	for step := 0; step < 6; step++ {
		ts := now.Add(time.Duration(step+1) * 150 * time.Millisecond)
		nextSynthBase := synthesizeVideoBaseFromWall(
			seg,
			&config.StreamConfig{StreamUID: "uid_runtime_replay_missing_ts_churn"},
			idx,
			1,
			90000,
			ts,
			3000,
		)

		if nextSynthBase <= lastSynthBase {
			t.Fatalf("step=%d nextSynthBase=%d lastSynthBase=%d: synthesized DTS must stay strictly forward", step, nextSynthBase, lastSynthBase)
		}
		if seg.NeedInputReconnect {
			t.Fatalf("step=%d NeedInputReconnect = true, want false while cooldown is active", step)
		}
		if seg.NeedInputReconnectInfo != "" {
			t.Fatalf("step=%d NeedInputReconnectInfo = %q, want empty while re-arm is suppressed", step, seg.NeedInputReconnectInfo)
		}
		if got := seg.NoTSReconnectSuppressUntil[idx]; !got.Equal(suppressUntil) {
			t.Fatalf("step=%d NoTSReconnectSuppressUntil[%d] = %s, want unchanged %s", step, idx, got.Format(time.RFC3339Nano), suppressUntil.Format(time.RFC3339Nano))
		}
		if got := seg.NoTSReconnectLastStreak[idx]; got != initialStreak {
			t.Fatalf("step=%d NoTSReconnectLastStreak[%d] = %d, want unchanged %d", step, idx, got, initialStreak)
		}

		lastSynthBase = nextSynthBase
	}

	if !seg.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = false, want true when missing-ts churn crosses escalation thresholds")
	}
	if tl := seg.Timeline[idx]; tl == nil || !tl.DiscActive {
		t.Fatalf("timeline discontinuity should remain armed for runtime replay churn scenario")
	}
}

func TestMissingTSEscalationInWallclockModeCooldownSuppressesDiscontinuityRearm(t *testing.T) {
	idx := 9
	now := time.Unix(7600, 0)
	seg := &hlswriter.SegmentState{
		PreferWallclockVideoTS: true,
		NoTSVideoStreak: map[int]int64{
			idx: missing_ts_streak_limit - 1,
		},
		NoTSVideoFirstAt: map[int]time.Time{
			idx: now,
		},
		NoTSReconnectSuppressUntil: map[int]time.Time{
			idx: now.Add(10 * time.Second),
		},
		NoTSReconnectLastStreak: map[int]int64{
			idx: missing_ts_streak_limit - 1,
		},
		Timeline: map[int]*hlswriter.TimelineState{
			idx: {
				Init: true,
			},
		},
	}
	suppressUntil := seg.NoTSReconnectSuppressUntil[idx]
	lastStreak := seg.NoTSReconnectLastStreak[idx]

	_ = synthesizeVideoBaseFromWall(seg, &config.StreamConfig{StreamUID: "uid_missing_ts_wallclock_mode"}, idx, 1, 90000, now.Add(50*time.Millisecond), 3000)

	if seg.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = true, want false while cooldown is active in wall-clock mode")
	}
	if seg.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect = true, want false in wallclock mode")
	}
	if seg.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo = %q, want empty in wallclock mode", seg.NeedInputReconnectInfo)
	}
	if got := seg.NoTSReconnectSuppressUntil[idx]; !got.Equal(suppressUntil) {
		t.Fatalf("NoTSReconnectSuppressUntil[%d] = %s, want unchanged %s", idx, got.Format(time.RFC3339Nano), suppressUntil.Format(time.RFC3339Nano))
	}
	if got := seg.NoTSReconnectLastStreak[idx]; got != lastStreak {
		t.Fatalf("NoTSReconnectLastStreak[%d] = %d, want unchanged %d", idx, got, lastStreak)
	}
}

func TestMissingTSEscalationInWallclockModeDoesNotRearmAfterCooldown(t *testing.T) {
	idx := 10
	now := time.Unix(7700, 0)
	lastStreak := missing_ts_streak_limit - missing_ts_reconnect_min_new_packets - 1
	seg := &hlswriter.SegmentState{
		PreferWallclockVideoTS: true,
		NoTSVideoStreak: map[int]int64{
			idx: missing_ts_streak_limit - 1,
		},
		NoTSVideoFirstAt: map[int]time.Time{
			idx: now,
		},
		NoTSReconnectSuppressUntil: map[int]time.Time{
			idx: now.Add(-time.Second),
		},
		NoTSReconnectLastStreak: map[int]int64{
			idx: lastStreak,
		},
		Timeline: map[int]*hlswriter.TimelineState{
			idx: {
				Init: true,
			},
		},
	}

	callAt := now.Add(50 * time.Millisecond)
	_ = synthesizeVideoBaseFromWall(seg, &config.StreamConfig{StreamUID: "uid_missing_ts_wallclock_mode_rearm"}, idx, 1, 90000, callAt, 3000)

	if seg.PendingDiscontinuity {
		t.Fatalf("PendingDiscontinuity = true, want false after cooldown expiration in wall-clock mode")
	}
	if seg.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect = true, want false in wallclock mode")
	}
	if seg.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo = %q, want empty in wallclock mode", seg.NeedInputReconnectInfo)
	}
	wantSuppressUntil := callAt.Add(missing_ts_reconnect_rearm_cooldown)
	if got := seg.NoTSReconnectSuppressUntil[idx]; !got.Equal(wantSuppressUntil) {
		t.Fatalf("NoTSReconnectSuppressUntil[%d] = %s, want %s", idx, got.Format(time.RFC3339Nano), wantSuppressUntil.Format(time.RFC3339Nano))
	}
	if got := seg.NoTSReconnectLastStreak[idx]; got != missing_ts_streak_limit {
		t.Fatalf("NoTSReconnectLastStreak[%d] = %d, want %d", idx, got, missing_ts_streak_limit)
	}
}

func TestMissingTSEscalationArmsDiscontinuityOnlyOnFirstWallclockEscalation(t *testing.T) {
	idx := 11
	now := time.Unix(7800, 0)
	seg := &hlswriter.SegmentState{
		Timeline: map[int]*hlswriter.TimelineState{
			idx: {
				Init: true,
			},
		},
		NoTSVideoStreak: map[int]int64{
			idx: missing_ts_streak_limit - 1,
		},
		NoTSVideoFirstAt: map[int]time.Time{
			idx: now,
		},
		NoTSReconnectSuppressUntil: map[int]time.Time{},
		NoTSReconnectLastStreak:    map[int]int64{},
	}
	sc := &config.StreamConfig{StreamUID: "uid_missing_ts_wallclock_one_shot"}

	firstAt := now.Add(100 * time.Millisecond)
	_ = synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, firstAt, 3000)

	if !seg.PendingDiscontinuity {
		t.Fatalf("first escalation must arm discontinuity")
	}
	if !seg.PreferWallclockVideoTS {
		t.Fatalf("first escalation must enable wall-clock mode")
	}

	// Simulate segment publish consuming the pending marker, then continue missing-TS churn
	// after cooldown with enough new packets to satisfy previous re-arm gates.
	seg.PendingDiscontinuity = false
	lastRearm := seg.NoTSReconnectLastStreak[idx]
	seg.NoTSVideoStreak[idx] = lastRearm + missing_ts_reconnect_min_new_packets - 1
	seg.NoTSReconnectSuppressUntil[idx] = now.Add(-time.Second)

	secondAt := now.Add(40 * time.Second)
	_ = synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, secondAt, 3000)

	if seg.PendingDiscontinuity {
		t.Fatalf("wall-clock mode must not re-arm discontinuity during persistent missing-TS churn")
	}
}
