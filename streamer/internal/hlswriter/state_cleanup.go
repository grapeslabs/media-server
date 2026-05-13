package hlswriter

import (
	"time"

	"github.com/asticode/go-astiav"
)

func freePacketLists(lists map[int][]*astiav.Packet) {
	for _, list := range lists {
		for _, p := range list {
			if p == nil {
				continue
			}
			p.Free()
		}
	}
}

func ReleasePendingBuffers(state *SegmentState) {
	if state == nil {
		return
	}
	if state.PendingAudio != nil {
		freePacketLists(state.PendingAudio)
	}
	state.PendingAudio = nil
	state.PendingAudioTB = nil

	if state.PendingVideo != nil {
		freePacketLists(state.PendingVideo)
	}
	state.PendingVideo = nil
	state.PendingVideoTB = nil
	state.PendingVideoAt = nil
	state.PendingVideoSignature = nil
}

func ClearPacketFreshnessState(state *SegmentState) {
	if state == nil {
		return
	}
	state.AudioPacketSeenAt = nil
	state.NoTSVideoLastWall = nil
	state.NoTSVideoLastBase = nil
	state.NoTSVideoLastLog = nil
}

func resetMuxerIOStateWithStartPTS(state *SegmentState, resetStartPTS bool) {
	if state == nil {
		return
	}
	state.Ctx = nil
	state.Pb = nil
	state.File = nil
	state.StreamMap = nil
	state.OutStreamMedia = nil
	if resetStartPTS {
		state.StartPTS = 0
		state.HasStartPTS = false
	}
	state.FirstPTS = 0
	state.LastPTS = 0
	state.LastPtsUnits = nil
	state.LastMuxerDts = nil
	state.LastMuxerPts = nil
}

func clearMuxerTimestampFloors(state *SegmentState) {
	if state == nil {
		return
	}
	state.LastPtsUnits = nil
	state.LastMuxerDts = nil
	state.LastMuxerPts = nil
	state.LastGlobalMuxerDts = nil
	state.LastGlobalMuxerPts = nil
}

// ClearMuxerTimestampFloors clears per-segment and global mux monotonic floors.
func ClearMuxerTimestampFloors(state *SegmentState) {
	clearMuxerTimestampFloors(state)
}

// ClearLocalMuxerTimestampFloors clears per-segment mux floors and preserves
// global output-clock floors across soft HLS discontinuities.
func ClearLocalMuxerTimestampFloors(state *SegmentState) {
	if state == nil {
		return
	}
	state.LastPtsUnits = nil
	state.LastMuxerDts = nil
	state.LastMuxerPts = nil
}

func resetMuxerIOState(state *SegmentState) {
	resetMuxerIOStateWithStartPTS(state, true)
}

func resetSegmentTimingState(state *SegmentState) {
	if state == nil {
		return
	}
	state.LastVideoSec = 0
	state.LastAudioSec = 0
}

func resetSegmentAVSyncState(state *SegmentState) {
	if state == nil {
		return
	}
	state.AVSyncOffsetSec = 0
	state.AVSyncReady = false
}

func resetSegmentWaitState(state *SegmentState) {
	if state == nil {
		return
	}
	state.WaitingForAudioSync = false
	state.WaitingAudioSince = time.Time{}
	state.WaitingForKeyframe = false
	state.WaitingKeyframeSince = time.Time{}
	state.PendingKeyPTS = 0
	state.VideoTimeShiftSec = 0
	state.VideoConfigWaitSince = time.Time{}
}

func resetSegmentStartupState(state *SegmentState) {
	if state == nil {
		return
	}
	state.StartupWaitSince = time.Time{}
	state.LastStartupWarn = time.Time{}
	state.MuxWriteErrStreak = 0
	state.LastMuxWriteErrLog = time.Time{}
}

func resetSegmentCounters(state *SegmentState) {
	if state == nil {
		return
	}
	state.SegmentVideoPkts = 0
	state.SegmentAudioPkts = 0
	state.SegmentFirstVideo = 0
	state.SegmentLastVideo = 0
	state.SegmentVideoMaxGap = 0
	state.SegmentFirstAudio = 0
	state.SegmentLastAudio = 0
	state.SegmentWriteFailed = false
	state.SegmentWriteFailReason = ""
	state.SegmentVideoOnlyFallbackBlocked = false
}

func resetSegmentAudioExpectationState(state *SegmentState) {
	if state == nil {
		return
	}
	state.SegmentAudioExpectation = nil
}

func resetTransitionDropState(state *SegmentState) {
	if state == nil {
		return
	}
	state.TransitionDropStreak = 0
	state.TransitionDropSince = time.Time{}
	state.LastTransitionDropAt = time.Time{}
}

// ResetTransitionDropState clears repeated transition-drop recovery tracking.
func ResetTransitionDropState(state *SegmentState) {
	resetTransitionDropState(state)
}

func resetRepeatedSegmentDropState(state *SegmentState) {
	if state == nil {
		return
	}
	state.RepeatedSegmentDropStreak = 0
	state.RepeatedSegmentDropSince = time.Time{}
	state.LastRepeatedSegmentDrop = time.Time{}
}

// ResetRepeatedSegmentDropState clears repeated unpublished segment-drop tracking.
func ResetRepeatedSegmentDropState(state *SegmentState) {
	resetRepeatedSegmentDropState(state)
}

func resetSegmentVideoStartFlags(state *SegmentState) {
	if state == nil {
		return
	}
	state.SegmentFirstVideoWritten = false
	state.SegmentFirstVideoHasParamSets = false
	state.SegmentFirstVideoIsKey = false
}
