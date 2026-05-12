package hlswriter

import (
	"time"

	"videostream/internal/config"
)

const segmentDurationMuxMismatchToleranceSec = 0.5
const segmentVideoOnlyTargetSnapToleranceSec = 0.1
const segmentAVEndSkewHardLimitSec = 0.75

func segmentAVEndSkewDropLimit(sc *config.StreamConfig) float64 {
	return segmentAVEndSkewHardLimitSec
}

func segmentMaxObservedEnd(state *SegmentState) float64 {
	if state == nil {
		return 0
	}
	maxEnd := 0.0
	if state.SegmentVideoPkts > 0 && state.SegmentLastVideo > maxEnd {
		maxEnd = state.SegmentLastVideo
	}
	if state.SegmentAudioPkts > 0 && state.SegmentLastAudio > maxEnd {
		maxEnd = state.SegmentLastAudio
	}
	return maxEnd
}

func segmentDurationSnapWouldCutMedia(state *SegmentState, targetDur float64) bool {
	if state == nil || targetDur <= 0 {
		return false
	}
	maxObservedEnd := segmentMaxObservedEnd(state)
	return maxObservedEnd > state.FirstPTS+targetDur+segmentDurationMuxMismatchToleranceSec
}

func segmentObservedMuxSpan(state *SegmentState) float64 {
	if state == nil {
		return 0
	}
	minStart := 0.0
	maxEnd := 0.0
	seen := false
	if state.SegmentVideoPkts > 0 {
		minStart = state.SegmentFirstVideo
		maxEnd = state.SegmentLastVideo
		seen = true
	}
	if state.SegmentAudioPkts > 0 {
		if !seen || state.SegmentFirstAudio < minStart {
			minStart = state.SegmentFirstAudio
		}
		if !seen || state.SegmentLastAudio > maxEnd {
			maxEnd = state.SegmentLastAudio
		}
		seen = true
	}
	if !seen {
		return 0
	}
	span := maxEnd - minStart
	if span < 0 {
		return 0
	}
	return span
}

func segmentDurationAbsDiff(a, b float64) float64 {
	diff := a - b
	if diff < 0 {
		return -diff
	}
	return diff
}

func segmentDurationNearVideoOnlyTarget(state *SegmentState, targetDur float64, candidateDur float64, muxSpan float64) bool {
	if state == nil || targetDur <= 0 || candidateDur <= 0 || muxSpan <= 0 {
		return false
	}
	if state.SegmentVideoPkts == 0 || state.SegmentAudioPkts > 0 {
		return false
	}
	return segmentDurationAbsDiff(candidateDur, targetDur) <= segmentVideoOnlyTargetSnapToleranceSec &&
		segmentDurationAbsDiff(muxSpan, targetDur) <= segmentVideoOnlyTargetSnapToleranceSec
}

func segmentDurationCanSnapVideoOnlyTarget(state *SegmentState, sc *config.StreamConfig, decision segmentDurationDecision, dur float64) bool {
	if sc == nil || sc.SegmentDuration <= 0 || !decision.canSnapToTarget {
		return false
	}
	targetDur := float64(sc.SegmentDuration)
	return segmentDurationNearVideoOnlyTarget(state, targetDur, dur, decision.muxSpan) &&
		!segmentDurationSnapWouldCutMedia(state, targetDur)
}

type segmentDurationDecision struct {
	value           float64
	source          string
	canSnapToTarget bool
	ptsSpan         float64
	wallSpan        float64
	muxSpan         float64
}

func deriveSegmentDuration(state *SegmentState, sc *config.StreamConfig, nextStartPts float64, dataSize int64, now time.Time) segmentDurationDecision {
	decision := segmentDurationDecision{
		value:  minSegmentDurationSec,
		source: "min_fallback",
	}
	if state == nil {
		return decision
	}

	targetDur := 0.0
	if sc != nil && sc.SegmentDuration > 0 {
		targetDur = float64(sc.SegmentDuration)
	}

	decision.ptsSpan = state.LastPTS - state.FirstPTS
	if dataSize > 0 && !state.SegmentStartTime.IsZero() && now.After(state.SegmentStartTime) {
		decision.wallSpan = now.Sub(state.SegmentStartTime).Seconds()
	}
	decision.muxSpan = segmentObservedMuxSpan(state)

	switch {
	case nextStartPts > state.FirstPTS+segmentPtsEpsilon:
		decision.value = nextStartPts - state.FirstPTS
		decision.source = "next_start_pts"
		decision.canSnapToTarget = true
	case decision.ptsSpan > segmentPtsEpsilon:
		decision.value = decision.ptsSpan
		decision.source = "pts_span"
	case decision.muxSpan > segmentPtsEpsilon:
		decision.value = decision.muxSpan
		decision.source = "mux_span"
	case decision.wallSpan > segmentPtsEpsilon:
		decision.value = decision.wallSpan
		decision.source = "wall_clock_no_pts"
	case targetDur > 0:
		decision.value = targetDur
		decision.source = "target_fallback"
	}

	if decision.muxSpan > segmentPtsEpsilon &&
		decision.value > segmentPtsEpsilon {
		diff := decision.muxSpan - decision.value
		nearVideoOnlyTarget := segmentDurationNearVideoOnlyTarget(state, targetDur, decision.value, decision.muxSpan)
		if diff > segmentPtsEpsilon && !nearVideoOnlyTarget {
			prevSource := decision.source
			decision.value = decision.muxSpan
			decision.source = "mux_span_override_" + prevSource
			decision.canSnapToTarget = false
		} else if -diff > segmentPtsEpsilon && !nearVideoOnlyTarget {
			prevSource := decision.source
			decision.value = decision.muxSpan
			decision.source = "mux_span_override_" + prevSource
			decision.canSnapToTarget = false
		}
	}

	if decision.value <= 0 {
		if decision.wallSpan > segmentPtsEpsilon {
			decision.value = decision.wallSpan
			decision.source = "wall_clock_no_pts"
		} else if targetDur > 0 {
			decision.value = targetDur
			decision.source = "target_fallback"
		} else {
			decision.value = minSegmentDurationSec
			decision.source = "min_fallback"
		}
		decision.canSnapToTarget = false
	}

	return decision
}
