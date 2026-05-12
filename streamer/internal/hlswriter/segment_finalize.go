package hlswriter

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"videostream/internal/archiveindex"
	"videostream/internal/config"
	"videostream/internal/hlsbitrate"
	"videostream/internal/logging"
)

const archiveReconnectGapMin = time.Second

func normalizeArchiveObservedStart(segmentStart time.Time, fallback time.Time, durationMS int64) time.Time {
	if durationMS <= 0 {
		durationMS = 1
	}
	if !fallback.IsZero() {
		return fallback.UTC().Add(-time.Duration(durationMS) * time.Millisecond)
	}
	if !segmentStart.IsZero() {
		return segmentStart.UTC()
	}
	return time.Now().UTC().Add(-time.Duration(durationMS) * time.Millisecond)
}

func resolveStableArchiveInterval(
	idx *archiveindex.Store,
	state *SegmentState,
	observedStart time.Time,
	durationMS int64,
) (start time.Time, end time.Time, gapApplied bool) {
	if durationMS <= 0 {
		durationMS = 1
	}
	start = observedStart.UTC()
	if start.IsZero() {
		start = time.Now().UTC()
	}

	if idx != nil {
		latest, err := idx.QueryLatestSegments(context.Background(), 1)
		if err != nil {
			logging.Warnf("archive.index.timeline_query_err: err=%v", err)
		} else if len(latest) > 0 {
			prevEnd := latest[len(latest)-1].EndTime.UTC()
			delta := observedStart.Sub(prevEnd)
			switch {
			case delta >= archiveReconnectGapMin:
				start = observedStart.UTC()
				gapApplied = true
			case delta <= -archiveReconnectGapMin:
				start = observedStart.UTC()
			default:
				start = prevEnd
			}
		}
	}

	end = start.Add(time.Duration(durationMS) * time.Millisecond)
	if !end.After(start) {
		end = start.Add(time.Millisecond)
	}
	return start, end, gapApplied
}

func resetRejectedSegmentState(state *SegmentState, resetStartPTS bool, resetVideoStartFlags bool) {
	if state == nil {
		return
	}
	resetMuxerIOStateWithStartPTS(state, resetStartPTS)
	resetSegmentTimingState(state)
	resetSegmentWaitState(state)
	resetSegmentStartupState(state)
	resetSegmentCounters(state)
	resetSegmentAudioExpectationState(state)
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
	resetSegmentAudioExpectationState(state)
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
		MarkTimelineDiscontinuity(state)
		ClearLocalMuxerTimestampFloors(state)
	}
}

func finalizeTransitionDrop(state *SegmentState, waitForVideoBoundary bool, rearmTransition bool) {
	if state == nil {
		return
	}
	discardCurrentSegment(state, true, true, true)
	ClearLocalMuxerTimestampFloors(state)
	state.PendingAudioSwitchTransition = rearmTransition
	state.PendingAudioSwitchRollback = false
	state.WaitingForKeyframe = waitForVideoBoundary
	if waitForVideoBoundary {
		state.WaitingKeyframeSince = time.Now()
	} else {
		state.WaitingKeyframeSince = time.Time{}
	}
}

func finalizePublishedSegment(state *SegmentState, sc *config.StreamConfig, hourRel, finalPath string, dur float64, dataSize int64) {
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

	idx := state.ArchiveIndex
	release := func() {}
	if idx == nil && strings.TrimSpace(sc.OutputDir) != "" {
		var err error
		idx, err = archiveindex.Acquire(sc.OutputDir)
		if err != nil {
			logging.Errorf("archive.index.acquire_err: uid=%s output=%s err=%v", sc.StreamUID, sc.OutputDir, err)
		} else {
			release = func() {
				if relErr := archiveindex.Release(sc.OutputDir); relErr != nil {
					logging.Warnf("archive.index.release_err: uid=%s err=%v", sc.StreamUID, relErr)
				}
			}
		}
	}
	if idx != nil {
		defer release()
		content, _ := GlobalLivePlaylistStore.Load(sc.StreamUID)
		if err := idx.UpsertLiveState(context.Background(), state.MediaSequence, content); err != nil {
			logging.Warnf("archive.index.live_state_write_err: uid=%s sequence=%d err=%v", sc.StreamUID, state.MediaSequence, err)
		}
	}

	if !sc.ArchiveDisabled {
		durationMS := int64(math.Round(dur * 1000.0))
		if durationMS <= 0 {
			durationMS = 1
		}
		observedStart := normalizeArchiveObservedStart(state.SegmentStartTime, publishedAt, durationMS)
		segmentStart, segmentEnd, gapApplied := resolveStableArchiveInterval(idx, state, observedStart, durationMS)
		state.ArchiveGapPending = false

		if idx != nil {
			targetBackend := strings.TrimSpace(sc.ArchiveOffloadBackend)
			writeResult, err := idx.InsertSegmentWithOptionalOffload(context.Background(), archiveindex.SegmentInsert{
				StartTime:     segmentStart,
				EndTime:       segmentEnd,
				DurationMS:    durationMS,
				Discontinuity: wasPending,
				RelativePath:  relPath,
				SizeBytes:     dataSize,
				StorageState:  "local",
			}, targetBackend)
			if err != nil {
				logging.Errorf("archive.index.write_err: uid=%s path=%s err=%v", sc.StreamUID, relPath, err)
			} else {
				if gapApplied {
					logging.Infof("archive.timeline.gap_applied uid=%s gap_start=%s segment=%s",
						sc.StreamUID, segmentStart.Format(time.RFC3339Nano), relPath)
				}
				if targetBackend != "" {
					NotifyOffloadSegmentEnqueued(OffloadSegmentEnqueuedEvent{
						StreamUID:     sc.StreamUID,
						OutputDir:     sc.OutputDir,
						SegmentID:     writeResult.SegmentID,
						TargetBackend: targetBackend,
						Created:       writeResult.OffloadJobCreated,
					})
				}
			}
		}
	}
	if currentSignature != "" {
		state.LastPublishedCodecSignature = currentSignature
		state.HasLastPublishedCodecSignature = true
	}
	state.VideoOnlyFallbackHoldUntil = time.Time{}
	state.PostMismatchRecoveryGuard = false
	resetTransitionDropState(state)
	state.LastTSCorrectionDiscontinuityAt = time.Time{}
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
	resetSegmentAudioExpectationState(state)
	state.VideoOnlyFallbackHoldUntil = time.Time{}
	state.PostMismatchRecoveryGuard = false
	ReleasePendingBuffers(state)
	ClearPacketFreshnessState(state)
	clearAudioTransitionSequence(state)
	clearInvalidAVSegmentState(state)
	resetTransitionDropState(state)
	state.LastTSCorrectionDiscontinuityAt = time.Time{}
	MarkTimelineDiscontinuity(state)
	state.PendingDiscontinuity = true
}
