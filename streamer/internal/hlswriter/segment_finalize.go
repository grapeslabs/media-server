package hlswriter

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlsarchive"
	"videostream/internal/hlsbitrate"
	"videostream/internal/logging"
)

func resetRejectedSegmentState(state *SegmentState, resetStartPTS bool, resetVideoStartFlags bool) {
	if state == nil {
		return
	}
	resetMuxerIOStateWithStartPTS(state, resetStartPTS)
	resetSegmentTimingState(state)
	resetSegmentWaitState(state)
	resetSegmentStartupState(state)
	resetSegmentCounters(state)
	if resetVideoStartFlags {
		resetSegmentVideoStartFlags(state)
	}
}

func resetFinalizedSegmentState(state *SegmentState, resetStartPTS bool) {
	if state == nil {
		return
	}
	if state.Ctx != nil {
		state.Ctx.Free()
	}
	resetMuxerIOStateWithStartPTS(state, resetStartPTS)
	resetSegmentTimingState(state)
	resetSegmentAVSyncState(state)
	resetSegmentWaitState(state)
	resetSegmentStartupState(state)
	resetSegmentCounters(state)
	resetSegmentVideoStartFlags(state)
}

func discardCurrentSegment(state *SegmentState, resetStartPTS bool, resetVideoStartFlags bool, armDiscontinuity bool) {
	if state == nil {
		return
	}
	if state.TmpPath != "" {
		_ = os.Remove(state.TmpPath)
	}
	if state.Ctx != nil {
		state.Ctx.Free()
	}
	resetRejectedSegmentState(state, resetStartPTS, resetVideoStartFlags)
	if armDiscontinuity {
		state.PendingDiscontinuity = true
		state.DiscontinuityResetDone = false
	}
}

func finalizeTransitionDrop(state *SegmentState, waitForVideoBoundary bool) {
	if state == nil {
		return
	}
	discardCurrentSegment(state, true, true, true)
	state.PendingAudioSwitchTransition = true
	state.PendingAudioSwitchRollback = false
	state.WaitingForKeyframe = waitForVideoBoundary
	if waitForVideoBoundary {
		state.WaitingKeyframeSince = time.Now()
	} else {
		state.WaitingKeyframeSince = time.Time{}
	}
}

func finalizePublishedSegment(state *SegmentState, sc *config.StreamConfig, hourRel, fullDir, finalPath string, dur float64, dataSize int64) {
	if state == nil || sc == nil {
		return
	}

	relPath := filepath.ToSlash(filepath.Join(hourRel, filepath.Base(finalPath)))
	clearInvalidAVSegmentState(state)
	logging.Debugf("wrote %s (%d bytes) dur=%.3f", finalPath, dataSize, dur)

	publishedAt := time.Now()
	state.CompletedSegments++
	state.LastCompletedAt = publishedAt
	hlsbitrate.AddBitrateSampleAt(sc.StreamUID, dataSize, dur, publishedAt)

	currentSignature := segmentCodecSignatureFromState(state)
	signatureChanged := shouldForceDiscontinuityByCodecSignature(state, currentSignature)
	if signatureChanged {
		logging.Warnf("CloseCurrentSegment: forcing discontinuity due published codec signature change uid=%s path=%s prev=%s current=%s",
			sc.StreamUID, finalPath, state.LastPublishedCodecSignature, currentSignature)
	}

	wasPending := state.PendingDiscontinuity || signatureChanged
	if wasPending {
		state.LivePlaylist = append(state.LivePlaylist, "#EXT-X-DISCONTINUITY")
		state.PendingDiscontinuity = false
	}
	state.DiscontinuityResetDone = false
	state.LivePlaylist = append(state.LivePlaylist, fmt.Sprintf("#EXTINF:%.3f,", dur), relPath)
	beforeTrim := append([]string(nil), state.LivePlaylist...)
	state.LivePlaylist = trimLivePlaylist(state, sc.SegmentDuration)
	if sc.ArchiveDisabled {
		removed := diffPlaylistSegments(beforeTrim, state.LivePlaylist)
		removeLiveOnlySegments(sc, removed)
	}
	WriteLivePlaylist(state, sc)

	if !sc.ArchiveDisabled {
		newEntry := hlsarchive.ArchiveEntry{
			Duration:      dur,
			Filename:      filepath.Base(finalPath),
			Discontinuity: wasPending,
		}
		if err := hlsarchive.AppendHourArchive(fullDir, newEntry); err != nil {
			logging.Warnf("append hour archive failed: %v", err)
		}
	}
	if currentSignature != "" {
		state.LastPublishedCodecSignature = currentSignature
		state.HasLastPublishedCodecSignature = true
	}
	if !state.SegmentTransitionAudioSwitch && !state.SegmentEndedByAudioSwitch {
		clearAudioTransitionSequence(state)
	}

	resetFinalizedSegmentState(state, true)
}

func finalizeAbortedSegment(state *SegmentState) {
	if state == nil {
		return
	}
	if state.TmpPath != "" {
		logging.Warnf("AbortCurrentSegment: removing aborted segment %s", state.TmpPath)
		_ = os.Remove(state.TmpPath)
		state.TmpPath = ""
	}

	resetMuxerIOStateWithStartPTS(state, false)
	state.LastParamHash = nil
	resetSegmentTimingState(state)
	resetSegmentAVSyncState(state)
	resetSegmentWaitState(state)
	resetSegmentStartupState(state)
	resetSegmentCounters(state)
	ReleasePendingBuffers(state)
	ClearPacketFreshnessState(state)
	clearAudioTransitionSequence(state)
	clearInvalidAVSegmentState(state)
	MarkTimelineDiscontinuity(state)
	state.PendingDiscontinuity = true
}
