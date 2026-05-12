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
	if !segmentStart.IsZero() {
		return segmentStart.UTC()
	}
	if !fallback.IsZero() {
		return fallback.UTC().Add(-time.Duration(durationMS) * time.Millisecond)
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
				start = prevEnd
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

func discardCurrentSegment(state *SegmentState, sc *config.StreamConfig, resetStartPTS bool, resetVideoStartFlags bool, armDiscontinuity bool, reason string) {
	if state == nil {
		return
	}
	if state.TmpPath != "" {
		path := state.TmpPath
		var size int64
		if info, err := os.Stat(path); err == nil {
			size = info.Size()
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}
			logging.Warnf("HLS discarded segment remove failed uid=%s path=%s reason=%s err=%v", uid, path, strings.TrimSpace(reason), err)
		} else if size > 0 || armDiscontinuity {
			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}
			cleanReason := strings.TrimSpace(reason)
			if cleanReason == "" {
				cleanReason = "discarded segment"
			}
			logging.Infof("HLS discarded segment removed uid=%s path=%s bytes=%d reason=%s arm_discontinuity=%t",
				uid, path, size, cleanReason, armDiscontinuity)
		}
	}
	if state.Ctx != nil {
		state.Ctx.Free()
	}
	resetRejectedSegmentState(state, resetStartPTS, resetVideoStartFlags)
	if armDiscontinuity {
		ReleasePendingBuffers(state)
		ClearPacketFreshnessState(state)
		state.PendingDiscontinuity = true
		state.DiscontinuityResetDone = false
		MarkTimelineDiscontinuity(state)
		ClearLocalMuxerTimestampFloors(state)
	}
}

func finalizeTransitionDrop(state *SegmentState, sc *config.StreamConfig, waitForVideoBoundary bool, rearmTransition bool) {
	if state == nil {
		return
	}
	discardCurrentSegment(state, sc, true, true, true, "transition recovery")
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
	if state.InvalidAVDropStreak > 0 {
		logging.Infof("HLS segment publication recovered uid=%s path=%s previous_invalid_av_drops=%d dur=%.3f bytes=%d",
			sc.StreamUID, finalPath, state.InvalidAVDropStreak, dur, dataSize)
	}
	clearInvalidAVSegmentState(state)
	logging.Debugf("wrote %s (%d bytes) dur=%.3f", finalPath, dataSize, dur)

	publishedAt := time.Now()

	currentSignature := segmentCodecSignatureFromState(state)
	signatureChanged := shouldForceDiscontinuityByCodecSignature(state, currentSignature)
	if signatureChanged {
		logging.Debugf("CloseCurrentSegment: forcing discontinuity due published codec signature change uid=%s path=%s prev=%s current=%s",
			sc.StreamUID, finalPath, state.LastPublishedCodecSignature, currentSignature)
	}

	wasPending := state.PendingDiscontinuity || signatureChanged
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
	}

	if !sc.ArchiveDisabled {
		durationMS := int64(math.Round(dur * 1000.0))
		if durationMS <= 0 {
			durationMS = 1
		}
		if idx == nil {
			logging.Errorf("archive.index.unavailable: uid=%s path=%s", sc.StreamUID, relPath)
			_ = os.Remove(finalPath)
			state.PendingDiscontinuity = true
			resetFinalizedSegmentState(state, true)
			return
		}
		observedStart := normalizeArchiveObservedStart(state.SegmentStartTime, publishedAt, durationMS)
		segmentStart, segmentEnd, gapApplied := resolveStableArchiveInterval(idx, state, observedStart, durationMS)
		state.ArchiveGapPending = false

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
			_ = os.Remove(finalPath)
			state.PendingDiscontinuity = true
			resetFinalizedSegmentState(state, true)
			return
		}
		if gapApplied {
			logging.Debugf("archive.timeline.gap_applied uid=%s gap_start=%s segment=%s",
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

	state.CompletedSegments++
	state.LastCompletedAt = publishedAt
	hlsbitrate.AddBitrateSampleAt(sc.StreamUID, dataSize, dur, publishedAt)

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

	if idx != nil {
		content, _ := GlobalLivePlaylistStore.Load(sc.StreamUID)
		if err := idx.UpsertLiveState(context.Background(), state.MediaSequence, content); err != nil {
			logging.Warnf("archive.index.live_state_write_err: uid=%s sequence=%d err=%v", sc.StreamUID, state.MediaSequence, err)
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

func finalizeAbortedSegment(state *SegmentState, sc *config.StreamConfig) {
	if state == nil {
		return
	}
	if state.TmpPath != "" {
		path := state.TmpPath
		var size int64
		if info, err := os.Stat(path); err == nil {
			size = info.Size()
		}
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			logging.Warnf("AbortCurrentSegment: aborted segment remove failed uid=%s path=%s err=%v", uid, path, err)
		} else if size > 0 {
			logging.Infof("AbortCurrentSegment: aborted segment removed uid=%s path=%s bytes=%d reason=segment abort", uid, path, size)
		} else {
			logging.Debugf("AbortCurrentSegment: removed empty aborted segment uid=%s path=%s", uid, path)
		}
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
