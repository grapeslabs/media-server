package hlswriter

import (
	"time"

	"videostream/internal/config"
	"videostream/internal/logging"
)

func updateWallclockVideoTimestampPreference(state *SegmentState, sc *config.StreamConfig, path string, dur float64, dataSize int64, segmentStart time.Time, now time.Time) {
	if state == nil || dataSize <= 0 || dur <= 0 || segmentStart.IsZero() || !now.After(segmentStart) {
		return
	}
	wallDur := now.Sub(segmentStart).Seconds()
	if wallDur <= 0 {
		return
	}

	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}

	mismatch := wallDur > dur+1.0 && wallDur/dur >= 1.2
	if mismatch {
		if !state.PreferWallclockVideoTS {
			state.PreferWallclockVideoTS = true
			logging.Warnf("CloseCurrentSegment: enabling wall-clock video timestamps uid=%s path=%s pts_dur=%.3f wall_dur=%.3f", uid, path, dur, wallDur)
		}
		return
	}
}
