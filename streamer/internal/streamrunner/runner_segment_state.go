package streamrunner

import (
	"sync/atomic"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
)

func cloneNoTSReconnectSuppressUntil(src map[int]time.Time) map[int]time.Time {
	if len(src) == 0 {
		return nil
	}
	cloned := make(map[int]time.Time, len(src))
	for idx, ts := range src {
		cloned[idx] = ts
	}
	return cloned
}

func cloneNoTSReconnectLastStreak(src map[int]int64) map[int]int64 {
	if len(src) == 0 {
		return nil
	}
	cloned := make(map[int]int64, len(src))
	for idx, streak := range src {
		cloned[idx] = streak
	}
	return cloned
}

func resetTransientSegmentState(state *hlswriter.SegmentState) {
	if state == nil {
		return
	}

	state.StreamMap = nil
	state.OutStreamMedia = nil
	state.Timeline = nil
	hlswriter.ClearMuxerTimestampFloors(state)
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
	state.PendingAudioSwitchTransition = false
	state.PendingAudioSwitchRollback = false
	state.LastAudioCodecSwitchAt = time.Time{}
	state.LastAudioCodecSwitchStream = 0
	state.LastAudioCodecSwitchFrom = 0
	state.LastAudioCodecSwitchTo = 0
	state.AudioCodecFlapSuppressUntil = time.Time{}
	state.SegmentTransitionAudioSwitch = false
	state.SegmentTransitionRollback = false
	state.SegmentEndedByAudioSwitch = false
	state.SegmentEndedByAVSplit = false
	state.PostMismatchRecoveryGuard = false
	state.SegmentAudioTimingDiscontinuity = false
	state.SegmentAudioValidPackets = nil
	state.SegmentAudioInvalidPackets = nil
	state.SegmentStartCodecSignature = ""
	state.SegmentStartSignatureChanged = false
	state.SegmentActiveVideoFormatChanged = false
	state.SegmentVideoTSCorrections = 0
	state.SegmentAudioTSCorrections = 0
	state.InvalidAVDropStreak = 0
	state.LastInvalidAVDrop = time.Time{}
	state.LastInvalidAVDropLog = time.Time{}
	state.CorruptInputStreak = 0
	state.LastCorruptInputAt = time.Time{}
	state.LastCorruptInputLog = time.Time{}
	state.LastCorruptInputMedia = 0
	state.LastCorruptInputStream = 0
	state.NeedInputReconnect = false
	state.NeedInputReconnectInfo = ""
	state.NeedInputHardReconnect = false
	state.NeedInputHardReconnectInfo = ""
	state.MuxWriteErrStreak = 0
	state.LastMuxWriteErrLog = time.Time{}
	hlswriter.ResetTransitionDropState(state)
	hlswriter.ResetRepeatedSegmentDropState(state)
	state.LastTSCorrectionDiscontinuityAt = time.Time{}
	hlswriter.ReleasePendingBuffers(state)
	hlswriter.ClearPacketFreshnessState(state)
	state.NoTSVideoStreak = nil
	state.NoTSVideoFirstAt = nil
	state.PreferWallclockVideoTS = false
	state.AudioTransitionBaseAudioSignature = ""
	state.AudioTransitionBaseVideoSignature = ""
	state.AudioTransitionTargetAudioSignature = ""
	state.AudioTransitionTargetVideoSignature = ""
}

func resetSegmentStateForReconnectLocked(state *hlswriter.SegmentState, sc *config.StreamConfig) {
	if state == nil {
		return
	}

	// Drop the in-flight segment on reconnect. Publishing it after a stalled
	// input makes the file appear late with an old start timestamp.
	finalizeOrAbortSegment(state, sc, false)
	state.BaseWallTime = time.Time{}
	state.BasePTS = 0
	state.DiscontinuityResetDone = false
	state.CodecOverride = nil
	state.ExtraDataOverride = nil
	state.LastParamHash = nil
	if sc != nil {
		logging.Debugf("HLS wall-clock base reset scheduled after reconnect (uid:%s)", sc.StreamUID)
	}
	state.PendingDiscontinuity = true
	hlswriter.MarkTimelineDiscontinuity(state)
	resetTransientSegmentState(state)
}

func resetSegmentStateForCleanupLocked(state *hlswriter.SegmentState) {
	if state == nil {
		return
	}

	state.LastParamHash = nil
	hlswriter.MarkTimelineDiscontinuity(state)
	resetTransientSegmentState(state)
}

func (r *StreamRunner) resetSegmentStateForReconnect() {
	if r == nil || r.SegState == nil {
		return
	}

	r.HLSWriteMu.Lock()
	defer r.HLSWriteMu.Unlock()

	resetSegmentStateForReconnectLocked(r.SegState, r.SC)
}

func (r *StreamRunner) resetSegmentStateForHardReconnect() {
	if r == nil {
		return
	}

	r.HLSWriteMu.Lock()
	var durabilitySync hlswriter.DurabilitySink
	archiveGapPending := false
	var noTSReconnectSuppressUntil map[int]time.Time
	var noTSReconnectLastStreak map[int]int64
	if r.SegState != nil {
		durabilitySync = r.SegState.DurabilitySync
		archiveGapPending = r.SegState.ArchiveGapPending
		noTSReconnectSuppressUntil = cloneNoTSReconnectSuppressUntil(r.SegState.NoTSReconnectSuppressUntil)
		noTSReconnectLastStreak = cloneNoTSReconnectLastStreak(r.SegState.NoTSReconnectLastStreak)
	}
	r.SegState = &hlswriter.SegmentState{
		ArchiveIndex:               r.ArchiveIndex,
		DurabilitySync:             durabilitySync,
		ArchiveGapPending:          archiveGapPending,
		PendingDiscontinuity:       true,
		DiscontinuityResetDone:     false,
		BaseWallTime:               time.Time{},
		BasePTS:                    0,
		NoTSReconnectSuppressUntil: noTSReconnectSuppressUntil,
		NoTSReconnectLastStreak:    noTSReconnectLastStreak,
	}
	r.HLSWriteMu.Unlock()
	r.clearInputProfileTransition()
	r.LastReconnectReqNs.Store(0)
}

func (r *StreamRunner) markArchiveGapPending() {
	if r == nil {
		return
	}

	r.HLSWriteMu.Lock()
	defer r.HLSWriteMu.Unlock()

	if r.SegState == nil {
		return
	}
	r.SegState.ArchiveGapPending = true
}

func (r *StreamRunner) cleanupSegmentStateForTeardown() {
	if r == nil || r.SegState == nil {
		return
	}

	r.HLSWriteMu.Lock()
	defer r.HLSWriteMu.Unlock()

	publishWrittenSegment := atomic.LoadInt32(&r.State) != StateReconnecting
	finalizeOrAbortSegment(r.SegState, r.SC, publishWrittenSegment)
	hlswriter.StopDurabilitySync(r.SegState)
	resetSegmentStateForCleanupLocked(r.SegState)
}
