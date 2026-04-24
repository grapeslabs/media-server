package packet

import (
	"fmt"
	"sort"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"

	"github.com/asticode/go-astiav"
)

func pendingAudioFirstSec(segState *hlswriter.SegmentState, streams map[int]*StreamState) (float64, bool) {
	if segState == nil || segState.PendingAudio == nil {
		return 0, false
	}
	found := false
	minSec := 0.0
	for idx, list := range segState.PendingAudio {
		if len(list) == 0 {
			continue
		}
		ss := streams[idx]
		if ss == nil || ss.CachedMediaType != astiav.MediaTypeAudio {
			continue
		}
		tb := ss.CachedTimeBase
		if segState.PendingAudioTB != nil {
			if v, ok := segState.PendingAudioTB[idx]; ok {
				tb = v
			}
		}
		num := int64(tb.Num())
		den := int64(tb.Den())
		if num == 0 && den == 0 {
			num = 1
			den = 90000
		}
		if den == 0 {
			den = 1
		}
		for _, pkt := range list {
			if pkt == nil {
				continue
			}
			base := pkt.Pts()
			if base < 0 {
				base = pkt.Dts()
			}
			if base < 0 {
				continue
			}
			expectedDelta := expectedDeltaForPacket(pkt, ss, num, den)
			sec := float64(base) * float64(num) / float64(den)
			if projectedSec, ok := projectedPacketSecForSegmentStart(segState, idx, base, expectedDelta, num, den, true); ok {
				sec = projectedSec
			}
			if !found || sec < minSec {
				found = true
				minSec = sec
			}
		}
	}
	if !found {
		return 0, false
	}
	return minSec, true
}

func pendingVideoCount(segState *hlswriter.SegmentState) int {
	if segState == nil || segState.PendingVideo == nil {
		return 0
	}
	total := 0
	for _, list := range segState.PendingVideo {
		total += len(list)
	}
	return total
}

func startupVideoIngestReady(streams map[int]*StreamState) bool {
	for _, ss := range streams {
		if ss == nil || ss.CachedMediaType != astiav.MediaTypeVideo {
			continue
		}
		if !ss.IsIngestReady() {
			return false
		}
	}
	return true
}

func pendingAudioCount(segState *hlswriter.SegmentState) int {
	if segState == nil || segState.PendingAudio == nil {
		return 0
	}
	total := 0
	for _, list := range segState.PendingAudio {
		total += len(list)
	}
	return total
}

func startupWaitTimeout(sc *config.StreamConfig) time.Duration {
	timeout := startupWaitMin
	if sc != nil && sc.SegmentDuration > 0 {
		candidate := time.Duration(sc.SegmentDuration*2) * time.Second
		if candidate > timeout {
			timeout = candidate
		}
	}
	if timeout > startupWaitMax {
		timeout = startupWaitMax
	}
	return timeout
}

func startupForceAllowed(segState *hlswriter.SegmentState, s *StreamState, sc *config.StreamConfig, now time.Time) (bool, time.Duration) {
	if segState == nil || segState.Ctx != nil || s == nil {
		return false, 0
	}
	if !s.UseTranscode || s.CachedMediaType != astiav.MediaTypeVideo {
		return false, 0
	}
	if segState.StartupWaitSince.IsZero() {
		return false, 0
	}
	waited := now.Sub(segState.StartupWaitSince)
	return waited >= startupWaitTimeout(sc), waited
}

func maybeLogStartupBlocked(segState *hlswriter.SegmentState, sc *config.StreamConfig, now time.Time, reason string, waited time.Duration, isKey bool, hasAudio bool) {
	if segState == nil {
		return
	}
	if segState.LastStartupWarn.IsZero() || now.Sub(segState.LastStartupWarn) >= 5*time.Second {
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf(
			"HLS startup blocked (uid:%s): %s waited=%.1fs pending_video=%d pending_audio=%d key=%t has_audio=%t",
			uid,
			reason,
			waited.Seconds(),
			pendingVideoCount(segState),
			pendingAudioCount(segState),
			isKey,
			hasAudio,
		)
		segState.LastStartupWarn = now
	}
}

func projectedPacketSecForSegmentStart(segState *hlswriter.SegmentState, streamIdx int, base int64, expectedDelta int64, num, den int64, isAudio bool) (float64, bool) {
	if base < 0 {
		return 0, false
	}
	if num == 0 && den == 0 {
		num = 1
		den = 90000
	}
	if den == 0 {
		den = 1
	}

	if segState == nil {
		return float64(base) * float64(num) / float64(den), true
	}
	tl := getTimelineState(segState, streamIdx)
	if tl == nil {
		return float64(base) * float64(num) / float64(den), true
	}

	tlCopy := *tl
	step := expectedDelta
	if step <= 0 {
		step = tlCopy.LastOutDelta
	}
	if step <= 0 {
		step = 1
	}

	projectedBase := base
	if tlCopy.DiscActive {
		if tlCopy.Init {
			projectedBase = tlCopy.LastInPts + step
		}
	} else if gap, _, _ := detectTimingDiscontinuity(&tlCopy, projectedBase, expectedDelta, num, den, isAudio); gap {
		tlCopy.DiscActive = true
		tlCopy.DiscClearCount = 0
		if tlCopy.Init {
			projectedBase = tlCopy.LastInPts + step
		}
	}

	units := normalizeTimeline(projectedBase, &tlCopy, num, den, expectedDelta)
	sec := float64(units) * float64(num) / float64(den)
	return sec, true
}

func audioSyncWaitTimeout(sc *config.StreamConfig) time.Duration {
	if sc == nil || sc.SegmentDuration <= 0 {
		return audioSyncWaitMin
	}
	timeout := time.Duration(sc.SegmentDuration) * time.Second
	if timeout < audioSyncWaitMin {
		timeout = audioSyncWaitMin
	}
	if timeout > audioSyncWaitMax {
		timeout = audioSyncWaitMax
	}
	return timeout
}

func keyframeWaitTimeout(sc *config.StreamConfig) time.Duration {
	if sc == nil || sc.SegmentDuration <= 0 {
		return keyframeWaitMin
	}
	timeout := time.Duration(sc.SegmentDuration*2) * time.Second
	if timeout < keyframeWaitMin {
		timeout = keyframeWaitMin
	}
	if timeout > keyframeWaitMax {
		timeout = keyframeWaitMax
	}
	return timeout
}

func maybeReconnectOnKeyframeTimeout(r Runtime, segState *hlswriter.SegmentState, sc *config.StreamConfig) {
	if r == nil || segState == nil {
		return
	}
	if segState.WaitingKeyframeSince.IsZero() {
		segState.WaitingKeyframeSince = time.Now()
		return
	}
	waited := time.Since(segState.WaitingKeyframeSince)
	limit := keyframeWaitTimeout(sc)
	if waited < limit {
		return
	}
	reason := fmt.Sprintf("no keyframe for %.0fs after discontinuity", waited.Seconds())
	r.RequestInputReconnect(reason)
	segState.WaitingKeyframeSince = time.Now()
}

func clearStartSegmentFailure(segState *hlswriter.SegmentState) {
	if segState == nil {
		return
	}
	segState.StartSegmentFailStreak = 0
	segState.LastStartSegmentFail = time.Time{}
	segState.LastStartSegmentFailLog = time.Time{}
}

func reportStartSegmentFailure(r Runtime, segState *hlswriter.SegmentState, sc *config.StreamConfig, startSec float64, phase string, err error) {
	if r == nil || segState == nil || sc == nil || err == nil {
		return
	}
	now := time.Now()
	if segState.LastStartSegmentFail.IsZero() || now.Sub(segState.LastStartSegmentFail) > 30*time.Second {
		segState.StartSegmentFailStreak = 0
	}
	segState.StartSegmentFailStreak++
	segState.LastStartSegmentFail = now

	shouldLog := segState.LastStartSegmentFailLog.IsZero() || now.Sub(segState.LastStartSegmentFailLog) >= 5*time.Second || segState.StartSegmentFailStreak <= 2
	if shouldLog {
		logging.Errorf(
			"HLS start segment failed (uid:%s phase:%s start=%.3f streak=%d): %v",
			sc.StreamUID,
			phase,
			startSec,
			segState.StartSegmentFailStreak,
			err,
		)
		segState.LastStartSegmentFailLog = now
	}

	if segState.StartSegmentFailStreak >= 3 && !r.ReconnectRequested() {
		r.RequestInputReconnectHard(
			fmt.Sprintf(
				"start segment failed %d times (phase:%s): %v",
				segState.StartSegmentFailStreak,
				phase,
				err,
			),
		)
	}
}

func recoverTransitionConsistencyStall(segState *hlswriter.SegmentState, sc *config.StreamConfig, waited time.Duration) {
	if segState == nil {
		return
	}
	suppressFor := audioSyncSuppressionDuration(sc)
	until := time.Now().Add(suppressFor)
	if until.After(segState.AudioSyncSuppressedUntil) {
		segState.AudioSyncSuppressedUntil = until
	}

	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}
	logging.Warnf(
		"HLS transition mismatch recovery (uid:%s): clearing stale transition sequence after %.1fs (pending_video=%d pending_audio=%d), suppress audio sync for %s",
		uid,
		waited.Seconds(),
		pendingVideoCount(segState),
		pendingAudioCount(segState),
		suppressFor,
	)

	segState.PendingAudioSwitchTransition = false
	segState.PendingAudioSwitchRollback = false
	segState.AudioTransitionBaseAudioSignature = ""
	segState.AudioTransitionBaseVideoSignature = ""
	segState.AudioTransitionTargetAudioSignature = ""
	segState.AudioTransitionTargetVideoSignature = ""
}

func preparePendingVideoForFallbackStart(segState *hlswriter.SegmentState, streams map[int]*StreamState) (float64, bool) {
	if segState == nil {
		return 0, true
	}

	videoIdx := make([]int, 0, len(streams))
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			videoIdx = append(videoIdx, idx)
		}
	}
	if len(videoIdx) == 0 {
		return 0, true
	}
	sort.Ints(videoIdx)

	maxStartSec := 0.0
	hasPendingVideo := false
	for _, idx := range videoIdx {
		ss := streams[idx]
		list := segState.PendingVideo[idx]
		if len(list) == 0 {
			continue
		}
		hasPendingVideo = true

		list = dropLeadingPendingVideoUntilBoundary(segState, idx, ss, list)
		if len(list) == 0 {
			return 0, false
		}
		segState.PendingVideo[idx] = list

		first := list[0]
		if first == nil || !videoConfigReadyForStart(segState, ss, first) {
			return 0, false
		}

		tb := ss.CachedTimeBase
		if segState.PendingVideoTB != nil {
			if v, ok := segState.PendingVideoTB[idx]; ok {
				tb = v
			}
		}
		num := int64(tb.Num())
		den := int64(tb.Den())
		if num == 0 && den == 0 {
			num = 1
			den = 90000
		}
		if den == 0 {
			den = 1
		}

		base := videoBaseTimestamp(first.Pts(), first.Dts())
		if base < 0 {
			return 0, false
		}
		expectedDelta := expectedDeltaForPacket(first, ss, num, den)
		startSec := float64(base) * float64(num) / float64(den)
		if projectedSec, ok := projectedPacketSecForSegmentStart(segState, idx, base, expectedDelta, num, den, false); ok {
			startSec = projectedSec
		}
		if startSec > maxStartSec {
			maxStartSec = startSec
		}
	}
	if !hasPendingVideo {
		return 0, false
	}

	return maxStartSec, true
}

func tryStartSegmentWithAudioSync(r Runtime, segState *hlswriter.SegmentState, streams map[int]*StreamState, sc *config.StreamConfig) bool {
	if r == nil || segState == nil || segState.Ctx != nil || !segState.WaitingForAudioSync {
		return false
	}
	if !segState.PendingAudioSwitchTransition && !startupVideoIngestReady(streams) {
		return false
	}
	if segState.PendingKeyPTS < 0 {
		return false
	}
	if segState.WaitingAudioSince.IsZero() {
		segState.WaitingAudioSince = time.Now()
	}
	waited := time.Since(segState.WaitingAudioSince)
	waitTimeout := audioSyncWaitTimeout(sc)

	audioStable := preparePendingTransitionAudioForStart(segState, streams)
	audioFirstSec := 0.0
	ok := false
	if audioStable {
		audioFirstSec, ok = pendingAudioFirstSec(segState, streams)
	}
	if !ok {
		pendingVideo := pendingVideoCount(segState)
		if waited >= waitTimeout || pendingVideo >= maxPendingVideoPackets {
			reason := fmt.Sprintf("audio sync timeout %.0fs after keyframe", waited.Seconds())
			if pendingVideo >= maxPendingVideoPackets {
				reason = fmt.Sprintf("audio sync backlog pending_video=%d while waiting for audio", pendingVideo)
			} else if segState.PendingAudioSwitchTransition && !audioStable {
				reason = fmt.Sprintf("audio transition not stable after %.0fs from keyframe", waited.Seconds())
			}
			suppressFor := audioSyncSuppressionDuration(sc)
			segState.AudioSyncSuppressedUntil = time.Now().Add(suppressFor)

			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}
			logging.Warnf("HLS audio sync fallback (uid:%s): %s -> start video-first segment, suppress audio sync for %s",
				uid, reason, suppressFor)

			if sc != nil {
				applyStaticOverrides(segState, streams, sc)
			}
			for _, ss := range streams {
				applyTranscodeOverride(segState, ss)
			}

			videoStartSec, videoReady := preparePendingVideoForFallbackStart(segState, streams)
			if !videoReady {
				segState.WaitingForKeyframe = true
				maybeReconnectOnKeyframeTimeout(r, segState, sc)
				segState.WaitingAudioSince = time.Now()
				return false
			}
			segState.WaitingForKeyframe = false
			segState.WaitingKeyframeSince = time.Time{}

			startSec := segState.PendingKeyPTS
			if videoStartSec > startSec {
				startSec = videoStartSec
			}
			segState.VideoTimeShiftSec = startSec - segState.PendingKeyPTS

			inStreams := buildSegmentInputStreams(segState, streams, sc)
			if len(inStreams) == 0 {
				segState.WaitingAudioSince = time.Now()
				return false
			}
			if !transitionStartCandidateConsistent(segState, streams, sc) {
				recoverTransitionConsistencyStall(segState, sc, waited)
				if !transitionStartCandidateConsistent(segState, streams, sc) {
					segState.WaitingAudioSince = time.Now()
					return false
				}
			}
			if err := hlswriter.StartNewSegment(startSec, inStreams, sc, segState); err != nil {
				segState.StartPTS = startSec
				segState.HasStartPTS = true
				osRemoveSafe(segState.TmpPath)
				reportStartSegmentFailure(r, segState, sc, startSec, "audio-sync-fallback", err)
				segState.WaitingAudioSince = time.Now()
				return false
			}
			clearStartSegmentFailure(segState)

			segState.FirstPTS = segState.StartPTS
			segState.LastPTS = segState.StartPTS
			segState.VideoConfigWaitSince = time.Time{}
			segState.StartupWaitSince = time.Time{}
			segState.LastStartupWarn = time.Time{}
			segState.MuxWriteErrStreak = 0
			segState.LastMuxWriteErrLog = time.Time{}
			segState.WaitingForAudioSync = false
			segState.WaitingAudioSince = time.Time{}
			segState.PendingKeyPTS = 0

			flushPendingVideo(segState, streams, sc)
			flushPendingAudio(segState, streams, sc)
			applyTransitionKeyframeGateAfterStart(segState, streams)
			return true
		}
		return false
	}
	startSec := segState.PendingKeyPTS
	maxAudioLeadSec := 5.0
	if sc != nil && sc.SegmentDuration > 0 {
		candidate := float64(sc.SegmentDuration * 2)
		if candidate > maxAudioLeadSec {
			maxAudioLeadSec = candidate
		}
		if maxAudioLeadSec > 30 {
			maxAudioLeadSec = 30
		}
	}
	if audioFirstSec > startSec && audioFirstSec-startSec <= maxAudioLeadSec {
		startSec = audioFirstSec
	} else if audioFirstSec > startSec+maxAudioLeadSec {
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf("HLS audio sync: ignoring implausible audio lead (uid:%s key=%.3f audio=%.3f lead=%.3fs)",
			uid, segState.PendingKeyPTS, audioFirstSec, audioFirstSec-segState.PendingKeyPTS)
	}

	videoStartSec, videoReady := preparePendingTransitionVideoForStart(segState, streams)
	if !videoReady {
		segState.WaitingForKeyframe = true
		maybeReconnectOnKeyframeTimeout(r, segState, sc)
		return false
	}
	strictVideoStartSec, strictVideoReady := preparePendingVideoForFallbackStart(segState, streams)
	if !strictVideoReady {
		segState.WaitingForKeyframe = true
		maybeReconnectOnKeyframeTimeout(r, segState, sc)
		return false
	}
	if strictVideoStartSec > videoStartSec {
		videoStartSec = strictVideoStartSec
	}
	segState.WaitingForKeyframe = false
	segState.WaitingKeyframeSince = time.Time{}
	if videoStartSec > startSec {
		startSec = videoStartSec
	}
	segState.VideoTimeShiftSec = startSec - segState.PendingKeyPTS

	if sc != nil {
		applyStaticOverrides(segState, streams, sc)
	}
	for _, ss := range streams {
		applyTranscodeOverride(segState, ss)
	}
	if !audioConfigReady(segState, streams) {
		if waited >= waitTimeout {
			r.RequestInputReconnect(fmt.Sprintf("audio config not ready after %.0fs from keyframe", waited.Seconds()))
			segState.WaitingAudioSince = time.Now()
		}
		return false
	}

	if segState.Ctx != nil {
		return false
	}

	inStreams := buildSegmentInputStreams(segState, streams, sc)
	if len(inStreams) == 0 {
		return false
	}
	if !transitionStartCandidateConsistent(segState, streams, sc) {
		if waited < waitTimeout && pendingVideoCount(segState) < maxPendingVideoPackets {
			return false
		}
		recoverTransitionConsistencyStall(segState, sc, waited)
		if !transitionStartCandidateConsistent(segState, streams, sc) {
			return false
		}
	}

	if err := hlswriter.StartNewSegment(startSec, inStreams, sc, segState); err != nil {
		segState.StartPTS = startSec
		segState.HasStartPTS = true
		osRemoveSafe(segState.TmpPath)
		reportStartSegmentFailure(r, segState, sc, startSec, "audio-sync", err)
		return false
	}
	clearStartSegmentFailure(segState)

	segState.FirstPTS = segState.StartPTS
	segState.LastPTS = segState.StartPTS
	segState.VideoConfigWaitSince = time.Time{}
	segState.StartupWaitSince = time.Time{}
	segState.LastStartupWarn = time.Time{}
	segState.MuxWriteErrStreak = 0
	segState.LastMuxWriteErrLog = time.Time{}
	segState.WaitingForAudioSync = false
	segState.WaitingAudioSince = time.Time{}
	segState.PendingKeyPTS = 0

	flushPendingVideo(segState, streams, sc)
	flushPendingAudio(segState, streams, sc)
	applyTransitionKeyframeGateAfterStart(segState, streams)
	return true
}

func applyTransitionKeyframeGateAfterStart(segState *hlswriter.SegmentState, streams map[int]*StreamState) {
	if segState == nil {
		return
	}
	if segState.SegmentTransitionAudioSwitch && hasVideoInStreams(streams) && segState.SegmentVideoPkts == 0 {
		segState.WaitingForKeyframe = true
		if segState.WaitingKeyframeSince.IsZero() {
			segState.WaitingKeyframeSince = time.Now()
		}
		return
	}
	segState.WaitingForKeyframe = false
	segState.WaitingKeyframeSince = time.Time{}
}

func shouldDeferImmediateSegmentRestart(segState *hlswriter.SegmentState) bool {
	if segState == nil {
		return false
	}
	return segState.PendingDiscontinuity ||
		segState.WaitingForAudioSync ||
		segState.WaitingForKeyframe
}
