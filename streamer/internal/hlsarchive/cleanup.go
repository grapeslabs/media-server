package hlsarchive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
	"videostream/internal/logging"
)

const (
	cleanupBatchSize             = 512
	cleanupThrottleInterval      = 50 * time.Millisecond
	cleanupThrottleBurst         = 16
	cleanupRemoteDeleteRetryCap  = 3
	cleanupRemoteRetryMarkerName = "cleanup.remote-delete.retry"
	cleanupRemoteOrphanMarker    = "cleanup.orphan_remote"
	cleanupOrphanGarbageMinAge   = 30 * time.Minute
	offloadJobStatePending       = "pending"
	offloadJobStateRetryWait     = "retry_wait"
	offloadJobStateInProgress    = "in_progress"
	offloadJobStateDegraded      = "degraded"
	storageStateLocal            = "local"
)

const archiveSegmentNameTimeLayout = "2006-01-02_15-04-05"

var cleanupThrottleSleep = func(d time.Duration) {
	time.Sleep(d)
}

// CleanupArchive removes old archive segments using archive-index cleanup candidates.
func CleanupArchive(sc *config.StreamConfig, depthHours int) {
	outputDir := streamOutputDir(sc)
	if depthHours <= 0 || outputDir == "" {
		return
	}

	now := time.Now().Local()
	threshold := now.Truncate(time.Hour).Add(-time.Duration(depthHours) * time.Hour)

	removedByIndex := cleanupIndexedSegments(sc, threshold)
	removedTmp, removedOrphanTS := cleanupOrphanArchiveGarbage(sc, outputDir)

	if removedByIndex > 0 {
		logging.Infof("CleanupArchive: output=%s removed_segments=%d threshold=%s",
			outputDir, removedByIndex, threshold.Format(time.RFC3339))
	}
	if removedTmp > 0 || removedOrphanTS > 0 {
		logging.Infof("CleanupArchive: output=%s removed_orphan_tmp=%d removed_orphan_ts=%d",
			outputDir, removedTmp, removedOrphanTS)
	}
}

func cleanupOrphanArchiveGarbage(sc *config.StreamConfig, outputDir string) (removedTmp int, removedOrphanTS int) {
	outputDir = strings.TrimSpace(outputDir)
	if outputDir == "" {
		return 0, 0
	}
	var idx *archiveindex.Store
	if opened, err := archiveindex.Acquire(outputDir); err != nil {
		logging.Warnf("CleanupArchive: orphan garbage index check disabled output=%s err=%v", outputDir, err)
	} else {
		idx = opened
		defer func() {
			if relErr := archiveindex.Release(outputDir); relErr != nil {
				logging.Warnf("CleanupArchive: orphan garbage index release failed output=%s err=%v", outputDir, relErr)
			}
		}()
	}

	minAge := cleanupOrphanGarbageMinAge
	if sc != nil && sc.SegmentDuration > 0 {
		activeAge := time.Duration(sc.SegmentDuration*3) * time.Second
		if activeAge > minAge {
			minAge = activeAge
		}
	}
	cutoff := time.Now().Add(-minAge)

	err := filepath.WalkDir(outputDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			logging.Warnf("CleanupArchive: orphan garbage walk failed output=%s path=%s err=%v", outputDir, path, walkErr)
			return nil
		}
		if d == nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		isTmp := strings.HasSuffix(name, ".tmp")
		isTS := strings.HasSuffix(name, ".ts")
		if !isTmp && !isTS {
			return nil
		}
		if ts, ok := archiveGarbageSegmentTime(name); ok && ts.After(cutoff) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			logging.Warnf("CleanupArchive: orphan garbage stat failed output=%s path=%s err=%v", outputDir, path, err)
			return nil
		}
		if info.ModTime().After(cutoff) {
			return nil
		}
		if isTS && archiveFileIndexed(idx, outputDir, path) {
			return nil
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			logging.Warnf("CleanupArchive: orphan garbage remove failed output=%s path=%s err=%v", outputDir, path, err)
			return nil
		}
		if isTmp {
			removedTmp++
		} else {
			removedOrphanTS++
		}
		removeEmptyParents(filepath.Dir(path), outputDir)
		return nil
	})
	if err != nil {
		logging.Warnf("CleanupArchive: orphan garbage scan failed output=%s err=%v", outputDir, err)
	}
	return removedTmp, removedOrphanTS
}

func archiveGarbageSegmentTime(name string) (time.Time, bool) {
	base := strings.TrimSuffix(strings.TrimSpace(name), ".tmp")
	base = strings.TrimSuffix(base, ".ts")
	const prefix = "segment_"
	if !strings.HasPrefix(base, prefix) {
		return time.Time{}, false
	}
	raw := strings.TrimPrefix(base, prefix)
	if len(raw) < len(archiveSegmentNameTimeLayout) {
		return time.Time{}, false
	}
	raw = raw[:len(archiveSegmentNameTimeLayout)]
	t, err := time.ParseInLocation(archiveSegmentNameTimeLayout, raw, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func archiveFileIndexed(idx *archiveindex.Store, outputDir string, path string) bool {
	if idx == nil {
		return true
	}
	rel, err := filepath.Rel(outputDir, path)
	if err != nil {
		logging.Warnf("CleanupArchive: orphan garbage relative path failed output=%s path=%s err=%v", outputDir, path, err)
		return true
	}
	if rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return true
	}
	seg, err := idx.FindSegmentByRelativePath(nil, filepath.ToSlash(rel))
	if err != nil {
		logging.Warnf("CleanupArchive: orphan garbage index lookup failed output=%s relative_path=%s err=%v", outputDir, filepath.ToSlash(rel), err)
		return true
	}
	if seg == nil {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(seg.StorageState), "remote")
}

func cleanupIndexedSegments(sc *config.StreamConfig, threshold time.Time) int {
	outputDir := streamOutputDir(sc)
	if outputDir == "" {
		return 0
	}

	idx, err := archiveindex.Acquire(outputDir)
	if err != nil {
		logging.Warnf("CleanupArchive: open index failed for %s: %v", outputDir, err)
		return 0
	}
	defer func() {
		if relErr := archiveindex.Release(outputDir); relErr != nil {
			logging.Warnf("CleanupArchive: release index failed for %s: %v", outputDir, relErr)
		}
	}()

	removed := 0
	for {
		candidates, err := idx.QueryCleanupCandidates(nil, threshold, cleanupBatchSize)
		if err != nil {
			logging.Warnf("CleanupArchive: query cleanup candidates failed for %s: %v", outputDir, err)
			return removed
		}
		if len(candidates) == 0 {
			return removed
		}

		removedThisPass := 0
		incompleteCount := 0
		var firstIncompleteSegID int64
		var firstIncompleteBackend string
		var firstIncompleteAttempts int
		var firstIncompleteError string
		blockedCount := 0
		var firstBlockedSegID int64
		var firstBlockedRelPath string
		var firstBlockedStorageState string
		for _, seg := range candidates {
			offloadState, warnErr := inspectExpiredOffloadState(idx, seg)
			if warnErr != nil {
				logging.Warnf("CleanupArchive: inspect offload state failed stream_uid=%s segment_id=%d relative_path=%s backend=%s attempts=%d last_error=%s",
					streamUID(sc), seg.ID, seg.RelativePath, "<unknown>", 0, strings.TrimSpace(warnErr.Error()))
			}
			if offloadState.hasIncomplete {
				incompleteCount++
				if firstIncompleteSegID == 0 {
					firstIncompleteSegID = seg.ID
					firstIncompleteBackend = offloadState.backend
					firstIncompleteAttempts = offloadState.attempts
					firstIncompleteError = offloadState.lastError
				}
			}
			if offloadState.hasActiveLease {
				logging.Debugf("CleanupArchive: skip segment with active offload lease stream_uid=%s segment_id=%d relative_path=%s",
					streamUID(sc), seg.ID, seg.RelativePath)
				continue
			}

			ready, blockedUnverified, remoteErr := deleteRemotePayloadsForSegment(sc, idx, seg, offloadState.hasIncomplete)
			if remoteErr != nil {
				logging.Warnf("CleanupArchive: remote payload cleanup failed stream_uid=%s segment_id=%d relative_path=%s backend=%s attempts=%d last_error=%s",
					streamUID(sc), seg.ID, seg.RelativePath, "<unknown>", 0, strings.TrimSpace(remoteErr.Error()))
			}
			if blockedUnverified {
				blockedCount++
				if firstBlockedSegID == 0 {
					firstBlockedSegID = seg.ID
					firstBlockedRelPath = seg.RelativePath
					firstBlockedStorageState = strings.TrimSpace(seg.StorageState)
				}
			}
			if !ready {
				continue
			}

			if !removeLocalPayload(sc, outputDir, seg) {
				continue
			}

			if err := idx.FinalizeExpiredSegmentMetadata(nil, seg.ID); err != nil {
				logging.Warnf("CleanupArchive: finalize metadata failed stream_uid=%s segment_id=%d relative_path=%s backend=%s attempts=%d last_error=%s",
					streamUID(sc), seg.ID, seg.RelativePath, "<unknown>", 0, strings.TrimSpace(err.Error()))
				continue
			}
			removed++
			removedThisPass++
			if cleanupThrottleBurst > 0 && removed%cleanupThrottleBurst == 0 {
				cleanupThrottleSleep(cleanupThrottleInterval)
			}
		}
		if incompleteCount > 0 && firstIncompleteSegID != 0 {
			logging.Warnf(
				"CleanupArchive: expired before offload complete stream_uid=%s segment_id=%d backend=%s attempts=%d last_error=%s pending_segments=%d",
				streamUID(sc),
				firstIncompleteSegID,
				firstIncompleteBackend,
				firstIncompleteAttempts,
				firstIncompleteError,
				incompleteCount,
			)
		}
		if blockedCount > 0 && firstBlockedSegID != 0 {
			logging.Warnf(
				"CleanupArchive: skip segment until remote verified stream_uid=%s segment_id=%d relative_path=%s storage_state=%s blocked_segments=%d",
				streamUID(sc),
				firstBlockedSegID,
				firstBlockedRelPath,
				firstBlockedStorageState,
				blockedCount,
			)
		}

		if removedThisPass == 0 {
			return removed
		}
		if len(candidates) < cleanupBatchSize {
			return removed
		}
	}
}

type offloadInspection struct {
	hasActiveLease bool
	hasIncomplete  bool
	backend        string
	attempts       int
	lastError      string
}

func inspectExpiredOffloadState(idx *archiveindex.Store, seg archiveindex.SegmentRecord) (offloadInspection, error) {
	state := offloadInspection{}
	jobs, err := idx.ListOffloadJobsBySegment(nil, seg.ID)
	if err != nil {
		return state, err
	}
	for _, job := range jobs {
		jobState := strings.TrimSpace(job.State)
		if jobState != offloadJobStatePending &&
			jobState != offloadJobStateRetryWait &&
			jobState != offloadJobStateInProgress &&
			jobState != offloadJobStateDegraded {
			continue
		}
		state.hasIncomplete = true
		if state.backend == "" {
			backend := strings.TrimSpace(job.TargetBackend)
			if backend == "" {
				backend = "<unknown>"
			}
			state.backend = backend
			state.attempts = job.Attempts
			state.lastError = strings.TrimSpace(job.LastError)
		}
		if jobState == offloadJobStateInProgress && job.LeaseExpiresAt != nil && job.LeaseExpiresAt.After(time.Now().UTC()) {
			state.hasActiveLease = true
		}
	}
	return state, nil
}

func deleteRemotePayloadsForSegment(sc *config.StreamConfig, idx *archiveindex.Store, seg archiveindex.SegmentRecord, hasIncompleteOffload bool) (bool, bool, error) {
	if hasIncompleteOffload && strings.TrimSpace(seg.StorageState) == storageStateLocal {
		return false, true, nil
	}

	objects, err := idx.QueryStorageObjectsBySegment(nil, seg.ID)
	if err != nil {
		return false, false, fmt.Errorf("query storage objects: %w", err)
	}
	hints := remoteDeleteHints(objects)
	if len(hints) == 0 {
		if hasIncompleteOffload || strings.TrimSpace(seg.StorageState) != storageStateLocal {
			return false, true, nil
		}
	}
	for _, hint := range hints {
		canProceed, err := deleteRemotePayloadWithRetryCap(sc, idx, seg, hint)
		if err != nil {
			return false, false, err
		}
		if !canProceed {
			return false, false, nil
		}
	}
	return true, false, nil
}

func deleteRemotePayloadWithRetryCap(sc *config.StreamConfig, idx *archiveindex.Store, seg archiveindex.SegmentRecord, hint archivestorage.BackendHint) (bool, error) {
	retryPrefix := cleanupRetryMarkerPrefix(seg, hint)
	attempts, err := idx.CountArchiveMarkersBySegmentReasonPrefix(nil, seg.ID, retryPrefix)
	if err != nil {
		return false, fmt.Errorf("count retry markers: %w", err)
	}
	reachedRetryCap := attempts >= cleanupRemoteDeleteRetryCap

	if reachedRetryCap {
		if err := ensureOrphanMarker(sc, idx, seg, hint, attempts, "retry cap reached before delete attempt"); err != nil {
			return false, err
		}
	}

	resolver := activeStorageResolver()
	if resolver == nil {
		return false, fmt.Errorf("storage resolver is not configured")
	}
	delErr := resolver.DeleteWithHints(sc, archivestorage.OpenRequest{
		RelativePath: seg.RelativePath,
		Hints:        []archivestorage.BackendHint{hint},
	})
	if delErr == nil || errors.Is(delErr, archivestorage.ErrNotFound) {
		return true, nil
	}

	attempt := attempts + 1
	if !reachedRetryCap {
		retryReason := fmt.Sprintf("%s attempt=%d last_error=%s",
			retryPrefix, attempt, strings.TrimSpace(delErr.Error()))
		if err := insertMarker(idx, seg, archiveindex.ArchiveMarkerKindLoss, retryReason); err != nil {
			return false, fmt.Errorf("insert retry marker: %w", err)
		}
	}

	logging.Warnf(
		"CleanupArchive: remote payload delete failed stream_uid=%s segment_id=%d relative_path=%s backend=%s attempts=%d last_error=%s",
		streamUID(sc),
		seg.ID,
		seg.RelativePath,
		hint.BackendName,
		attempt,
		strings.TrimSpace(delErr.Error()),
	)

	if reachedRetryCap || attempt < cleanupRemoteDeleteRetryCap {
		return false, nil
	}
	if err := ensureOrphanMarker(sc, idx, seg, hint, attempt, strings.TrimSpace(delErr.Error())); err != nil {
		return false, err
	}
	return false, nil
}

func ensureOrphanMarker(sc *config.StreamConfig, idx *archiveindex.Store, seg archiveindex.SegmentRecord, hint archivestorage.BackendHint, attempts int, lastError string) error {
	orphanPrefix := cleanupOrphanMarkerPrefix(seg, hint)
	count, err := idx.CountArchiveMarkersBySegmentReasonPrefix(nil, seg.ID, orphanPrefix)
	if err != nil {
		return fmt.Errorf("count orphan markers: %w", err)
	}
	if count > 0 {
		return nil
	}

	reason := fmt.Sprintf("%s attempts=%d last_error=%s",
		orphanPrefix, attempts, strings.TrimSpace(lastError))
	if err := insertMarker(idx, seg, archiveindex.ArchiveMarkerKindOrphanRemote, reason); err != nil {
		return fmt.Errorf("insert orphan marker: %w", err)
	}

	logging.Warnf(
		"CleanupArchive: orphan remote payload accepted stream_uid=%s segment_id=%d relative_path=%s backend=%s attempts=%d last_error=%s",
		streamUID(sc),
		seg.ID,
		seg.RelativePath,
		hint.BackendName,
		attempts,
		strings.TrimSpace(lastError),
	)
	return nil
}

func cleanupRetryMarkerPrefix(seg archiveindex.SegmentRecord, hint archivestorage.BackendHint) string {
	return fmt.Sprintf("%s segment_id=%d relative_path=%s backend=%s object_key=%s",
		cleanupRemoteRetryMarkerName,
		seg.ID,
		seg.RelativePath,
		strings.TrimSpace(hint.BackendName),
		strings.TrimSpace(hint.ObjectKey),
	)
}

func cleanupOrphanMarkerPrefix(seg archiveindex.SegmentRecord, hint archivestorage.BackendHint) string {
	return fmt.Sprintf("%s segment_id=%d relative_path=%s backend=%s object_key=%s",
		cleanupRemoteOrphanMarker,
		seg.ID,
		seg.RelativePath,
		strings.TrimSpace(hint.BackendName),
		strings.TrimSpace(hint.ObjectKey),
	)
}

func insertMarker(idx *archiveindex.Store, seg archiveindex.SegmentRecord, kind string, reason string) error {
	start := seg.StartTime.UTC()
	end := seg.EndTime.UTC()
	if !end.After(start) {
		end = start.Add(time.Millisecond)
	}
	segmentID := seg.ID
	_, err := idx.InsertArchiveMarker(nil, archiveindex.ArchiveMarkerInsert{
		SegmentID: &segmentID,
		StartTime: start,
		EndTime:   end,
		Kind:      kind,
		Reason:    reason,
	})
	return err
}

func remoteDeleteHints(objects []archiveindex.StorageObjectRecord) []archivestorage.BackendHint {
	out := make([]archivestorage.BackendHint, 0, len(objects))
	seen := make(map[string]struct{}, len(objects))
	for _, obj := range objects {
		if strings.TrimSpace(obj.State) != storageObjectStateActive {
			continue
		}
		backend := strings.TrimSpace(obj.BackendName)
		if backend == "" || backend == archiveindex.LocalBackendName {
			continue
		}
		if obj.LastVerifiedAt == nil {
			continue
		}
		objectKey := strings.TrimSpace(obj.ObjectKey)
		if objectKey == "" {
			continue
		}
		key := backend + "\n" + objectKey
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, archivestorage.BackendHint{
			BackendName: backend,
			ObjectKey:   objectKey,
		})
	}
	return out
}

func removeLocalPayload(sc *config.StreamConfig, outputDir string, seg archiveindex.SegmentRecord) bool {
	fullPath, resolveErr := archivestorage.ResolvePathWithinOutput(outputDir, seg.RelativePath)
	if resolveErr != nil {
		logging.Warnf("CleanupArchive: resolve local payload failed stream_uid=%s segment_id=%d relative_path=%s backend=%s attempts=%d last_error=%s",
			streamUID(sc), seg.ID, seg.RelativePath, archiveindex.LocalBackendName, 0, strings.TrimSpace(resolveErr.Error()))
		return false
	}
	if err := os.Remove(fullPath); err != nil && !os.IsNotExist(err) {
		logging.Warnf("CleanupArchive: remove local payload failed stream_uid=%s segment_id=%d path=%s backend=%s attempts=%d last_error=%s",
			streamUID(sc), seg.ID, fullPath, archiveindex.LocalBackendName, 0, strings.TrimSpace(err.Error()))
		return false
	}
	removeEmptyParents(filepath.Dir(fullPath), outputDir)
	return true
}

func streamOutputDir(sc *config.StreamConfig) string {
	if sc == nil {
		return ""
	}
	return strings.TrimSpace(sc.OutputDir)
}

func streamUID(sc *config.StreamConfig) string {
	if sc == nil {
		return ""
	}
	return strings.TrimSpace(sc.StreamUID)
}

func removeEmptyParents(startDir, stopDir string) {
	current := filepath.Clean(startDir)
	stop := filepath.Clean(stopDir)
	for current != "" && current != "." && current != stop {
		entries, err := os.ReadDir(current)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(current); err != nil {
			return
		}
		parent := filepath.Dir(current)
		if parent == current {
			return
		}
		current = parent
	}
}
