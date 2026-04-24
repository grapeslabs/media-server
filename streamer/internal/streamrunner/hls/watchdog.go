package hls

import (
	"fmt"
	"time"
	"videostream/internal/config"
	"videostream/internal/logging"

	"videostream/internal/hlswriter"
)

const lockHangThreshold = 45 * time.Second

// WatchdogHost exposes the StreamRunner surface required by the HLS watchdog.
type WatchdogHost interface {
	DoneChan() <-chan struct{}
	HLSStopChan() <-chan struct{}
	IsRunning() bool
	GenerationValue() int64
	HlsSegmentState() *hlswriter.SegmentState
	StreamConfig() *config.StreamConfig
	TryLockHLSWrite() bool
	UnlockHLSWrite()
	WriterProgressNs() int64
	ReconnectRequested() bool
	RequestInputReconnectHard(reason string)
	HLSQueueStats() (used int, cap int)
	TranscodeWorkerStats() (workers int, queueUsed int, queueCap int)
}

func shouldForceWatchdogReconnect(now, lastSuccessLock, lastWriterProgress time.Time, running bool, reconnectRequested bool, threshold time.Duration) bool {
	if !running {
		return false
	}
	if reconnectRequested {
		return false
	}
	if now.Sub(lastSuccessLock) <= threshold {
		return false
	}
	if !lastWriterProgress.IsZero() && now.Sub(lastWriterProgress) <= threshold {
		return false
	}
	return true
}

func outputProgressThreshold(sc *config.StreamConfig) time.Duration {
	threshold := 30 * time.Second
	if sc != nil && sc.SegmentDuration > 0 {
		candidate := time.Duration(sc.SegmentDuration*3) * time.Second
		if candidate > threshold {
			threshold = candidate
		}
	}
	if threshold > 2*time.Minute {
		threshold = 2 * time.Minute
	}
	return threshold
}

// OutputProgressThreshold exposes the watchdog threshold for other components.
func OutputProgressThreshold(sc *config.StreamConfig) time.Duration {
	return outputProgressThreshold(sc)
}

func shouldForceNoOutputReconnect(now, lastOutputProgress time.Time, running bool, reconnectRequested bool, threshold time.Duration) bool {
	if !running {
		return false
	}
	if reconnectRequested {
		return false
	}
	if lastOutputProgress.IsZero() {
		return false
	}
	if now.Sub(lastOutputProgress) <= threshold {
		return false
	}
	return true
}

func maybeRequestNoOutputRecovery(now time.Time, host WatchdogHost, segState *hlswriter.SegmentState, lastSegmentOutputProgress time.Time) time.Time {
	if host == nil || segState == nil || segState.Ctx != nil {
		return lastSegmentOutputProgress
	}
	if !shouldForceNoOutputReconnect(
		now,
		lastSegmentOutputProgress,
		host.IsRunning(),
		host.ReconnectRequested(),
		outputProgressThreshold(host.StreamConfig()),
	) {
		return lastSegmentOutputProgress
	}

	uid := ""
	if sc := host.StreamConfig(); sc != nil {
		uid = sc.StreamUID
	}

	pendingVideo := 0
	if segState.PendingVideo != nil {
		for _, list := range segState.PendingVideo {
			pendingVideo += len(list)
		}
	}
	pendingAudio := 0
	if segState.PendingAudio != nil {
		for _, list := range segState.PendingAudio {
			pendingAudio += len(list)
		}
	}

	startupWaitSec := 0.0
	if !segState.StartupWaitSince.IsZero() {
		startupWaitSec = now.Sub(segState.StartupWaitSince).Seconds()
	}

	lastWriterProgressAt := time.Time{}
	if lastWriterProgressNs := host.WriterProgressNs(); lastWriterProgressNs > 0 {
		lastWriterProgressAt = time.Unix(0, lastWriterProgressNs)
	}

	transWorkers, transQueueUsed, transQueueCap := host.TranscodeWorkerStats()
	hlsQueueUsed, hlsQueueCap := host.HLSQueueStats()
	stalledFor := now.Sub(lastSegmentOutputProgress).Seconds()
	writerIdleFor := 0.0
	if !lastWriterProgressAt.IsZero() {
		writerIdleFor = now.Sub(lastWriterProgressAt).Seconds()
	}

	logging.Errorf(
		"HLS watchdog: no segment output progress (uid:%s) for %.1fs writer_idle=%.1fs startup_wait=%.1fs wait_audio_sync=%t wait_keyframe=%t pending_video=%d pending_audio=%d (hls_q=%d/%d trans_workers=%d trans_q=%d/%d). Forcing recovery.",
		uid,
		stalledFor,
		writerIdleFor,
		startupWaitSec,
		segState.WaitingForAudioSync,
		segState.WaitingForKeyframe,
		pendingVideo,
		pendingAudio,
		hlsQueueUsed,
		hlsQueueCap,
		transWorkers,
		transQueueUsed,
		transQueueCap,
	)
	host.RequestInputReconnectHard(
		fmt.Sprintf(
			"watchdog no segment output progress %.1fs writer_idle=%.1fs startup_wait=%.1fs wait_audio_sync=%t wait_keyframe=%t pending_video=%d pending_audio=%d (hls_q=%d/%d trans_workers=%d trans_q=%d/%d)",
			stalledFor,
			writerIdleFor,
			startupWaitSec,
			segState.WaitingForAudioSync,
			segState.WaitingForKeyframe,
			pendingVideo,
			pendingAudio,
			hlsQueueUsed,
			hlsQueueCap,
			transWorkers,
			transQueueUsed,
			transQueueCap,
		),
	)
	return now
}

func maybeRequestLockHangRecovery(now time.Time, host WatchdogHost, lastSuccessLock time.Time) time.Time {
	if host == nil {
		return lastSuccessLock
	}

	lastProgressAt := time.Time{}
	if lastProgressNs := host.WriterProgressNs(); lastProgressNs > 0 {
		lastProgressAt = time.Unix(0, lastProgressNs)
	}
	if !shouldForceWatchdogReconnect(now, lastSuccessLock, lastProgressAt, host.IsRunning(), host.ReconnectRequested(), lockHangThreshold) {
		return lastSuccessLock
	}

	uid := ""
	if sc := host.StreamConfig(); sc != nil {
		uid = sc.StreamUID
	}
	heldFor := now.Sub(lastSuccessLock).Seconds()
	logging.Criticalf("HLS watchdog detected probable hang (uid:%s) - lock held for %.1fs. Forcing recovery.", uid, heldFor)
	host.RequestInputReconnectHard(fmt.Sprintf("watchdog lock hang %.1fs", heldFor))
	return now
}

func maybeRequestPublishProgressRecovery(now time.Time, host WatchdogHost, segState *hlswriter.SegmentState) bool {
	if host == nil || segState == nil {
		return false
	}
	if !host.IsRunning() || host.ReconnectRequested() {
		return false
	}

	stalled, reason := hlswriter.PublicationProgressStalled(segState, host.StreamConfig(), now)
	if !stalled {
		return false
	}

	uid := ""
	if sc := host.StreamConfig(); sc != nil {
		uid = sc.StreamUID
	}

	lastCompletedAge := -1.0
	if !segState.LastCompletedAt.IsZero() {
		lastCompletedAge = now.Sub(segState.LastCompletedAt).Seconds()
	}
	lastWriteAge := -1.0
	if !segState.LastWriteTime.IsZero() {
		lastWriteAge = now.Sub(segState.LastWriteTime).Seconds()
	}
	hlsQueueUsed, hlsQueueCap := host.HLSQueueStats()
	transWorkers, transQueueUsed, transQueueCap := host.TranscodeWorkerStats()

	logging.Errorf(
		"HLS watchdog: published progress stalled (uid:%s) reason=%s last_completed_age=%.1fs last_write_age=%.1fs completed_segments=%d (hls_q=%d/%d trans_workers=%d trans_q=%d/%d). Forcing hard recovery.",
		uid,
		reason,
		lastCompletedAge,
		lastWriteAge,
		segState.CompletedSegments,
		hlsQueueUsed,
		hlsQueueCap,
		transWorkers,
		transQueueUsed,
		transQueueCap,
	)
	host.RequestInputReconnectHard(
		fmt.Sprintf(
			"watchdog published progress stalled: %s last_completed_age=%.1fs last_write_age=%.1fs completed_segments=%d (hls_q=%d/%d trans_workers=%d trans_q=%d/%d)",
			reason,
			lastCompletedAge,
			lastWriteAge,
			segState.CompletedSegments,
			hlsQueueUsed,
			hlsQueueCap,
			transWorkers,
			transQueueUsed,
			transQueueCap,
		),
	)
	return true
}

func maybeCloseDoomedTransitionSegment(now time.Time, host WatchdogHost, segState *hlswriter.SegmentState) bool {
	if host == nil || segState == nil {
		return false
	}
	if !host.IsRunning() || host.ReconnectRequested() || segState.Ctx == nil {
		return false
	}

	abort, reason := hlswriter.ShouldAbortOpenTransitionSegment(segState, host.StreamConfig(), now)
	if !abort {
		return false
	}

	uid := ""
	if sc := host.StreamConfig(); sc != nil {
		uid = sc.StreamUID
	}
	logging.Warnf("HLS watchdog: closing doomed transition segment (uid:%s): %s", uid, reason)
	hlswriter.CloseCurrentSegment(segState, host.StreamConfig(), 0)
	return true
}

// RunWatchdog monitors HLS writer progress and requests recovery when stuck.
func RunWatchdog(host WatchdogHost) {
	if host == nil {
		return
	}

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	lastSuccLock := time.Now()
	lastSegmentOutputProgress := time.Now()
	lastGeneration := host.GenerationValue()

	for {
		select {
		case <-host.DoneChan():
			return
		case <-host.HLSStopChan():
			return
		case <-ticker.C:
			now := time.Now()
			currentGeneration := host.GenerationValue()
			if currentGeneration != lastGeneration {
				lastGeneration = currentGeneration
				lastSuccLock = now
				lastSegmentOutputProgress = now
			}
			if !host.IsRunning() {
				lastSuccLock = now
				lastSegmentOutputProgress = now
				continue
			}

			sc := host.StreamConfig()
			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}

			if host.TryLockHLSWrite() {
				lastSuccLock = time.Now()
				segState := host.HlsSegmentState()
				if segState == nil {
					host.UnlockHLSWrite()
					continue
				}
				if !segState.LastWriteTime.IsZero() && segState.LastWriteTime.After(lastSegmentOutputProgress) {
					lastSegmentOutputProgress = segState.LastWriteTime
				}
				if !segState.LastCompletedAt.IsZero() && segState.LastCompletedAt.After(lastSegmentOutputProgress) {
					lastSegmentOutputProgress = segState.LastCompletedAt
				}
				if maybeCloseDoomedTransitionSegment(now, host, segState) {
					host.UnlockHLSWrite()
					continue
				}
				healthy, reason := hlswriter.CheckSegmentHealth(segState, sc)
				if !healthy && segState.Ctx != nil {
					logging.Warnf("HLS watchdog: unhealthy segment detected (uid:%s): %s", uid, reason)
					hlswriter.ForceCloseSegment(segState, sc, reason)
					host.RequestInputReconnectHard(fmt.Sprintf("watchdog unhealthy segment: %s", reason))
					host.UnlockHLSWrite()
					continue
				}
				if maybeRequestPublishProgressRecovery(now, host, segState) {
					host.UnlockHLSWrite()
					continue
				}
				lastSegmentOutputProgress = maybeRequestNoOutputRecovery(now, host, segState, lastSegmentOutputProgress)
				host.UnlockHLSWrite()
			} else {
				lastSuccLock = maybeRequestLockHangRecovery(now, host, lastSuccLock)
			}
		}
	}
}
