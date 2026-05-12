package hlswriter

import (
	"fmt"
	"strings"
	"time"
	"videostream/internal/config"

	"github.com/asticode/go-astiav"
)

const (
	transitionEarlyAbortMinDuration      = 1.0
	transitionEarlyAbortVideoCorrections = 8
	transitionEarlyAbortAudioCorrections = 8
	transitionEarlyAbortTotalCorrections = 12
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
	state.SegmentEndedByAVSplit = false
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

type dropReasonCode int

const (
	dropNone dropReasonCode = iota
	dropDuration
	dropVideoFormat
	dropParamSets
	dropAudioPackets
	dropTimingDisc
	dropTSCorrections
	dropSequenceViolation
	dropEndSkew
	dropStartSignature
)

const (
	transitionVideoCorrectionDropMin = int64(1)
	transitionAudioCorrectionDropMin = int64(3)
	transitionTotalCorrectionDropMin = int64(4)
	transitionDropReconnectAfter     = 3
)

func transitionDropRecoveryWindow(state *SegmentState, sc *config.StreamConfig, now time.Time) time.Duration {
	return publishedProgressTimeoutForState(state, sc, now)
}

func transitionDropPublishStallSince(state *SegmentState) time.Time {
	if state == nil {
		return time.Time{}
	}
	if !state.LastCompletedAt.IsZero() {
		return state.LastCompletedAt
	}
	return state.TransitionDropSince
}

func noteTransitionDrop(state *SegmentState, now time.Time) {
	if state == nil {
		return
	}
	if state.TransitionDropStreak == 0 || state.TransitionDropSince.IsZero() {
		state.TransitionDropSince = now
	}
	state.TransitionDropStreak++
	state.LastTransitionDropAt = now
}

func transitionDropReconnectReason(state *SegmentState, sc *config.StreamConfig, now time.Time) string {
	if state == nil {
		return "transition drop budget exhausted"
	}
	if !audioSwitchRecoveryActive(state, now) && state.TransitionDropStreak >= transitionDropReconnectAfter {
		return fmt.Sprintf(
			"transition drop budget exhausted: streak=%d limit=%d",
			state.TransitionDropStreak,
			transitionDropReconnectAfter,
		)
	}

	stalledSince := transitionDropPublishStallSince(state)
	window := transitionDropRecoveryWindow(state, sc, now)
	if !stalledSince.IsZero() && now.Sub(stalledSince) > window {
		return fmt.Sprintf(
			"transition recovery stalled: no published segment for %.1fs (limit %.1fs)",
			now.Sub(stalledSince).Seconds(),
			window.Seconds(),
		)
	}
	return ""
}

type dropReason struct {
	code    dropReasonCode
	message string
}

func noDropReason() dropReason {
	return dropReason{code: dropNone}
}

func newDropReason(code dropReasonCode, format string, args ...any) dropReason {
	return dropReason{
		code:    code,
		message: fmt.Sprintf(format, args...),
	}
}

func unsafeTransitionCorrectionDensity(videoCorrections, audioCorrections int64) bool {
	totalCorrections := videoCorrections + audioCorrections
	return videoCorrections >= transitionVideoCorrectionDropMin ||
		audioCorrections >= transitionAudioCorrectionDropMin ||
		totalCorrections >= transitionTotalCorrectionDropMin
}

func shouldAbortTransitionSegmentEarly(state *SegmentState, sc *config.StreamConfig, dur float64) (bool, string) {
	if state == nil || !state.SegmentTransitionAudioSwitch {
		return false, ""
	}
	if state.SegmentActiveVideoFormatChanged {
		return true, "transition video format changed during write"
	}

	validPkts, invalidPkts := segmentTransitionValidationStats(state)
	if invalidPkts > 0 {
		return true, fmt.Sprintf(
			"transition audio validation failed early (dur=%.3fs valid_audio_pkts=%d invalid_audio_pkts=%d)",
			dur,
			validPkts,
			invalidPkts,
		)
	}
	if state.SegmentAudioTimingDiscontinuity && validPkts == 0 {
		return true, fmt.Sprintf(
			"transition audio timing diverged before stable audio (dur=%.3fs)",
			dur,
		)
	}
	if dur+segmentPtsEpsilon < transitionEarlyAbortMinDuration {
		return false, ""
	}

	totalCorrections := state.SegmentVideoTSCorrections + state.SegmentAudioTSCorrections
	if state.SegmentTransitionRollback && unsafeTransitionCorrectionDensity(state.SegmentVideoTSCorrections, state.SegmentAudioTSCorrections) {
		return true, fmt.Sprintf(
			"transition rollback became dirty during write (dur=%.3fs video_ts_corrections=%d audio_ts_corrections=%d total_ts_corrections=%d)",
			dur,
			state.SegmentVideoTSCorrections,
			state.SegmentAudioTSCorrections,
			totalCorrections,
		)
	}
	if state.SegmentVideoTSCorrections >= transitionEarlyAbortVideoCorrections ||
		state.SegmentAudioTSCorrections >= transitionEarlyAbortAudioCorrections ||
		totalCorrections >= transitionEarlyAbortTotalCorrections {
		return true, fmt.Sprintf(
			"transition correction storm during write (dur=%.3fs video_ts_corrections=%d audio_ts_corrections=%d total_ts_corrections=%d)",
			dur,
			state.SegmentVideoTSCorrections,
			state.SegmentAudioTSCorrections,
			totalCorrections,
		)
	}
	return false, ""
}

// ShouldAbortTransitionSegmentEarly reports whether the active transition segment
// is already unrecoverable and should be closed before full rotation.
func ShouldAbortTransitionSegmentEarly(state *SegmentState, sc *config.StreamConfig, dur float64) (bool, string) {
	return shouldAbortTransitionSegmentEarly(state, sc, dur)
}

// ShouldAbortOpenTransitionSegment reports whether an already-open transition
// segment is unrecoverable based on its elapsed runtime age.
func ShouldAbortOpenTransitionSegment(state *SegmentState, sc *config.StreamConfig, now time.Time) (bool, string) {
	if state == nil || state.Ctx == nil || state.SegmentStartTime.IsZero() {
		return false, ""
	}
	dur := now.Sub(state.SegmentStartTime).Seconds()
	if dur <= 0 {
		return false, ""
	}
	return shouldAbortTransitionSegmentEarly(state, sc, dur)
}

func validateTransitionStartSegment(state *SegmentState, sc *config.StreamConfig, dur float64) (bool, dropReason) {
	if state == nil || !state.SegmentTransitionAudioSwitch {
		return false, noDropReason()
	}

	if sc != nil && sc.SegmentDuration > 0 {
		minDur := float64(sc.SegmentDuration) * 0.35
		if minDur < 3.0 {
			minDur = 3.0
		}
		if dur+segmentPtsEpsilon < minDur {
			return true, newDropReason(dropDuration, "invalid transition segment (dur=%.3fs min=%.3fs for switch transition)", dur, minDur)
		}
	}
	if state.SegmentActiveVideoFormatChanged {
		return true, newDropReason(dropVideoFormat, "invalid transition segment (active_video_format_changed=%t)", state.SegmentActiveVideoFormatChanged)
	}
	if segmentRequiresVideoParamSets(state) {
		if !state.SegmentFirstVideoWritten || !state.SegmentFirstVideoIsKey || !state.SegmentFirstVideoHasParamSets {
			return true, newDropReason(dropParamSets, "invalid transition segment (dur=%.3fs clean_video_start=%t key=%t param_sets=%t)",
				dur, state.SegmentFirstVideoWritten, state.SegmentFirstVideoIsKey, state.SegmentFirstVideoHasParamSets)
		}
	}

	validPkts, invalidPkts := segmentTransitionValidationStats(state)
	if invalidPkts > 0 {
		return true, newDropReason(dropAudioPackets, "invalid transition segment (dur=%.3fs valid_audio_pkts=%d invalid_audio_pkts=%d timing_disc=%t rollback=%t)",
			dur, validPkts, invalidPkts, state.SegmentAudioTimingDiscontinuity, state.SegmentTransitionRollback)
	}
	if state.SegmentAudioTimingDiscontinuity && validPkts == 0 {
		return true, newDropReason(dropTimingDisc, "invalid transition segment (dur=%.3fs valid_audio_pkts=%d invalid_audio_pkts=%d timing_disc=%t rollback=%t)",
			dur, validPkts, invalidPkts, state.SegmentAudioTimingDiscontinuity, state.SegmentTransitionRollback)
	}
	if unsafeTransitionCorrectionDensity(state.SegmentVideoTSCorrections, state.SegmentAudioTSCorrections) {
		return true, newDropReason(dropTSCorrections, "invalid transition segment (dur=%.3fs video_ts_corrections=%d audio_ts_corrections=%d total_ts_corrections=%d thresholds=video>0|audio>=3|total>=4 rollback=%t)",
			dur,
			state.SegmentVideoTSCorrections,
			state.SegmentAudioTSCorrections,
			state.SegmentVideoTSCorrections+state.SegmentAudioTSCorrections,
			state.SegmentTransitionRollback)
	}
	if drop, reason := segmentViolatesAudioTransitionSequence(state); drop {
		return true, newDropReason(dropSequenceViolation, "%s", reason)
	}
	return false, noDropReason()
}

func validateAudioSwitchTailSegment(state *SegmentState, sc *config.StreamConfig, dur float64) (bool, dropReason) {
	if state == nil || !state.SegmentEndedByAudioSwitch {
		return false, noDropReason()
	}

	validPkts, invalidPkts := segmentTransitionValidationStats(state)
	if invalidPkts > 0 {
		return true, newDropReason(dropAudioPackets, "invalid audio-switch tail (dur=%.3fs valid_audio_pkts=%d invalid_audio_pkts=%d)",
			dur, validPkts, invalidPkts)
	}
	if state.SegmentStartSignatureChanged {
		return true, newDropReason(dropStartSignature, "invalid audio-switch tail (dur=%.3fs start_sig_changed=%t video_ts_corrections=%d)",
			dur, state.SegmentStartSignatureChanged, state.SegmentVideoTSCorrections)
	}
	if unsafeTransitionCorrectionDensity(state.SegmentVideoTSCorrections, state.SegmentAudioTSCorrections) {
		return true, newDropReason(dropTSCorrections, "invalid audio-switch tail (dur=%.3fs video_ts_corrections=%d audio_ts_corrections=%d total_ts_corrections=%d thresholds=video>0|audio>=3|total>=4)",
			dur,
			state.SegmentVideoTSCorrections,
			state.SegmentAudioTSCorrections,
			state.SegmentVideoTSCorrections+state.SegmentAudioTSCorrections)
	}

	shortTail := shortAudioSwitchTail(state, sc, dur)
	if shortTail && state.SegmentAudioTimingDiscontinuity {
		return true, newDropReason(dropTimingDisc, "invalid short audio-switch tail (dur=%.3fs timing_disc=%t)",
			dur, state.SegmentAudioTimingDiscontinuity)
	}
	if shortTail && state.SegmentVideoPkts > 0 && state.SegmentAudioPkts > 0 {
		endSkew := state.SegmentLastVideo - state.SegmentLastAudio
		if endSkew < 0 {
			endSkew = -endSkew
		}
		if endSkew > 0.25 {
			return true, newDropReason(dropEndSkew, "invalid short audio-switch tail (dur=%.3fs end_skew=%.3fs)", dur, endSkew)
		}
	}
	return false, noDropReason()
}

func validateSequenceActiveVideoFormat(state *SegmentState) (bool, dropReason) {
	if state == nil || !audioTransitionSequenceActive(state) || !state.SegmentActiveVideoFormatChanged {
		return false, noDropReason()
	}
	return true, newDropReason(dropVideoFormat, "invalid transition sequence segment (active_video_format_changed=%t)", state.SegmentActiveVideoFormatChanged)
}

func validateSequenceActiveSegment(state *SegmentState, dur float64) (bool, dropReason) {
	if state == nil || !audioTransitionSequenceActive(state) {
		return false, noDropReason()
	}
	if state.SegmentActiveVideoFormatChanged {
		return true, newDropReason(dropVideoFormat, "invalid transition sequence segment (active_video_format_changed=%t)", state.SegmentActiveVideoFormatChanged)
	}

	validPkts, invalidPkts := segmentTransitionValidationStats(state)
	if invalidPkts > 0 {
		return true, newDropReason(dropAudioPackets, "invalid transition sequence segment (dur=%.3fs valid_audio_pkts=%d invalid_audio_pkts=%d)",
			dur, validPkts, invalidPkts)
	}
	if drop, reason := segmentViolatesAudioTransitionSequence(state); drop {
		return true, newDropReason(dropSequenceViolation, "%s", reason)
	}
	return false, noDropReason()
}

func shouldDropTransitionSegment(state *SegmentState, sc *config.StreamConfig, dur float64) (bool, string) {
	if state == nil {
		return false, ""
	}
	if state.SegmentActiveVideoFormatChanged {
		return true, newDropReason(dropVideoFormat, "invalid transition segment (active_video_format_changed=%t)", state.SegmentActiveVideoFormatChanged).message
	}
	transitionStart := state.SegmentTransitionAudioSwitch
	audioSwitchTail := state.SegmentEndedByAudioSwitch
	sequenceActive := audioTransitionSequenceActive(state)
	if !transitionStart && !audioSwitchTail && !sequenceActive {
		return false, ""
	}

	if drop, reason := validateTransitionStartSegment(state, sc, dur); drop {
		return true, reason.message
	}

	if drop, reason := validateSequenceActiveVideoFormat(state); drop {
		return true, reason.message
	}

	if drop, reason := validateAudioSwitchTailSegment(state, sc, dur); drop {
		return true, reason.message
	}

	if drop, reason := validateSequenceActiveSegment(state, dur); drop {
		return true, reason.message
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

func segmentHasVideoCodec(state *SegmentState, codecID astiav.CodecID) bool {
	if state == nil {
		return false
	}
	if len(state.StreamMap) == 0 {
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
		if mt == astiav.MediaTypeVideo && cp.CodecID() == codecID {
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
		tl.DiscActivatedAt = time.Now()
		tl.DiscStablePackets = 0
		if tl.LastOutDelta <= 0 {
			tl.LastOutDelta = 1
		}
	}
}

func resetTimelineState(state *SegmentState) {
	if state == nil || state.Timeline == nil {
		return
	}
	for idx := range state.Timeline {
		delete(state.Timeline, idx)
	}
}

// ResetTimelineState drops stale timestamp correction state before a fresh media boundary.
func ResetTimelineState(state *SegmentState) {
	resetTimelineState(state)
}
