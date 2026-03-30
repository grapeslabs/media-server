package packet

import (
	"math"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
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
		logging.Warnf("HLS video packet without DTS/PTS (uid:%s idx:%d): synthesizing timestamps from wall clock", uid, streamIdx)
	}
	return base
}
