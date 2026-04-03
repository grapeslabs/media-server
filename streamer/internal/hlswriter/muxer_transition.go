package hlswriter

import (
	"fmt"
	"strings"
	"time"
	"videostream/internal/config"

	"github.com/asticode/go-astiav"
)

func suppressReconnectForTransitionDrop(state *SegmentState) {
	if state == nil {
		return
	}
	state.NeedInputReconnect = false
	state.NeedInputReconnectInfo = ""
}

func resetSegmentTransitionRuntime(state *SegmentState) {
	if state == nil {
		return
	}
	state.SegmentTransitionAudioSwitch = false
	state.SegmentTransitionRollback = false
	state.SegmentEndedByAudioSwitch = false
	state.SegmentAudioTimingDiscontinuity = false
	state.SegmentAudioValidPackets = nil
	state.SegmentAudioInvalidPackets = nil
	state.SegmentStartCodecSignature = ""
	state.SegmentStartSignatureChanged = false
	state.SegmentActiveVideoFormatChanged = false
	state.SegmentVideoTSCorrections = 0
	state.SegmentAudioTSCorrections = 0
}

func segmentTransitionValidationStats(state *SegmentState) (valid int64, invalid int64) {
	if state == nil {
		return 0, 0
	}
	for _, v := range state.SegmentAudioValidPackets {
		valid += v
	}
	for _, v := range state.SegmentAudioInvalidPackets {
		invalid += v
	}
	return valid, invalid
}

func shortAudioSwitchTail(state *SegmentState, sc *config.StreamConfig, dur float64) bool {
	if state == nil || sc == nil || sc.SegmentDuration <= 0 || dur <= 0 {
		return false
	}
	targetDur := float64(sc.SegmentDuration)
	return dur+segmentPtsEpsilon < targetDur*0.75
}

func audioTransitionSequenceActive(state *SegmentState) bool {
	if state == nil {
		return false
	}
	return state.AudioTransitionBaseAudioSignature != "" ||
		state.AudioTransitionBaseVideoSignature != "" ||
		state.AudioTransitionTargetAudioSignature != "" ||
		state.AudioTransitionTargetVideoSignature != ""
}

func SplitCodecSignature(signature string) (audioSig, videoSig string) {
	if signature == "" {
		return "", ""
	}
	for _, part := range strings.Split(signature, "|") {
		switch {
		case strings.HasPrefix(part, "a:"):
			audioSig = part
		case strings.HasPrefix(part, "v:"):
			videoSig = part
		}
	}
	return audioSig, videoSig
}

func segmentCodecSignaturePartsFromState(state *SegmentState) (audioSig, videoSig string) {
	return SplitCodecSignature(segmentCodecSignatureFromState(state))
}

func clearAudioTransitionSequence(state *SegmentState) {
	if state == nil {
		return
	}
	state.AudioTransitionBaseAudioSignature = ""
	state.AudioTransitionBaseVideoSignature = ""
	state.AudioTransitionTargetAudioSignature = ""
	state.AudioTransitionTargetVideoSignature = ""
}

func ensureAudioTransitionTargetSignature(state *SegmentState) {
	if state == nil {
		return
	}
	if state.AudioTransitionTargetAudioSignature != "" || state.AudioTransitionTargetVideoSignature != "" {
		return
	}
	audioSig, videoSig := segmentCodecSignaturePartsFromState(state)
	state.AudioTransitionTargetAudioSignature = audioSig
	state.AudioTransitionTargetVideoSignature = videoSig
}

func segmentViolatesAudioTransitionSequence(state *SegmentState) (bool, string) {
	if state == nil {
		return false, ""
	}
	currentAudioSig, currentVideoSig := segmentCodecSignaturePartsFromState(state)
	if currentAudioSig == "" && currentVideoSig == "" {
		return false, ""
	}

	targetAudioSig := state.AudioTransitionTargetAudioSignature
	targetVideoSig := state.AudioTransitionTargetVideoSignature
	if targetAudioSig != "" && currentAudioSig == targetAudioSig &&
		targetVideoSig != "" && currentVideoSig != "" && currentVideoSig != targetVideoSig {
		return true, fmt.Sprintf("invalid transition segment (audio target stable but video signature diverged target=%s current=%s)",
			targetVideoSig, currentVideoSig)
	}

	baseAudioSig := state.AudioTransitionBaseAudioSignature
	baseVideoSig := state.AudioTransitionBaseVideoSignature
	if baseAudioSig != "" && currentAudioSig == baseAudioSig &&
		baseVideoSig != "" && currentVideoSig != "" && currentVideoSig != baseVideoSig {
		return true, fmt.Sprintf("invalid transition segment (audio base rollback with mismatched video signature base=%s current=%s)",
			baseVideoSig, currentVideoSig)
	}

	return false, ""
}

func shouldDropTransitionSegment(state *SegmentState, sc *config.StreamConfig, dur float64) (bool, string) {
	if state == nil {
		return false, ""
	}
	transitionStart := state.SegmentTransitionAudioSwitch
	audioSwitchTail := state.SegmentEndedByAudioSwitch
	sequenceActive := audioTransitionSequenceActive(state)
	if !transitionStart && !audioSwitchTail && !sequenceActive {
		return false, ""
	}

	if transitionStart {
		if sc != nil && sc.SegmentDuration > 0 {
			minDur := float64(sc.SegmentDuration) * 0.35
			if minDur < 3.0 {
				minDur = 3.0
			}
			if dur+segmentPtsEpsilon < minDur {
				return true, fmt.Sprintf("invalid transition segment (dur=%.3fs min=%.3fs for switch transition)", dur, minDur)
			}
		}
		if state.SegmentActiveVideoFormatChanged {
			return true, fmt.Sprintf("invalid transition segment (active_video_format_changed=%t)", state.SegmentActiveVideoFormatChanged)
		}
		if segmentRequiresVideoParamSets(state) {
			if !state.SegmentFirstVideoWritten || !state.SegmentFirstVideoIsKey || !state.SegmentFirstVideoHasParamSets {
				return true, fmt.Sprintf("invalid transition segment (dur=%.3fs clean_video_start=%t key=%t param_sets=%t)",
					dur, state.SegmentFirstVideoWritten, state.SegmentFirstVideoIsKey, state.SegmentFirstVideoHasParamSets)
			}
		}
		validPkts, invalidPkts := segmentTransitionValidationStats(state)
		if invalidPkts > 0 {
			return true, fmt.Sprintf("invalid transition segment (dur=%.3fs valid_audio_pkts=%d invalid_audio_pkts=%d timing_disc=%t rollback=%t)",
				dur, validPkts, invalidPkts, state.SegmentAudioTimingDiscontinuity, state.SegmentTransitionRollback)
		}
		if state.SegmentAudioTimingDiscontinuity && validPkts == 0 {
			return true, fmt.Sprintf("invalid transition segment (dur=%.3fs valid_audio_pkts=%d invalid_audio_pkts=%d timing_disc=%t rollback=%t)",
				dur, validPkts, invalidPkts, state.SegmentAudioTimingDiscontinuity, state.SegmentTransitionRollback)
		}
		if state.SegmentVideoTSCorrections > 0 {
			return true, fmt.Sprintf("invalid transition segment (dur=%.3fs video_ts_corrections=%d audio_ts_corrections=%d rollback=%t)",
				dur, state.SegmentVideoTSCorrections, state.SegmentAudioTSCorrections, state.SegmentTransitionRollback)
		}
		if drop, reason := segmentViolatesAudioTransitionSequence(state); drop {
			return true, reason
		}
	}

	if sequenceActive && state.SegmentActiveVideoFormatChanged {
		return true, fmt.Sprintf("invalid transition sequence segment (active_video_format_changed=%t)", state.SegmentActiveVideoFormatChanged)
	}

	if audioSwitchTail {
		validPkts, invalidPkts := segmentTransitionValidationStats(state)
		if invalidPkts > 0 {
			return true, fmt.Sprintf("invalid audio-switch tail (dur=%.3fs valid_audio_pkts=%d invalid_audio_pkts=%d)",
				dur, validPkts, invalidPkts)
		}
		if state.SegmentStartSignatureChanged {
			return true, fmt.Sprintf("invalid audio-switch tail (dur=%.3fs start_sig_changed=%t video_ts_corrections=%d)",
				dur, state.SegmentStartSignatureChanged, state.SegmentVideoTSCorrections)
		}
		if shortAudioSwitchTail(state, sc, dur) && state.SegmentAudioTimingDiscontinuity {
			return true, fmt.Sprintf("invalid short audio-switch tail (dur=%.3fs timing_disc=%t)",
				dur, state.SegmentAudioTimingDiscontinuity)
		}
		if shortAudioSwitchTail(state, sc, dur) && state.SegmentVideoTSCorrections > 0 {
			return true, fmt.Sprintf("invalid short audio-switch tail (dur=%.3fs video_ts_corrections=%d)",
				dur, state.SegmentVideoTSCorrections)
		}
		if shortAudioSwitchTail(state, sc, dur) &&
			state.SegmentVideoPkts > 0 &&
			state.SegmentAudioPkts > 0 {
			endSkew := state.SegmentLastVideo - state.SegmentLastAudio
			if endSkew < 0 {
				endSkew = -endSkew
			}
			if endSkew > 0.25 {
				return true, fmt.Sprintf("invalid short audio-switch tail (dur=%.3fs end_skew=%.3fs)", dur, endSkew)
			}
		}
	}

	if sequenceActive {
		validPkts, invalidPkts := segmentTransitionValidationStats(state)
		if invalidPkts > 0 {
			return true, fmt.Sprintf("invalid transition sequence segment (dur=%.3fs valid_audio_pkts=%d invalid_audio_pkts=%d)",
				dur, validPkts, invalidPkts)
		}
		if drop, reason := segmentViolatesAudioTransitionSequence(state); drop {
			return true, reason
		}
	}
	return false, ""
}

func segmentRequiresVideoParamSets(state *SegmentState) bool {
	if state == nil {
		return false
	}
	if len(state.StreamMap) == 0 {
		for _, mt := range state.OutStreamMedia {
			if mt == astiav.MediaTypeVideo {
				return true
			}
		}
		return false
	}
	for _, out := range state.StreamMap {
		if out == nil || out.CodecParameters() == nil {
			continue
		}
		cp := out.CodecParameters()
		mt, ok := state.OutStreamMedia[out.Index()]
		if !ok {
			mt = cp.MediaType()
		}
		if mt != astiav.MediaTypeVideo {
			continue
		}
		switch cp.CodecID() {
		case astiav.CodecIDH264, astiav.CodecIDHevc:
			return true
		}
	}
	return false
}

func audioSyncSuppressionDuration(sc *config.StreamConfig) time.Duration {
	timeout := audioSyncSuppressMin
	if sc != nil && sc.SegmentDuration > 0 {
		candidate := time.Duration(sc.SegmentDuration*3) * time.Second
		if candidate > timeout {
			timeout = candidate
		}
	}
	if timeout > audioSyncSuppressMax {
		timeout = audioSyncSuppressMax
	}
	return timeout
}

func MarkTimelineDiscontinuity(state *SegmentState) {
	if state == nil || state.Timeline == nil {
		return
	}
	for _, tl := range state.Timeline {
		if tl == nil || !tl.Init {
			continue
		}
		tl.DiscActive = true
		tl.DiscClearCount = 0
		if tl.LastOutDelta <= 0 {
			tl.LastOutDelta = 1
		}
	}
}
