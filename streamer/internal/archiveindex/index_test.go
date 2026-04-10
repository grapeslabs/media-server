package archiveindex

import (
	"strings"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Fatalf("Close() failed: %v", closeErr)
		}
	})
	return store
}

func mustInsertSegment(t *testing.T, store *Store, in SegmentInsert) int64 {
	t.Helper()
	id, err := store.InsertSegmentLocal(nil, in)
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
	return id
}

func containsID(items []SegmentRecord, id int64) bool {
	for _, item := range items {
		if item.ID == id {
			return true
		}
	}
	return false
}

func TestInsertSegmentLocalRequiresRelativePath(t *testing.T) {
	store := openTestStore(t)
	_, err := store.InsertSegmentLocal(nil, SegmentInsert{
		StartTime:    time.Now().UTC(),
		EndTime:      time.Now().UTC().Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "   ",
	})
	if err == nil {
		t.Fatal("expected InsertSegmentLocal to reject empty relative path")
	}
}

func TestInsertSegmentLocalPersistsSegmentAndStorageObject(t *testing.T) {
	store := openTestStore(t)
	start := time.Date(2026, 4, 7, 8, 0, 0, 0, time.UTC)
	end := start.Add(3500 * time.Millisecond)

	id := mustInsertSegment(t, store, SegmentInsert{
		StartTime:     start,
		EndTime:       end,
		DurationMS:    0,
		Discontinuity: true,
		RelativePath:  `2026\04\07\08\segment_2026-04-07_08-00-00.ts`,
		SizeBytes:     4096,
		StorageState:  "",
	})
	if id <= 0 {
		t.Fatalf("unexpected inserted id: %d", id)
	}

	items, err := store.QuerySegmentsOverlap(nil, start.Add(-time.Second), end.Add(time.Second))
	if err != nil {
		t.Fatalf("QuerySegmentsOverlap() failed: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 segment, got %d", len(items))
	}
	got := items[0]
	if got.ID != id {
		t.Fatalf("segment id = %d, want %d", got.ID, id)
	}
	if got.DurationMS != 3500 {
		t.Fatalf("duration_ms = %d, want 3500", got.DurationMS)
	}
	if !got.Discontinuity {
		t.Fatal("discontinuity must be true")
	}
	if got.RelativePath != "2026/04/07/08/segment_2026-04-07_08-00-00.ts" {
		t.Fatalf("relative_path = %q", got.RelativePath)
	}
	if got.StorageState != storageStateLocal {
		t.Fatalf("storage_state = %q, want %q", got.StorageState, storageStateLocal)
	}
	if !got.StartTime.Equal(start) || !got.EndTime.Equal(end) {
		t.Fatalf("time range mismatch: start=%s end=%s", got.StartTime, got.EndTime)
	}

	var storageRows int
	if err := store.db.QueryRow(
		`SELECT COUNT(*) FROM storage_objects WHERE segment_id = ? AND backend_type = ? AND object_key = ? AND state = ?`,
		id,
		storageObjectLocal,
		got.RelativePath,
		storageObjectActive,
	).Scan(&storageRows); err != nil {
		t.Fatalf("query storage_objects failed: %v", err)
	}
	if storageRows != 1 {
		t.Fatalf("storage_objects rows = %d, want 1", storageRows)
	}
}

func TestQueryCleanupCandidatesAndDeleteSegmentByID(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC)

	idOld1 := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(-2 * time.Hour),
		EndTime:      base.Add(-2*time.Hour + 4*time.Second),
		DurationMS:   4000,
		RelativePath: "2026/04/07/10/segment_1.ts",
		StorageState: storageStateLocal,
	})
	idOld2 := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(-1 * time.Hour),
		EndTime:      base.Add(-1*time.Hour + 4*time.Second),
		DurationMS:   4000,
		RelativePath: "2026/04/07/11/segment_1.ts",
		StorageState: storageStateLocal,
	})
	idNew := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(-10 * time.Second),
		EndTime:      base.Add(-6 * time.Second),
		DurationMS:   4000,
		RelativePath: "2026/04/07/12/segment_1.ts",
		StorageState: storageStateLocal,
	})

	threshold := base.Add(-30 * time.Minute)
	firstBatch, err := store.QueryCleanupCandidates(nil, threshold, 1)
	if err != nil {
		t.Fatalf("QueryCleanupCandidates(limit=1) failed: %v", err)
	}
	if len(firstBatch) != 1 || firstBatch[0].ID != idOld1 {
		t.Fatalf("unexpected first cleanup batch: %+v", firstBatch)
	}

	allBatch, err := store.QueryCleanupCandidates(nil, threshold, 10)
	if err != nil {
		t.Fatalf("QueryCleanupCandidates(limit=10) failed: %v", err)
	}
	if len(allBatch) != 2 {
		t.Fatalf("expected 2 cleanup candidates, got %d", len(allBatch))
	}
	if allBatch[0].ID != idOld1 || allBatch[1].ID != idOld2 {
		t.Fatalf("cleanup order mismatch: ids=%d,%d", allBatch[0].ID, allBatch[1].ID)
	}

	if err := store.DeleteSegmentByID(nil, idOld1); err != nil {
		t.Fatalf("DeleteSegmentByID() failed: %v", err)
	}

	remaining, err := store.QuerySegmentsOverlap(nil, base.Add(-3*time.Hour), base)
	if err != nil {
		t.Fatalf("QuerySegmentsOverlap() after delete failed: %v", err)
	}
	if containsID(remaining, idOld1) {
		t.Fatalf("deleted id=%d is still returned", idOld1)
	}
	if !containsID(remaining, idOld2) || !containsID(remaining, idNew) {
		t.Fatalf("remaining segments mismatch: %+v", remaining)
	}

	var orphanRows int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM storage_objects WHERE segment_id = ?`, idOld1).Scan(&orphanRows); err != nil {
		t.Fatalf("query storage_objects after delete failed: %v", err)
	}
	if orphanRows != 0 {
		t.Fatalf("expected storage_objects cascade delete for id=%d, got %d rows", idOld1, orphanRows)
	}
}

func TestInsertSegmentLocalNormalizesStorageStateAndPath(t *testing.T) {
	store := openTestStore(t)
	start := time.Date(2026, 4, 7, 15, 0, 0, 0, time.UTC)
	id := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "  2026/04/07/15/segment_a.ts  ",
		StorageState: "  both  ",
	})

	items, err := store.QuerySegmentsByStartRange(nil, start, start.Add(time.Minute))
	if err != nil {
		t.Fatalf("QuerySegmentsByStartRange() failed: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected one inserted item, got %d", len(items))
	}
	if items[0].ID != id {
		t.Fatalf("segment id = %d, want %d", items[0].ID, id)
	}
	if items[0].RelativePath != "2026/04/07/15/segment_a.ts" {
		t.Fatalf("relative path not normalized: %q", items[0].RelativePath)
	}
	if strings.TrimSpace(items[0].StorageState) != "both" {
		t.Fatalf("storage_state = %q, want %q", items[0].StorageState, "both")
	}
}
