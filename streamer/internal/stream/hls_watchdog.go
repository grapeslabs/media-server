package stream

import (
	"fmt"
	"sync/atomic"
	"time"
	"videostream/internal/config"
	"videostream/internal/logging"

	"videostream/internal/hls"
)

func shouldForceWatchdogReconnect(now, lastSuccessLock, lastWriterProgress time.Time, state int32, reconnectRequested bool, threshold time.Duration) bool {
	if state != StateRunning {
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

func shouldForceNoOutputReconnect(now, lastOutputProgress time.Time, state int32, reconnectRequested bool, threshold time.Duration) bool {
	if state != StateRunning {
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

func (r *StreamRunner) hlsWatchdog() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	const lockHangThreshold = 45 * time.Second
	noOutputThreshold := outputProgressThreshold(r.SC)

	var lastSuccLock time.Time = time.Now()
	var lastSegmentOutputProgress time.Time = time.Now()
	lastGeneration := r.Generation.Load()

	for {
		select {
		case <-r.Done:
			return
		case <-r.HLSStop:
			return
		case <-ticker.C:
			now := time.Now()
			currentGeneration := r.Generation.Load()
			if currentGeneration != lastGeneration {
				lastGeneration = currentGeneration
				lastSuccLock = now
				lastSegmentOutputProgress = now
			}
			if atomic.LoadInt32(&r.State) != StateRunning {
				lastSuccLock = now
				lastSegmentOutputProgress = now
				continue
			}
			if r.SegState == nil {
				continue
			}

			if r.HLSWriteMu.TryLock() {
				lastSuccLock = time.Now()
				lastWriterProgressNs := r.HLSWriterProgressNs.Load()
				lastWriterProgressAt := time.Time{}
				if lastWriterProgressNs > 0 {
					lastWriterProgressAt = time.Unix(0, lastWriterProgressNs)
				}
				if !r.SegState.LastWriteTime.IsZero() && r.SegState.LastWriteTime.After(lastSegmentOutputProgress) {
					lastSegmentOutputProgress = r.SegState.LastWriteTime
				}
				if !r.SegState.LastCompletedAt.IsZero() && r.SegState.LastCompletedAt.After(lastSegmentOutputProgress) {
					lastSegmentOutputProgress = r.SegState.LastCompletedAt
				}
				healthy, reason := hls.CheckSegmentHealth(r.SegState, r.SC)
				if !healthy && r.SegState.Ctx != nil {
					logging.Warnf("HLS watchdog: unhealthy segment detected (uid:%s): %s", r.SC.StreamUID, reason)
					hls.ForceCloseSegment(r.SegState, r.SC, reason)
					r.RequestInputReconnectHard(fmt.Sprintf("watchdog unhealthy segment: %s", reason))
					r.HLSWriteMu.Unlock()
					continue
				}
				if r.SegState.Ctx == nil &&
					shouldForceNoOutputReconnect(
						now,
						lastSegmentOutputProgress,
						atomic.LoadInt32(&r.State),
						r.ReconnectReq.Load() == 1,
						noOutputThreshold,
					) {
					pendingVideo := 0
					if r.SegState.PendingVideo != nil {
						for _, list := range r.SegState.PendingVideo {
							pendingVideo += len(list)
						}
					}
					pendingAudio := 0
					if r.SegState.PendingAudio != nil {
						for _, list := range r.SegState.PendingAudio {
							pendingAudio += len(list)
						}
					}
					startupWaitSec := 0.0
					if !r.SegState.StartupWaitSince.IsZero() {
						startupWaitSec = now.Sub(r.SegState.StartupWaitSince).Seconds()
					}
					r.HandlerMu.Lock()
					handlers := append([]StreamHandler(nil), r.Handlers...)
					r.HandlerMu.Unlock()
					transWorkers, transQueueUsed, transQueueCap := countTranscodeWorkers(handlers)
					hlsQueueUsed := len(r.HLSChan)
					hlsQueueCap := cap(r.HLSChan)
					stalledFor := now.Sub(lastSegmentOutputProgress).Seconds()
					writerIdleFor := 0.0
					if !lastWriterProgressAt.IsZero() {
						writerIdleFor = now.Sub(lastWriterProgressAt).Seconds()
					}
					logging.Errorf(
						"HLS watchdog: no segment output progress (uid:%s) for %.1fs writer_idle=%.1fs startup_wait=%.1fs wait_audio_sync=%t wait_keyframe=%t pending_video=%d pending_audio=%d (hls_q=%d/%d trans_workers=%d trans_q=%d/%d). Forcing recovery.",
						r.SC.StreamUID,
						stalledFor,
						writerIdleFor,
						startupWaitSec,
						r.SegState.WaitingForAudioSync,
						r.SegState.WaitingForKeyframe,
						pendingVideo,
						pendingAudio,
						hlsQueueUsed,
						hlsQueueCap,
						transWorkers,
						transQueueUsed,
						transQueueCap,
					)
					r.RequestInputReconnectHard(
						fmt.Sprintf(
							"watchdog no segment output progress %.1fs writer_idle=%.1fs startup_wait=%.1fs wait_audio_sync=%t wait_keyframe=%t pending_video=%d pending_audio=%d (hls_q=%d/%d trans_workers=%d trans_q=%d/%d)",
							stalledFor,
							writerIdleFor,
							startupWaitSec,
							r.SegState.WaitingForAudioSync,
							r.SegState.WaitingForKeyframe,
							pendingVideo,
							pendingAudio,
							hlsQueueUsed,
							hlsQueueCap,
							transWorkers,
							transQueueUsed,
							transQueueCap,
						),
					)
					lastSegmentOutputProgress = now
				}
				r.HLSWriteMu.Unlock()
			} else {
				lastProgressNs := r.HLSWriterProgressNs.Load()
				lastProgressAt := time.Time{}
				if lastProgressNs > 0 {
					lastProgressAt = time.Unix(0, lastProgressNs)
				}
				if shouldForceWatchdogReconnect(now, lastSuccLock, lastProgressAt, atomic.LoadInt32(&r.State), r.ReconnectReq.Load() == 1, lockHangThreshold) {
					logging.Criticalf("HLS watchdog detected probable hang (uid:%s) - lock held for %.1fs. Forcing recovery.",
						r.SC.StreamUID, time.Since(lastSuccLock).Seconds())
					if r.SegState.File != nil {
						_ = r.SegState.File.Close()
					}
					r.RequestInputReconnectHard(fmt.Sprintf("watchdog lock hang %.1fs", time.Since(lastSuccLock).Seconds()))
					lastSuccLock = now
				}
			}
		}
	}
}
