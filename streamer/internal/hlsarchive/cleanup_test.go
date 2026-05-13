package hlsarchive

import (
	"bytes"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
)

type cleanupDeleteBackend struct {
	name       string
	deleteFn   func(ref archivestorage.ObjectRef) error
	deleteRefs []archivestorage.ObjectRef
}

func (b *cleanupDeleteBackend) Name() string {
	return b.name
}

func (b *cleanupDeleteBackend) Open(*config.StreamConfig, archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
	return nil, archivestorage.ErrNotFound
}

func (b *cleanupDeleteBackend) Put(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, nil
}

func (b *cleanupDeleteBackend) Stat(*config.StreamConfig, archivestorage.ObjectRef) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, archivestorage.ErrNotFound
}

func (b *cleanupDeleteBackend) Delete(_ *config.StreamConfig, ref archivestorage.ObjectRef) error {
	b.deleteRefs = append(b.deleteRefs, ref)
	if b.deleteFn == nil {
		return nil
	}
	return b.deleteFn(ref)
}

func setCleanupResolver(t *testing.T, remotes ...archivestorage.WritableBackend) {
	t.Helper()
	prevResolver := archivestorage.DefaultResolver
	local := &cleanupDeleteBackend{name: archiveindex.LocalBackendName}
	resolver := archivestorage.NewWritableResolver(local, remotes...)
	archivestorage.DefaultResolver = resolver
	SetStorageResolver(resolver)
	t.Cleanup(func() {
		SetStorageResolver(nil)
		archivestorage.DefaultResolver = prevResolver
	})
}

func insertCleanupSegment(t *testing.T, idx *archiveindex.Store, end time.Time, relPath string, storageState string) int64 {
	t.Helper()
	start := end.Add(-4 * time.Second)
	id, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     start,
		EndTime:       end,
		DurationMS:    4000,
		Discontinuity: false,
		RelativePath:  relPath,
		SizeBytes:     1024,
		StorageState:  storageState,
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal(%q) failed: %v", relPath, err)
	}
	return id
}

func insertVerifiedRemoteObject(t *testing.T, idx *archiveindex.Store, segmentID int64, backendName, objectKey string, verifiedAt time.Time) {
	t.Helper()
	jobID, err := idx.InsertOffloadJob(nil, archiveindex.OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: backendName,
		State:         "pending",
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}
	if err := idx.CommitVerifiedOffload(nil, archiveindex.CommitVerifiedOffloadInput{
		JobID:     jobID,
		SegmentID: segmentID,
		Remote: archiveindex.VerifiedStorageObject{
			BackendName: backendName,
			ObjectKey:   objectKey,
			SizeBytes:   1024,
			VerifiedAt:  verifiedAt,
		},
	}); err != nil {
		t.Fatalf("CommitVerifiedOffload() failed: %v", err)
	}
}

func writeCleanupPayload(t *testing.T, outputDir string, relPath string) string {
	t.Helper()
	fullPath := filepath.Join(outputDir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", filepath.Dir(fullPath), err)
	}
	if err := os.WriteFile(fullPath, []byte("payload"), 0o644); err != nil {
		t.Fatalf("WriteFile(%q) failed: %v", fullPath, err)
	}
	return fullPath
}

func sortedSegmentPaths(t *testing.T, idx *archiveindex.Store, around time.Time) []string {
	t.Helper()
	rows, err := idx.QuerySegmentsByStartRange(nil, around.Add(-24*time.Hour), around.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("QuerySegmentsByStartRange() failed: %v", err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.RelativePath)
	}
	sort.Strings(out)
	return out
}

func allMarkerReasons(t *testing.T, idx *archiveindex.Store, around time.Time) []archiveindex.ArchiveMarkerRecord {
	t.Helper()
	markers, err := idx.QueryArchiveMarkersOverlap(nil, around.Add(-24*time.Hour), around.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("QueryArchiveMarkersOverlap() failed: %v", err)
	}
	return markers
}

func markerReasonsBySegment(t *testing.T, idx *archiveindex.Store, segmentID int64, around time.Time) []string {
	t.Helper()
	markers := allMarkerReasons(t, idx, around)
	out := make([]string, 0, len(markers))
	for _, marker := range markers {
		if marker.SegmentID == nil || *marker.SegmentID != segmentID {
			continue
		}
		out = append(out, marker.Reason)
	}
	return out
}

func TestCleanupArchiveUsesIndexCandidates(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)

	now := time.Now().In(time.Local).Truncate(time.Second)
	oldEnd := now.Add(-4 * time.Hour)
	oldHour := oldEnd.Format("2006/01/02/15")
	keepEnd := now.Add(-10 * time.Minute)
	keepHour := keepEnd.Format("2006/01/02/15")

	oldIndexedRel := filepath.ToSlash(filepath.Join(oldHour, "segment_old_indexed.ts"))
	oldMissingRel := filepath.ToSlash(filepath.Join(oldHour, "segment_old_missing.ts"))
	keepRel := filepath.ToSlash(filepath.Join(keepHour, "segment_keep.ts"))
	staleUnindexedRel := filepath.ToSlash(filepath.Join(now.Add(-12*time.Hour).Format("2006/01/02/15"), "stale_unindexed.ts"))

	oldIndexedPath := writeCleanupPayload(t, outputDir, oldIndexedRel)
	_ = writeCleanupPayload(t, outputDir, keepRel)
	staleUnindexedPath := writeCleanupPayload(t, outputDir, staleUnindexedRel)
	if err := os.Chtimes(staleUnindexedPath, oldEnd, oldEnd); err != nil {
		t.Fatalf("Chtimes(%q) failed: %v", staleUnindexedPath, err)
	}

	insertCleanupSegment(t, idx, oldEnd, oldIndexedRel, "local")
	insertCleanupSegment(t, idx, oldEnd.Add(-time.Minute), oldMissingRel, "local")
	insertCleanupSegment(t, idx, keepEnd, keepRel, "local")

	CleanupArchive(&config.StreamConfig{
		StreamUID: "stream-cleanup-index-candidates",
		OutputDir: outputDir,
	}, 2)

	if _, err := os.Stat(oldIndexedPath); !os.IsNotExist(err) {
		t.Fatalf("indexed old payload must be removed, stat err=%v", err)
	}
	if _, err := os.Stat(staleUnindexedPath); !os.IsNotExist(err) {
		t.Fatalf("unindexed stale payload must be removed by cleanup, stat err=%v", err)
	}

	got := sortedSegmentPaths(t, idx, now)
	if len(got) != 1 || got[0] != keepRel {
		t.Fatalf("remaining index rows = %v, want [%s]", got, keepRel)
	}
}

func TestCleanupArchiveRemovesStaleOrphanTmpAndSegments(t *testing.T) {
	outputDir := t.TempDir()
	now := time.Now()

	oldTmp := filepath.Join(outputDir, "2026", "04", "30", "09", "segment_old.ts.tmp")
	oldZeroTS := filepath.Join(outputDir, "2026", "04", "30", "09", "segment_zero.ts")
	recentTmp := filepath.Join(outputDir, "2026", "04", "30", "10", "segment_active.ts.tmp")
	freshNamedTmp := filepath.Join(outputDir, now.Format("2006"), now.Format("01"), now.Format("02"), now.Format("15"), "segment_"+now.Format("2006-01-02_15-04-05")+".ts.tmp")
	oldPayload := filepath.Join(outputDir, "2026", "04", "30", "09", "segment_payload.ts")
	for _, path := range []string{oldTmp, oldZeroTS, recentTmp, freshNamedTmp, oldPayload} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("MkdirAll(%q) failed: %v", filepath.Dir(path), err)
		}
	}
	if err := os.WriteFile(oldTmp, []byte("partial"), 0o644); err != nil {
		t.Fatalf("WriteFile(oldTmp) failed: %v", err)
	}
	if err := os.WriteFile(oldZeroTS, nil, 0o644); err != nil {
		t.Fatalf("WriteFile(oldZeroTS) failed: %v", err)
	}
	if err := os.WriteFile(recentTmp, []byte("active"), 0o644); err != nil {
		t.Fatalf("WriteFile(recentTmp) failed: %v", err)
	}
	if err := os.WriteFile(freshNamedTmp, []byte("active-by-name"), 0o644); err != nil {
		t.Fatalf("WriteFile(freshNamedTmp) failed: %v", err)
	}
	if err := os.WriteFile(oldPayload, []byte("payload"), 0o644); err != nil {
		t.Fatalf("WriteFile(oldPayload) failed: %v", err)
	}
	oldTime := now.Add(-cleanupOrphanGarbageMinAge - time.Minute)
	for _, path := range []string{oldTmp, oldZeroTS, freshNamedTmp, oldPayload} {
		if err := os.Chtimes(path, oldTime, oldTime); err != nil {
			t.Fatalf("Chtimes(%q) failed: %v", path, err)
		}
	}

	CleanupArchive(&config.StreamConfig{
		StreamUID:       "stream-cleanup-orphan-garbage",
		OutputDir:       outputDir,
		SegmentDuration: 10,
	}, 2)

	if _, err := os.Stat(oldTmp); !os.IsNotExist(err) {
		t.Fatalf("stale orphan tmp must be removed, stat err=%v", err)
	}
	if _, err := os.Stat(oldZeroTS); !os.IsNotExist(err) {
		t.Fatalf("stale zero-byte ts must be removed, stat err=%v", err)
	}
	if _, err := os.Stat(recentTmp); err != nil {
		t.Fatalf("recent tmp must be preserved, stat err=%v", err)
	}
	if _, err := os.Stat(freshNamedTmp); err != nil {
		t.Fatalf("fresh timestamp tmp must be preserved even with stale mtime, stat err=%v", err)
	}
	if _, err := os.Stat(oldPayload); !os.IsNotExist(err) {
		t.Fatalf("non-empty unindexed ts payload must be removed, stat err=%v", err)
	}
}

func TestCleanupArchivePreservesIndexedZeroByteSegments(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)
	now := time.Now()

	relPath := filepath.ToSlash(filepath.Join(now.Add(-2*time.Hour).Format("2006/01/02/15"), "segment_indexed_zero.ts"))
	fullPath := filepath.Join(outputDir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", filepath.Dir(fullPath), err)
	}
	if err := os.WriteFile(fullPath, nil, 0o644); err != nil {
		t.Fatalf("WriteFile(indexed zero ts) failed: %v", err)
	}
	oldTime := now.Add(-cleanupOrphanGarbageMinAge - time.Minute)
	if err := os.Chtimes(fullPath, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes(%q) failed: %v", fullPath, err)
	}
	segmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     oldTime.Add(-4 * time.Second),
		EndTime:       oldTime,
		DurationMS:    4000,
		Discontinuity: false,
		RelativePath:  relPath,
		SizeBytes:     0,
		StorageState:  "local",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}

	CleanupArchive(&config.StreamConfig{
		StreamUID:       "stream-cleanup-indexed-zero",
		OutputDir:       outputDir,
		SegmentDuration: 10,
	}, 2)

	if _, err := os.Stat(fullPath); err != nil {
		t.Fatalf("indexed zero-byte TS must be preserved, stat err=%v", err)
	}
	segmentRow, err := idx.FindSegmentByID(nil, segmentID)
	if err != nil {
		t.Fatalf("FindSegmentByID() failed: %v", err)
	}
	if segmentRow == nil {
		t.Fatal("indexed zero-byte TS row must be preserved")
	}
}

func TestCleanupArchiveRemovesRemoteIndexedZeroByteLocalGarbage(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)
	now := time.Now()

	relPath := filepath.ToSlash(filepath.Join(now.Add(-2*time.Hour).Format("2006/01/02/15"), "segment_remote_indexed_zero.ts"))
	fullPath := filepath.Join(outputDir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", filepath.Dir(fullPath), err)
	}
	if err := os.WriteFile(fullPath, nil, 0o644); err != nil {
		t.Fatalf("WriteFile(remote indexed zero ts) failed: %v", err)
	}
	oldTime := now.Add(-cleanupOrphanGarbageMinAge - time.Minute)
	if err := os.Chtimes(fullPath, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes(%q) failed: %v", fullPath, err)
	}
	segmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     oldTime.Add(-4 * time.Second),
		EndTime:       oldTime,
		DurationMS:    4000,
		Discontinuity: false,
		RelativePath:  relPath,
		SizeBytes:     0,
		StorageState:  "local",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
	updateSegmentStorageStateForTest(t, idx.DBPath(), segmentID, "remote")
	deleteStorageObjectForBackendForTest(t, idx.DBPath(), segmentID, archiveindex.LocalBackendName)
	insertStorageObjectForTest(t, idx.DBPath(), segmentID, "archive-s3", "remote/"+relPath, "active")

	CleanupArchive(&config.StreamConfig{
		StreamUID:       "stream-cleanup-remote-indexed-zero",
		OutputDir:       outputDir,
		SegmentDuration: 10,
	}, 2)

	if _, err := os.Stat(fullPath); !os.IsNotExist(err) {
		t.Fatalf("remote-only indexed zero-byte local TS must be removed, stat err=%v", err)
	}
	segmentRow, err := idx.FindSegmentByID(nil, segmentID)
	if err != nil {
		t.Fatalf("FindSegmentByID() failed: %v", err)
	}
	if segmentRow == nil {
		t.Fatal("remote segment metadata must be preserved")
	}
}

func TestCleanupArchiveAppliesThrottleAfterBurst(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)

	now := time.Now().In(time.Local).Truncate(time.Second)
	oldEnd := now.Add(-6 * time.Hour)
	hourRel := oldEnd.Format("2006/01/02/15")

	segmentCount := cleanupThrottleBurst + 1
	for i := 0; i < segmentCount; i++ {
		relPath := filepath.ToSlash(filepath.Join(hourRel, "segment_throttle_"+strconv.Itoa(i)+".ts"))
		_ = writeCleanupPayload(t, outputDir, relPath)
		insertCleanupSegment(t, idx, oldEnd.Add(-time.Duration(i)*time.Second), relPath, "local")
	}

	prevSleep := cleanupThrottleSleep
	sleepCalls := 0
	var slept []time.Duration
	cleanupThrottleSleep = func(d time.Duration) {
		sleepCalls++
		slept = append(slept, d)
	}
	t.Cleanup(func() {
		cleanupThrottleSleep = prevSleep
	})

	CleanupArchive(&config.StreamConfig{
		StreamUID: "stream-cleanup-throttle",
		OutputDir: outputDir,
	}, 2)

	if sleepCalls != 1 {
		t.Fatalf("cleanup throttle sleep calls = %d, want 1", sleepCalls)
	}
	if len(slept) != 1 || slept[0] != cleanupThrottleInterval {
		t.Fatalf("cleanup throttle durations = %v, want [%s]", slept, cleanupThrottleInterval)
	}
}

func TestCleanupArchiveRejectsUnsafePath(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)

	now := time.Now().In(time.Local).Truncate(time.Second)
	oldEnd := now.Add(-6 * time.Hour)

	unsafeRel := "../segment_escape.ts"
	unsafePath := filepath.Join(filepath.Dir(outputDir), "segment_escape.ts")
	if err := os.WriteFile(unsafePath, []byte("outside"), 0o644); err != nil {
		t.Fatalf("WriteFile(%q) failed: %v", unsafePath, err)
	}

	validRel := filepath.ToSlash(filepath.Join(oldEnd.Format("2006/01/02/15"), "segment_valid.ts"))
	validPath := writeCleanupPayload(t, outputDir, validRel)

	insertCleanupSegment(t, idx, oldEnd, unsafeRel, "local")
	insertCleanupSegment(t, idx, oldEnd.Add(-time.Minute), validRel, "local")

	CleanupArchive(&config.StreamConfig{
		StreamUID: "stream-cleanup-unsafe-path",
		OutputDir: outputDir,
	}, 2)

	if _, err := os.Stat(unsafePath); err != nil {
		t.Fatalf("unsafe outside path must not be deleted, stat err=%v", err)
	}
	if _, err := os.Stat(validPath); !os.IsNotExist(err) {
		t.Fatalf("valid indexed payload must be deleted, stat err=%v", err)
	}

	got := sortedSegmentPaths(t, idx, now)
	if len(got) != 1 || got[0] != unsafeRel {
		t.Fatalf("remaining index rows = %v, want [%s]", got, unsafeRel)
	}
}

func TestCleanupArchiveExpiredHybridOrdering(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)
	now := time.Now().UTC().Truncate(time.Second)
	oldEnd := now.Add(-6 * time.Hour)
	relPath := filepath.ToSlash(filepath.Join(oldEnd.Format("2006/01/02/15"), "segment_hybrid_order.ts"))
	localPath := writeCleanupPayload(t, outputDir, relPath)
	segmentID := insertCleanupSegment(t, idx, oldEnd, relPath, "hybrid")
	remoteKey := "remote/" + relPath
	insertVerifiedRemoteObject(t, idx, segmentID, "archive-s3", remoteKey, now.Add(-7*time.Hour))

	remote := &cleanupDeleteBackend{
		name: "archive-s3",
		deleteFn: func(ref archivestorage.ObjectRef) error {
			if ref.BackendName != "archive-s3" {
				t.Fatalf("unexpected backend name: %q", ref.BackendName)
			}
			if ref.ObjectKey != remoteKey {
				t.Fatalf("unexpected object key: %q", ref.ObjectKey)
			}
			if _, err := os.Stat(localPath); err != nil {
				t.Fatalf("local payload must still exist during remote delete, err=%v", err)
			}
			segmentRow, err := idx.FindSegmentByID(nil, segmentID)
			if err != nil {
				t.Fatalf("FindSegmentByID() during remote delete failed: %v", err)
			}
			if segmentRow == nil {
				t.Fatal("segment row must still exist during remote delete")
			}
			return nil
		},
	}
	setCleanupResolver(t, remote)

	CleanupArchive(&config.StreamConfig{
		StreamUID: "stream-cleanup-ordering",
		OutputDir: outputDir,
	}, 2)

	if len(remote.deleteRefs) != 1 {
		t.Fatalf("remote delete calls = %d, want 1", len(remote.deleteRefs))
	}
	if _, err := os.Stat(localPath); !os.IsNotExist(err) {
		t.Fatalf("local payload must be removed after cleanup, stat err=%v", err)
	}
	segmentRow, err := idx.FindSegmentByID(nil, segmentID)
	if err != nil {
		t.Fatalf("FindSegmentByID() failed: %v", err)
	}
	if segmentRow != nil {
		t.Fatalf("segment metadata must be finalized (deleted), got %+v", segmentRow)
	}
	objects, err := idx.QueryStorageObjectsBySegment(nil, segmentID)
	if err != nil {
		t.Fatalf("QueryStorageObjectsBySegment() failed: %v", err)
	}
	if len(objects) != 0 {
		t.Fatalf("storage_objects rows = %d, want 0", len(objects))
	}
	jobs, err := idx.ListOffloadJobsBySegment(nil, segmentID)
	if err != nil {
		t.Fatalf("ListOffloadJobsBySegment() failed: %v", err)
	}
	if len(jobs) != 0 {
		t.Fatalf("offload_jobs rows = %d, want 0", len(jobs))
	}
}

func TestCleanupArchiveRemoteDeleteRetryCapEmitsOrphanMarker(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)
	now := time.Now().UTC().Truncate(time.Second)
	oldEnd := now.Add(-6 * time.Hour)
	relPath := filepath.ToSlash(filepath.Join(oldEnd.Format("2006/01/02/15"), "segment_remote_retry_cap.ts"))
	localPath := writeCleanupPayload(t, outputDir, relPath)
	segmentID := insertCleanupSegment(t, idx, oldEnd, relPath, "hybrid")
	remoteKey := "remote/" + relPath
	insertVerifiedRemoteObject(t, idx, segmentID, "archive-s3", remoteKey, now.Add(-7*time.Hour))

	remote := &cleanupDeleteBackend{
		name: "archive-s3",
		deleteFn: func(archivestorage.ObjectRef) error {
			return errors.New("transport timeout")
		},
	}
	setCleanupResolver(t, remote)

	sc := &config.StreamConfig{
		StreamUID: "stream-cleanup-retry-cap",
		OutputDir: outputDir,
	}
	retryPrefix := cleanupRetryMarkerPrefix(archiveindex.SegmentRecord{
		ID:           segmentID,
		RelativePath: relPath,
	}, archivestorage.BackendHint{
		BackendName: "archive-s3",
		ObjectKey:   remoteKey,
	})

	for i := 0; i < cleanupRemoteDeleteRetryCap-1; i++ {
		CleanupArchive(sc, 2)
		segmentRow, err := idx.FindSegmentByID(nil, segmentID)
		if err != nil {
			t.Fatalf("FindSegmentByID(iteration=%d) failed: %v", i, err)
		}
		if segmentRow == nil {
			t.Fatalf("segment must remain until retry cap is reached, iteration=%d", i)
		}

		retryCount, countErr := idx.CountArchiveMarkersBySegmentReasonPrefix(nil, segmentID, retryPrefix)
		if countErr != nil {
			t.Fatalf("CountArchiveMarkersBySegmentReasonPrefix(iteration=%d) failed: %v", i, countErr)
		}
		if retryCount != i+1 {
			t.Fatalf("retry marker count after iteration %d = %d, want %d", i, retryCount, i+1)
		}
	}

	CleanupArchive(sc, 2)

	segmentRow, err := idx.FindSegmentByID(nil, segmentID)
	if err != nil {
		t.Fatalf("FindSegmentByID(after cap) failed: %v", err)
	}
	if segmentRow == nil {
		t.Fatal("segment metadata must stay for reconciliation after retry cap")
	}
	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("local payload must stay while remote delete remains unresolved, err=%v", err)
	}

	orphanPrefix := cleanupOrphanMarkerPrefix(archiveindex.SegmentRecord{
		ID:           segmentID,
		RelativePath: relPath,
	}, archivestorage.BackendHint{
		BackendName: "archive-s3",
		ObjectKey:   remoteKey,
	})

	markers := allMarkerReasons(t, idx, now)
	retryCount := 0
	orphanCount := 0
	for _, marker := range markers {
		reason := marker.Reason
		if strings.HasPrefix(reason, retryPrefix) {
			retryCount++
		}
		if strings.HasPrefix(reason, orphanPrefix) {
			orphanCount++
		}
	}
	if retryCount != cleanupRemoteDeleteRetryCap {
		t.Fatalf("retry marker count = %d, want %d", retryCount, cleanupRemoteDeleteRetryCap)
	}
	if orphanCount != 1 {
		t.Fatalf("orphan marker count = %d, want 1", orphanCount)
	}

	remote.deleteFn = nil
	CleanupArchive(sc, 2)

	segmentRow, err = idx.FindSegmentByID(nil, segmentID)
	if err != nil {
		t.Fatalf("FindSegmentByID(after reconcile) failed: %v", err)
	}
	if segmentRow != nil {
		t.Fatal("segment metadata must be finalized after remote delete eventually succeeds")
	}
	if _, err := os.Stat(localPath); !os.IsNotExist(err) {
		t.Fatalf("local payload must be removed after successful reconciliation, err=%v", err)
	}
}

func TestCleanupArchiveWarnsExpiredBeforeOffloadComplete(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)
	now := time.Now().UTC().Truncate(time.Second)
	oldEnd := now.Add(-6 * time.Hour)
	relPath := filepath.ToSlash(filepath.Join(oldEnd.Format("2006/01/02/15"), "segment_warn_pending.ts"))
	segmentID := insertCleanupSegment(t, idx, oldEnd, relPath, "local")
	if _, err := idx.InsertOffloadJob(nil, archiveindex.OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "archive-s3",
		State:         "pending",
		Attempts:      3,
		LastError:     "network unavailable",
	}); err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	var logBuf bytes.Buffer
	prevOutput := log.Writer()
	prevFlags := log.Flags()
	log.SetOutput(&logBuf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOutput)
		log.SetFlags(prevFlags)
	})

	CleanupArchive(&config.StreamConfig{
		StreamUID: "stream-cleanup-warning",
		OutputDir: outputDir,
	}, 2)

	logText := logBuf.String()
	if !strings.Contains(logText, "expired before offload complete") {
		t.Fatalf("warning log must mention expired-before-offload-complete, got:\n%s", logText)
	}
	if !strings.Contains(logText, "stream_uid=stream-cleanup-warning") {
		t.Fatalf("warning log must include stream_uid, got:\n%s", logText)
	}
	if !strings.Contains(logText, "segment_id="+strconv.FormatInt(segmentID, 10)) {
		t.Fatalf("warning log must include segment_id, got:\n%s", logText)
	}
	if !strings.Contains(logText, "backend=archive-s3") {
		t.Fatalf("warning log must include backend, got:\n%s", logText)
	}
	if !strings.Contains(logText, "attempts=3") {
		t.Fatalf("warning log must include attempts, got:\n%s", logText)
	}
	if !strings.Contains(logText, "last_error=network unavailable") {
		t.Fatalf("warning log must include last_error, got:\n%s", logText)
	}

	segmentRow, err := idx.FindSegmentByID(nil, segmentID)
	if err != nil {
		t.Fatalf("FindSegmentByID() failed: %v", err)
	}
	if segmentRow == nil {
		t.Fatal("segment metadata must remain while offload is incomplete and remote is unverified")
	}
}

func TestCleanupArchiveSkipsSegmentWithActiveInProgressLease(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)
	now := time.Now().UTC().Truncate(time.Second)
	oldEnd := now.Add(-6 * time.Hour)
	relPath := filepath.ToSlash(filepath.Join(oldEnd.Format("2006/01/02/15"), "segment_skip_active_lease.ts"))
	localPath := writeCleanupPayload(t, outputDir, relPath)
	segmentID := insertCleanupSegment(t, idx, oldEnd, relPath, "local")
	jobID, err := idx.InsertOffloadJob(nil, archiveindex.OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "archive-s3",
		State:         "pending",
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}
	claimed, err := idx.ClaimDueOffloadJobs(nil, now, 1, "worker-active", 30*time.Minute)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs() failed: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != jobID {
		t.Fatalf("claimed jobs = %+v, want job id %d", claimed, jobID)
	}

	CleanupArchive(&config.StreamConfig{
		StreamUID: "stream-cleanup-skip-active-lease",
		OutputDir: outputDir,
	}, 2)

	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("local payload must remain when in_progress lease is active, err=%v", err)
	}
	segmentRow, err := idx.FindSegmentByID(nil, segmentID)
	if err != nil {
		t.Fatalf("FindSegmentByID() failed: %v", err)
	}
	if segmentRow == nil {
		t.Fatal("segment must remain when active lease exists")
	}
	jobs, err := idx.ListOffloadJobsBySegment(nil, segmentID)
	if err != nil {
		t.Fatalf("ListOffloadJobsBySegment() failed: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("offload jobs count = %d, want 1", len(jobs))
	}
	if jobs[0].State != "in_progress" {
		t.Fatalf("offload job state = %q, want in_progress", jobs[0].State)
	}
}

func TestCleanupArchiveMarkerReasonIncludesDiagnostics(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)
	now := time.Now().UTC().Truncate(time.Second)
	oldEnd := now.Add(-6 * time.Hour)
	relPath := filepath.ToSlash(filepath.Join(oldEnd.Format("2006/01/02/15"), "segment_marker_diagnostics.ts"))
	segmentID := insertCleanupSegment(t, idx, oldEnd, relPath, "hybrid")
	remoteKey := "remote/" + relPath
	insertVerifiedRemoteObject(t, idx, segmentID, "archive-s3", remoteKey, now.Add(-7*time.Hour))

	remote := &cleanupDeleteBackend{
		name: "archive-s3",
		deleteFn: func(archivestorage.ObjectRef) error {
			return errors.New("permission denied")
		},
	}
	setCleanupResolver(t, remote)

	var logBuf bytes.Buffer
	prevOutput := log.Writer()
	prevFlags := log.Flags()
	log.SetOutput(&logBuf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOutput)
		log.SetFlags(prevFlags)
	})

	CleanupArchive(&config.StreamConfig{
		StreamUID: "stream-cleanup-marker-diagnostics",
		OutputDir: outputDir,
	}, 2)

	reasons := markerReasonsBySegment(t, idx, segmentID, now)
	if len(reasons) == 0 {
		t.Fatal("expected marker reasons for failed remote cleanup")
	}

	retryPrefix := cleanupRetryMarkerPrefix(archiveindex.SegmentRecord{
		ID:           segmentID,
		RelativePath: relPath,
	}, archivestorage.BackendHint{
		BackendName: "archive-s3",
		ObjectKey:   remoteKey,
	})

	var matched string
	for _, reason := range reasons {
		if strings.HasPrefix(reason, retryPrefix) {
			matched = reason
			break
		}
	}
	if matched == "" {
		t.Fatalf("expected retry marker with diagnostics prefix, got reasons=%v", reasons)
	}
	if !strings.Contains(matched, "segment_id="+strconv.FormatInt(segmentID, 10)) {
		t.Fatalf("marker reason must include segment_id, got %q", matched)
	}
	if !strings.Contains(matched, "relative_path="+relPath) {
		t.Fatalf("marker reason must include relative_path, got %q", matched)
	}
	if !strings.Contains(matched, "backend=archive-s3") {
		t.Fatalf("marker reason must include backend, got %q", matched)
	}
	if strings.Contains(matched, "archive.bin") {
		t.Fatalf("marker reason must not reference legacy archive.bin, got %q", matched)
	}

	logText := logBuf.String()
	for _, want := range []string{
		"remote payload delete failed",
		"stream_uid=stream-cleanup-marker-diagnostics",
		"segment_id=" + strconv.FormatInt(segmentID, 10),
		"backend=archive-s3",
		"attempts=1",
		"last_error=",
		"permission denied",
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("cleanup warning log must include %q, got:\n%s", want, logText)
		}
	}
}

func TestCleanupIndexedSegmentsStopsAfterNoProgressBatch(t *testing.T) {
	outputDir := t.TempDir()
	idx := openTestIndex(t, outputDir)
	now := time.Now().UTC().Truncate(time.Second)
	oldEnd := now.Add(-6 * time.Hour)

	for i := 0; i < cleanupBatchSize; i++ {
		relPath := filepath.ToSlash(filepath.Join(oldEnd.Format("2006/01/02/15"), "segment_no_progress_"+strconv.Itoa(i)+".ts"))
		segmentID := insertCleanupSegment(t, idx, oldEnd.Add(-time.Duration(i)*time.Second), relPath, "local")
		if _, err := idx.InsertOffloadJob(nil, archiveindex.OffloadJobInsert{
			SegmentID:     segmentID,
			TargetBackend: "archive-s3",
			State:         offloadJobStatePending,
		}); err != nil {
			t.Fatalf("InsertOffloadJob(%d) failed: %v", i, err)
		}
	}

	done := make(chan int, 1)
	go func() {
		done <- cleanupIndexedSegments(&config.StreamConfig{
			StreamUID: "stream-cleanup-no-progress",
			OutputDir: outputDir,
		}, now.Add(-2*time.Hour))
	}()

	select {
	case removed := <-done:
		if removed != 0 {
			t.Fatalf("removed segments = %d, want 0", removed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cleanupIndexedSegments() did not return after a no-progress full batch")
	}
}
