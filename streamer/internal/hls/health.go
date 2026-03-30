package hls

import (
	"fmt"
	"os"
	"time"
	"videostream/internal/config"
	"videostream/internal/logging"
)

const (
	maxSegmentSizeBytes   = 100 * 1024 * 1024
	maxDurationMultiplier = 3.0
	writeTimeoutSeconds   = 10
	stalledTimeoutSeconds = 60
)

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

func ForceCloseSegment(state *SegmentState, sc *config.StreamConfig, reason string) {
	if state == nil || state.Ctx == nil {
		return
	}
	defer resetSegmentTransitionRuntime(state)

	logging.Warnf("ForceCloseSegment: forcing segment close (uid:%s): %s", sc.StreamUID, reason)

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
	state.LastPtsUnits = nil
	state.LastMuxerDts = nil
	state.LastMuxerPts = nil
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
	state.SegmentFirstAudio = 0
	state.SegmentLastAudio = 0
	if state.PendingAudio != nil {
		for _, list := range state.PendingAudio {
			for _, p := range list {
				if p != nil {
					p.Unref()
					p.Free()
				}
			}
		}
	}
	state.PendingAudio = nil
	state.PendingAudioTB = nil
	if state.PendingVideo != nil {
		for _, list := range state.PendingVideo {
			for _, p := range list {
				if p != nil {
					p.Unref()
					p.Free()
				}
			}
		}
	}
	state.PendingVideo = nil
	state.PendingVideoTB = nil
	state.PendingVideoAt = nil
	state.PendingVideoSignature = nil
	state.AudioPacketSeenAt = nil
	state.NoTSVideoLastWall = nil
	state.NoTSVideoLastBase = nil
	state.NoTSVideoLastLog = nil
	state.BytesWritten = 0
	state.SegmentStartTime = time.Time{}
	state.LastWriteTime = time.Time{}
	state.MuxWriteErrStreak = 0
	state.LastMuxWriteErrLog = time.Time{}

	clearInvalidAVSegmentState(state)
	MarkTimelineDiscontinuity(state)
	state.PendingDiscontinuity = true
	state.NeedInputReconnect = true
	state.NeedInputReconnectInfo = fmt.Sprintf("forced segment close: %s", reason)
}
