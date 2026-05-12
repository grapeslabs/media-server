package packet

import (
	"math"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
)

const (
	missing_ts_streak_limit              = int64(180)
	missing_ts_window_limit              = 3 * time.Second
	missing_ts_reconnect_rearm_cooldown  = 15 * time.Second
	missing_ts_reconnect_min_new_packets = int64(30)
)

func videoBaseTimestamp(origPts, origDts int64) int64 {
	if origDts >= 0 {
		return origDts
	}
	if origPts >= 0 {
		return origPts
	}
	return -1
}

func ensureNoTSVideoState(segState *hlswriter.SegmentState) {
	if segState == nil {
		return
	}
	if segState.NoTSVideoLastWall == nil {
		segState.NoTSVideoLastWall = make(map[int]time.Time)
	}
	if segState.NoTSVideoLastBase == nil {
		segState.NoTSVideoLastBase = make(map[int]int64)
	}
	if segState.NoTSVideoLastLog == nil {
		segState.NoTSVideoLastLog = make(map[int]time.Time)
	}
	if segState.NoTSVideoStreak == nil {
		segState.NoTSVideoStreak = make(map[int]int64)
	}
	if segState.NoTSVideoFirstAt == nil {
		segState.NoTSVideoFirstAt = make(map[int]time.Time)
	}
	if segState.NoTSReconnectSuppressUntil == nil {
		segState.NoTSReconnectSuppressUntil = make(map[int]time.Time)
	}
	if segState.NoTSReconnectLastStreak == nil {
		segState.NoTSReconnectLastStreak = make(map[int]int64)
	}
}

func clearNoTSVideoState(segState *hlswriter.SegmentState, streamIdx int) {
	if segState == nil {
		return
	}
	if segState.NoTSVideoLastWall != nil {
		delete(segState.NoTSVideoLastWall, streamIdx)
	}
	if segState.NoTSVideoLastBase != nil {
		delete(segState.NoTSVideoLastBase, streamIdx)
	}
	if segState.NoTSVideoLastLog != nil {
		delete(segState.NoTSVideoLastLog, streamIdx)
	}
	if segState.NoTSVideoStreak != nil {
		delete(segState.NoTSVideoStreak, streamIdx)
	}
	if segState.NoTSVideoFirstAt != nil {
		delete(segState.NoTSVideoFirstAt, streamIdx)
	}
}

func synthesizeVideoBaseFromWall(segState *hlswriter.SegmentState, sc *config.StreamConfig, streamIdx int, num, den int64, now time.Time, fallbackStep int64) int64 {
	if segState == nil {
		return -1
	}
	if num == 0 {
		num = 1
	}
	if den == 0 {
		den = 1
	}
	ensureNoTSVideoState(segState)
	streak := segState.NoTSVideoStreak[streamIdx] + 1
	segState.NoTSVideoStreak[streamIdx] = streak
	firstAt, hasFirst := segState.NoTSVideoFirstAt[streamIdx]
	if !hasFirst || firstAt.IsZero() || now.Before(firstAt) {
		firstAt = now
		segState.NoTSVideoFirstAt[streamIdx] = firstAt
	}
	window := now.Sub(firstAt)
	if window < 0 {
		window = 0
	}
	if streak >= missing_ts_streak_limit || window >= missing_ts_window_limit {
		suppressUntil := segState.NoTSReconnectSuppressUntil[streamIdx]
		lastRearmStreak, hasLastRearm := segState.NoTSReconnectLastStreak[streamIdx]
		streakSinceLastRearm := streak - lastRearmStreak
		canRearmByStreak := streakSinceLastRearm >= missing_ts_reconnect_min_new_packets
		if !hasLastRearm {
			canRearmByStreak = true
		}
		canRearmByCooldown := !now.Before(suppressUntil)
		wasWallclock := segState.PreferWallclockVideoTS
		// Arm discontinuity only once when escalating into wall-clock mode.
		// Re-arming while already in wall-clock mode causes periodic playlist storms
		// on persistent missing-TS inputs.
		shouldArmDiscontinuity := !wasWallclock

		if shouldArmDiscontinuity {
			segState.PendingDiscontinuity = true
			hlswriter.MarkTimelineDiscontinuity(segState)
		}
		if !wasWallclock {
			segState.PreferWallclockVideoTS = true
			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}
			logging.Warnf(
				"HLS missing-TS escalation switched to wall-clock mode (uid:%s idx:%d streak=%d window=%s)",
				uid,
				streamIdx,
				streak,
				window.Round(time.Millisecond),
			)
		}
		// Keep reconnect re-arm bookkeeping for observability/cooldown accounting,
		// but do not arm input reconnects from missing-TS escalation.
		if canRearmByCooldown && canRearmByStreak {
			segState.NoTSReconnectSuppressUntil[streamIdx] = now.Add(missing_ts_reconnect_rearm_cooldown)
			segState.NoTSReconnectLastStreak[streamIdx] = streak
		}
	}

	prevBase, hasBase := segState.NoTSVideoLastBase[streamIdx]
	prevWall, hasWall := segState.NoTSVideoLastWall[streamIdx]
	if !hasBase {
		if tl := getTimelineState(segState, streamIdx); tl != nil && tl.Init {
			prevBase = tl.LastInPts
		} else {
			prevBase = 0
		}
	}

	step := fallbackStep
	if step <= 0 {
		step = 1
	}
	if hasWall {
		elapsed := now.Sub(prevWall)
		if elapsed > 0 {
			wallStep := int64(math.Round(elapsed.Seconds() * float64(den) / float64(num)))
			if wallStep > 0 {
				step = wallStep
			}
		}
	}

	base := prevBase
	if hasBase || hasWall {
		base = prevBase + step
	}
	segState.NoTSVideoLastBase[streamIdx] = base
	segState.NoTSVideoLastWall[streamIdx] = now
	if segState.PreferWallclockVideoTS {
		return base
	}
	if lastLog, ok := segState.NoTSVideoLastLog[streamIdx]; !ok || now.Sub(lastLog) >= 30*time.Second {
		segState.NoTSVideoLastLog[streamIdx] = now
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Debugf("HLS video packet without DTS/PTS (uid:%s idx:%d): synthesizing timestamps from wall clock", uid, streamIdx)
	}
	return base
}
