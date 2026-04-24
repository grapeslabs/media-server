package packet

import (
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"
)

func TestVideoBaseTimestampPrefersDtsThenPts(t *testing.T) {
	if got := videoBaseTimestamp(100, 200); got != 200 {
		t.Fatalf("videoBaseTimestamp(pts=100,dts=200)=%d, want 200", got)
	}
	if got := videoBaseTimestamp(100, -1); got != 100 {
		t.Fatalf("videoBaseTimestamp(pts=100,dts=-1)=%d, want 100", got)
	}
	if got := videoBaseTimestamp(-1, -1); got != -1 {
		t.Fatalf("videoBaseTimestamp(pts=-1,dts=-1)=%d, want -1", got)
	}
}

func TestSynthesizeVideoBaseFromWallTracksElapsed(t *testing.T) {
	seg := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{StreamUID: "uid_missing_ts"}
	idx := 0
	t0 := time.Unix(1000, 0)

	b0 := synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0, 3000)
	if b0 != 0 {
		t.Fatalf("first synthesized base=%d, want 0", b0)
	}

	b1 := synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0.Add(50*time.Millisecond), 3000)
	if b1 != 4500 {
		t.Fatalf("second synthesized base=%d, want 4500 (50ms at 90kHz)", b1)
	}

	b2 := synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0.Add(100*time.Millisecond), 3000)
	if b2 != 9000 {
		t.Fatalf("third synthesized base=%d, want 9000", b2)
	}
}

func TestSynthesizeVideoBaseFromWallUsesFallbackStepWhenNoElapsed(t *testing.T) {
	seg := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{StreamUID: "uid_missing_ts_same_time"}
	idx := 1
	t0 := time.Unix(2000, 0)

	_ = synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0, 3000)
	b1 := synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0, 3000)
	if b1 != 3000 {
		t.Fatalf("synthesized base with zero elapsed=%d, want fallback step 3000", b1)
	}
}

func TestSynthesizeVideoBaseFromWallShortBurstStaysBoundedAndMonotonic(t *testing.T) {
	seg := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{StreamUID: "uid_missing_ts_short_burst"}
	idx := 2
	t0 := time.Unix(5000, 0)

	values := []int64{
		synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0, 3000),
		synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0.Add(20*time.Millisecond), 3000),
		synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0.Add(40*time.Millisecond), 3000),
	}
	for i := 1; i < len(values); i++ {
		if values[i] <= values[i-1] {
			t.Fatalf("step=%d value=%d previous=%d: synthesized base must be monotonic", i, values[i], values[i-1])
		}
	}
	if seg.PendingDiscontinuity {
		t.Fatalf("short no-TS bursts must not arm discontinuity")
	}
	if seg.NeedInputReconnect {
		t.Fatalf("short no-TS bursts must not arm reconnect")
	}
	if seg.NoTSVideoStreak[idx] != int64(len(values)) {
		t.Fatalf("NoTSVideoStreak[%d] = %d, want %d", idx, seg.NoTSVideoStreak[idx], len(values))
	}
	if seg.NoTSVideoFirstAt[idx].IsZero() {
		t.Fatalf("NoTSVideoFirstAt[%d] must be tracked", idx)
	}
}

func TestClearNoTSVideoState(t *testing.T) {
	seg := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{StreamUID: "uid_clear_missing_ts"}
	idx := 7
	t0 := time.Unix(3000, 0)

	_ = synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0, 3000)
	clearNoTSVideoState(seg, idx)

	if seg.NoTSVideoLastBase != nil {
		if _, ok := seg.NoTSVideoLastBase[idx]; ok {
			t.Fatalf("NoTSVideoLastBase index %d not cleared", idx)
		}
	}
	if seg.NoTSVideoLastWall != nil {
		if _, ok := seg.NoTSVideoLastWall[idx]; ok {
			t.Fatalf("NoTSVideoLastWall index %d not cleared", idx)
		}
	}
	if seg.NoTSVideoLastLog != nil {
		if _, ok := seg.NoTSVideoLastLog[idx]; ok {
			t.Fatalf("NoTSVideoLastLog index %d not cleared", idx)
		}
	}
	if seg.NoTSVideoStreak != nil {
		if _, ok := seg.NoTSVideoStreak[idx]; ok {
			t.Fatalf("NoTSVideoStreak index %d not cleared", idx)
		}
	}
	if seg.NoTSVideoFirstAt != nil {
		if _, ok := seg.NoTSVideoFirstAt[idx]; ok {
			t.Fatalf("NoTSVideoFirstAt index %d not cleared", idx)
		}
	}
}

func TestSynthesizeVideoBaseFromWallSkipsWarnStampInWallclockMode(t *testing.T) {
	seg := &hlswriter.SegmentState{
		PreferWallclockVideoTS: true,
	}
	sc := &config.StreamConfig{StreamUID: "uid_wallclock_mode"}
	idx := 9
	t0 := time.Unix(4000, 0)

	_ = synthesizeVideoBaseFromWall(seg, sc, idx, 1, 90000, t0, 3000)
	if seg.NoTSVideoLastLog != nil {
		if _, ok := seg.NoTSVideoLastLog[idx]; ok {
			t.Fatalf("NoTSVideoLastLog must not be updated in wall-clock mode")
		}
	}
}
