package hlswriter

import (
	"fmt"
	"os"
	"strings"
	"time"
	"videostream/internal/config"
	"videostream/internal/logging"
)

const (
	maxSegmentSizeBytes         = 100 * 1024 * 1024
	maxDurationMultiplier       = 3.0
	writeTimeoutSeconds         = 10
	stalledTimeoutSeconds       = 60
	minPublishedProgressTimeout = 18 * time.Second
	maxPublishedProgressTimeout = 2 * time.Minute
	audioSwitchRecoveryMinHold  = 45 * time.Second
)

func publishedProgressTimeout(sc *config.StreamConfig) time.Duration {
	timeout := minPublishedProgressTimeout
	if sc != nil && sc.SegmentDuration > 0 {
		candidate := time.Duration(sc.SegmentDuration*2) * time.Second
		if candidate > timeout {
			timeout = candidate
		}
	}
	if timeout > maxPublishedProgressTimeout {
		timeout = maxPublishedProgressTimeout
	}
	return timeout
}

// PublishedProgressTimeout returns the bounded budget for HLS publication recovery.
func PublishedProgressTimeout(sc *config.StreamConfig) time.Duration {
	return publishedProgressTimeout(sc)
}

func audioSwitchRecoveryActive(state *SegmentState, now time.Time) bool {
	if state == nil {
		return false
	}
	if state.PendingAudioSwitchRollback || state.SegmentTransitionRollback {
		return true
	}
	if !state.AudioCodecFlapSuppressUntil.IsZero() && now.Before(state.AudioCodecFlapSuppressUntil) {
		return true
	}
	return !state.LastAudioCodecSwitchAt.IsZero() && now.Sub(state.LastAudioCodecSwitchAt) <= audioSwitchRecoveryMinHold
}

func publishedProgressTimeoutForState(state *SegmentState, sc *config.StreamConfig, now time.Time) time.Duration {
	timeout := publishedProgressTimeout(sc)
	if audioSwitchRecoveryActive(state, now) && timeout < audioSwitchRecoveryMinHold {
		timeout = audioSwitchRecoveryMinHold
	}
	if timeout > maxPublishedProgressTimeout {
		timeout = maxPublishedProgressTimeout
	}
	return timeout
}

// PublicationProgressStalled reports active writer states that keep writing temp
// data without advancing published HLS segments within the allowed budget.
func PublicationProgressStalled(state *SegmentState, sc *config.StreamConfig, now time.Time) (bool, string) {
	if state == nil || state.Ctx == nil {
		return false, ""
	}
	if state.BytesWritten == 0 || state.LastWriteTime.IsZero() {
		return false, ""
	}
	if now.Sub(state.LastWriteTime) > writeTimeoutSeconds*time.Second {
		return false, ""
	}

	since := state.LastCompletedAt
	if since.IsZero() {
		since = state.SegmentStartTime
	}
	if since.IsZero() {
		return false, ""
	}

	timeout := publishedProgressTimeoutForState(state, sc, now)
	if now.Sub(since) <= timeout {
		return false, ""
	}

	return true, fmt.Sprintf(
		"published progress stalled: no completed segment for %.1fs (limit %.1fs, writer_idle %.1fs)",
		now.Sub(since).Seconds(),
		timeout.Seconds(),
		now.Sub(state.LastWriteTime).Seconds(),
	)
}

func CheckSegmentHealth(state *SegmentState, sc *config.StreamConfig) (healthy bool, reason string) {
	if state == nil || state.Ctx == nil {
		return true, ""
	}

	now := time.Now()

	if state.BytesWritten > maxSegmentSizeBytes {
		return false, fmt.Sprintf("segment size exceeded: %d bytes > %d bytes", state.BytesWritten, maxSegmentSizeBytes)
	}

	if state.BytesWritten == 0 {
		// New segment started but no data written yet
		if !state.SegmentStartTime.IsZero() && now.Sub(state.SegmentStartTime) > stalledTimeoutSeconds*time.Second {
			return false, fmt.Sprintf("segment stalled: no data for %.1fs (limit %.1fs)",
				now.Sub(state.SegmentStartTime).Seconds(), float64(stalledTimeoutSeconds))
		}
	} else {
		// Data has been written, check if writing stopped
		if !state.LastWriteTime.IsZero() && now.Sub(state.LastWriteTime) > writeTimeoutSeconds*time.Second {
			return false, fmt.Sprintf("write timeout: no writes for %.1fs (limit %.1fs)",
				now.Sub(state.LastWriteTime).Seconds(), float64(writeTimeoutSeconds))
		}
	}

	return true, ""
}

// ForceCloseSegment forcibly tears down the current segment state.
// Caller must hold the stream-level HLS writer lock while invoking this function.
func ForceCloseSegment(state *SegmentState, sc *config.StreamConfig, reason string) {
	if state == nil || state.Ctx == nil {
		return
	}
	defer resetSegmentTransitionRuntime(state)
	emptyStall := state.BytesWritten == 0 && strings.Contains(reason, "segment stalled: no data")
	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}

	logging.Warnf("ForceCloseSegment: forcing segment close (uid:%s): %s", uid, reason)

	if state.Pb != nil {
		state.Pb.Free()
		state.Pb = nil
	} else {
		if pb := state.Ctx.Pb(); pb != nil {
			state.Ctx.SetPb(nil)
			pb.Free()
		}
	}

	state.Ctx.Free()
	state.Ctx = nil

	if state.File != nil {
		_ = state.File.Close()
		state.File = nil
	}

	if state.TmpPath != "" {
		logging.Warnf("ForceCloseSegment: removing corrupted segment %s", state.TmpPath)
		_ = os.Remove(state.TmpPath)
		state.TmpPath = ""
	}

	state.StreamMap = nil
	state.OutStreamMedia = nil
	state.FirstPTS = 0
	state.LastPTS = 0
	ClearLocalMuxerTimestampFloors(state)
	state.LastParamHash = nil
	state.LastVideoSec = 0
	state.LastAudioSec = 0
	state.AVSyncOffsetSec = 0
	state.AVSyncReady = false
	state.WaitingForAudioSync = false
	state.WaitingAudioSince = time.Time{}
	state.WaitingForKeyframe = false
	state.WaitingKeyframeSince = time.Time{}
	state.PendingKeyPTS = 0
	state.VideoTimeShiftSec = 0
	state.VideoConfigWaitSince = time.Time{}
	state.StartupWaitSince = time.Time{}
	state.LastStartupWarn = time.Time{}
	state.SegmentVideoPkts = 0
	state.SegmentAudioPkts = 0
	state.SegmentFirstVideo = 0
	state.SegmentLastVideo = 0
	state.SegmentVideoMaxGap = 0
	state.SegmentFirstAudio = 0
	state.SegmentLastAudio = 0
	ReleasePendingBuffers(state)
	ClearPacketFreshnessState(state)
	state.BytesWritten = 0
	state.SegmentStartTime = time.Time{}
	state.LastWriteTime = time.Time{}
	state.MuxWriteErrStreak = 0
	state.LastMuxWriteErrLog = time.Time{}

	clearInvalidAVSegmentState(state)
	resetTransitionDropState(state)
	state.LastTSCorrectionDiscontinuityAt = time.Time{}
	MarkTimelineDiscontinuity(state)
	state.PendingDiscontinuity = true
	if emptyStall {
		state.NeedInputReconnect = false
		state.NeedInputReconnectInfo = ""
		state.NeedInputHardReconnect = false
		state.NeedInputHardReconnectInfo = ""
		return
	}
	state.NeedInputReconnect = true
	state.NeedInputReconnectInfo = fmt.Sprintf("forced segment close: %s", reason)
	state.NeedInputHardReconnect = false
	state.NeedInputHardReconnectInfo = ""
}
