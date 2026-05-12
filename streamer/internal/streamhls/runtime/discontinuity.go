package runtime

import (
	"strings"
	"time"
	"videostream/internal/logging"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
)

func discontinuityResetsOutputClock(reason string) bool {
	reason = strings.ToLower(reason)
	return strings.Contains(reason, "loop rewind")
}

func ApplyHLSDiscontinuityLocked(segState *hlswriter.SegmentState, sc *config.StreamConfig, waitForKeyframe bool, reason string) {
	if segState == nil {
		return
	}

	if segState.Ctx != nil && segState.StreamMap != nil {
		if sc != nil {
			hlswriter.CloseCurrentSegment(segState, sc, 0)
		} else {
			hlswriter.AbortCurrentSegment(segState)
		}
	}

	segState.PendingDiscontinuity = true
	segState.DiscontinuityResetDone = false
	segState.StartPTS = 0
	segState.HasStartPTS = false
	segState.FirstPTS = 0
	segState.LastPTS = 0
	if discontinuityResetsOutputClock(reason) {
		hlswriter.ResetTimelineState(segState)
		hlswriter.ClearMuxerTimestampFloors(segState)
	} else {
		hlswriter.MarkTimelineDiscontinuity(segState)
		hlswriter.ClearLocalMuxerTimestampFloors(segState)
	}
	segState.LastParamHash = nil
	segState.OutStreamMedia = nil
	segState.LastVideoSec = 0
	segState.LastAudioSec = 0
	segState.AVSyncOffsetSec = 0
	segState.AVSyncReady = false
	segState.WaitingForAudioSync = false
	segState.WaitingAudioSince = time.Time{}
	segState.PendingKeyPTS = 0
	segState.VideoTimeShiftSec = 0
	segState.VideoConfigWaitSince = time.Time{}
	segState.StartupWaitSince = time.Time{}
	segState.LastStartupWarn = time.Time{}
	segState.MuxWriteErrStreak = 0
	segState.LastMuxWriteErrLog = time.Time{}
	segState.SegmentVideoPkts = 0
	segState.SegmentAudioPkts = 0
	segState.SegmentFirstVideo = 0
	segState.SegmentLastVideo = 0
	segState.SegmentVideoMaxGap = 0
	segState.SegmentFirstAudio = 0
	segState.SegmentLastAudio = 0
	segState.SegmentTransitionAudioSwitch = false
	segState.SegmentTransitionRollback = false
	segState.SegmentEndedByAudioSwitch = false
	segState.SegmentAudioTimingDiscontinuity = false
	segState.SegmentAudioValidPackets = nil
	segState.SegmentAudioInvalidPackets = nil
	segState.SegmentStartCodecSignature = ""
	segState.SegmentStartSignatureChanged = false
	segState.SegmentVideoTSCorrections = 0
	segState.SegmentAudioTSCorrections = 0
	hlswriter.ResetTransitionDropState(segState)
	hlswriter.ClearCorruptInputPacketState(segState)
	hlswriter.ClearPacketFreshnessState(segState)
	segState.WaitingForKeyframe = waitForKeyframe
	if waitForKeyframe {
		segState.WaitingKeyframeSince = time.Now()
	} else {
		segState.WaitingKeyframeSince = time.Time{}
	}
	hlswriter.ReleasePendingBuffers(segState)

	if reason != "" {
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Debugf("HLS discontinuity scheduled (uid:%s): %s", uid, reason)
	}
}
