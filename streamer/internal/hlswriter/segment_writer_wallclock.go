package hlswriter

import (
	"time"

	"videostream/internal/config"
	"videostream/internal/logging"
)

func segmentInDirtyRecoveryWindow(state *SegmentState, segmentStart time.Time, now time.Time) bool {
	if state == nil {
		return false
	}
	if state.SegmentTransitionAudioSwitch ||
		state.SegmentTransitionRollback ||
		state.PostMismatchRecoveryGuard ||
		state.SegmentAudioTimingDiscontinuity {
		return true
	}
	if state.SegmentVideoTSCorrections > 0 || state.SegmentAudioTSCorrections > 0 {
		return true
	}
	if !state.LastCorruptInputAt.IsZero() && now.Sub(state.LastCorruptInputAt) <= corruptInputWindow {
		return true
	}
	if !state.LastTSCorrectionDiscontinuityAt.IsZero() && now.Sub(state.LastTSCorrectionDiscontinuityAt) <= corruptInputWindowLow {
		return true
	}
	if !state.AudioSyncSuppressedUntil.IsZero() && state.AudioSyncSuppressedUntil.After(segmentStart) {
		return true
	}
	return false
}

func shouldDropWallclockMismatchDuringRecovery(state *SegmentState, segmentStart time.Time) bool {
	if state == nil {
		return false
	}
	if state.PendingDiscontinuity ||
		state.SegmentTransitionAudioSwitch ||
		state.SegmentTransitionRollback ||
		state.SegmentEndedByAudioSwitch {
		return true
	}
	if !state.AudioSyncSuppressedUntil.IsZero() && state.AudioSyncSuppressedUntil.After(segmentStart) {
		return true
	}
	return segmentInDirtyRecoveryWindow(state, segmentStart, time.Now())
}

func updateWallclockVideoTimestampPreference(state *SegmentState, sc *config.StreamConfig, path string, dur float64, dataSize int64, segmentStart time.Time, now time.Time) bool {
	if state == nil || dataSize <= 0 || dur <= 0 || segmentStart.IsZero() || !now.After(segmentStart) {
		return false
	}
	wallDur := now.Sub(segmentStart).Seconds()
	if wallDur <= 0 {
		return false
	}

	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}

	ratioLimit := 1.2
	if state.PostMismatchRecoveryGuard {
		ratioLimit = 1.15
	}
	mismatch := wallDur > dur+1.0 && wallDur/dur >= ratioLimit
	if !mismatch && state.PostMismatchRecoveryGuard && wallDur > dur+2.0 {
		mismatch = true
	}
	if mismatch {
		if shouldDropWallclockMismatchDuringRecovery(state, segmentStart) {
			logging.Warnf("CloseCurrentSegment: dropping wall-clock-salvaged recovery segment uid=%s path=%s pts_dur=%.3f wall_dur=%.3f",
				uid, path, dur, wallDur)
			return true
		}
		if !state.PreferWallclockVideoTS {
			state.PreferWallclockVideoTS = true
			logging.Warnf("CloseCurrentSegment: enabling wall-clock video timestamps uid=%s path=%s pts_dur=%.3f wall_dur=%.3f", uid, path, dur, wallDur)
		}
		return false
	}
	return false
}
