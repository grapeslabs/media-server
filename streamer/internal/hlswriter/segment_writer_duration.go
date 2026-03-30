package hlswriter

import (
	"math"
	"strings"
	"time"

	"videostream/internal/config"
)

func segmentObservedMuxSpan(state *SegmentState) float64 {
	if state == nil {
		return 0
	}
	span := 0.0
	if state.SegmentVideoPkts > 0 {
		videoSpan := state.SegmentLastVideo - state.SegmentFirstVideo
		if videoSpan > span {
			span = videoSpan
		}
	}
	if state.SegmentAudioPkts > 0 {
		audioSpan := state.SegmentLastAudio - state.SegmentFirstAudio
		if audioSpan > span {
			span = audioSpan
		}
	}
	if span < 0 {
		return 0
	}
	return span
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
		ratio := decision.value / decision.muxSpan
		if ratio < 1 {
			ratio = 1 / ratio
		}
		if ratio >= 1.5 && math.Abs(decision.value-decision.muxSpan) >= 1.0 {
			prevSource := decision.source
			decision.value = decision.muxSpan
			decision.source = "mux_span_override_" + prevSource
			decision.canSnapToTarget = false
		}
	}

	if nextStartPts <= state.FirstPTS+segmentPtsEpsilon &&
		decision.wallSpan > segmentPtsEpsilon &&
		decision.value > segmentPtsEpsilon &&
		!strings.HasPrefix(decision.source, "mux_span") &&
		!state.PendingDiscontinuity &&
		!state.SegmentTransitionAudioSwitch &&
		!state.SegmentEndedByAudioSwitch {
		ratio := decision.value / decision.wallSpan
		if ratio < 1 {
			ratio = 1 / ratio
		}
		if ratio >= 1.5 && math.Abs(decision.value-decision.wallSpan) >= 1.0 {
			decision.value = decision.wallSpan
			decision.source = "wall_clock_override_no_next"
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
