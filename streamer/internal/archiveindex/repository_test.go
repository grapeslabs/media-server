package archiveindex

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestQueryStorageObjectsBySegmentReturnsTypedRecords(t *testing.T) {
	store := openTestStore(t)
	start := time.Date(2026, 4, 7, 10, 0, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/10/segment_1.ts",
		SizeBytes:    2048,
	})

	objects, err := store.QueryStorageObjectsBySegment(nil, segmentID)
	if err != nil {
		t.Fatalf("QueryStorageObjectsBySegment() failed: %v", err)
	}
	if len(objects) != 1 {
		t.Fatalf("expected one storage object, got %d", len(objects))
	}

	obj := objects[0]
	if obj.SegmentID != segmentID {
		t.Fatalf("segment_id = %d, want %d", obj.SegmentID, segmentID)
	}
	if obj.BackendName != LocalBackendName {
		t.Fatalf("backend_name = %q, want %q", obj.BackendName, LocalBackendName)
	}
	if obj.ObjectKey != "2026/04/07/10/segment_1.ts" {
		t.Fatalf("object_key = %q", obj.ObjectKey)
	}
	if obj.State != storageObjectActive {
		t.Fatalf("state = %q, want %q", obj.State, storageObjectActive)
	}
	if obj.SizeBytes != 2048 {
		t.Fatalf("size_bytes = %d, want %d", obj.SizeBytes, 2048)
	}
}

func TestInsertArchiveMarkerValidation(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 7, 11, 0, 0, 0, time.UTC)

	if _, err := store.InsertArchiveMarker(nil, ArchiveMarkerInsert{
		StartTime: base,
		EndTime:   base.Add(5 * time.Second),
		Reason:    "",
	}); err == nil {
		t.Fatal("expected empty reason validation error")
	}

	if _, err := store.InsertArchiveMarker(nil, ArchiveMarkerInsert{
		StartTime: base.Add(5 * time.Second),
		EndTime:   base.Add(5 * time.Second),
		Reason:    "gap",
	}); err == nil {
		t.Fatal("expected invalid range validation error")
	}
}

func TestInsertAndQueryArchiveMarkersOverlap(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/12/segment_1.ts",
	})

	firstID, err := store.InsertArchiveMarker(nil, ArchiveMarkerInsert{
		StartTime: base.Add(-10 * time.Second),
		EndTime:   base.Add(-5 * time.Second),
		Reason:    "gap",
		SegmentID: nil,
	})
	if err != nil {
		t.Fatalf("InsertArchiveMarker(first) failed: %v", err)
	}

	secondID, err := store.InsertArchiveMarker(nil, ArchiveMarkerInsert{
		StartTime: base.Add(-8 * time.Second),
		EndTime:   base.Add(4 * time.Second),
		Reason:    "diagnostic",
		SegmentID: &segmentID,
	})
	if err != nil {
		t.Fatalf("InsertArchiveMarker(second) failed: %v", err)
	}

	items, err := store.QueryArchiveMarkersOverlap(nil, base.Add(-9*time.Second), base.Add(-6*time.Second))
	if err != nil {
		t.Fatalf("QueryArchiveMarkersOverlap() failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 marker rows, got %d", len(items))
	}

	first := items[0]
	second := items[1]
	if first.ID != firstID || second.ID != secondID {
		t.Fatalf("unexpected marker order ids=%d,%d want=%d,%d", first.ID, second.ID, firstID, secondID)
	}
	if first.SegmentID != nil {
		t.Fatalf("first marker segment_id must be nil, got %d", *first.SegmentID)
	}
	if second.SegmentID == nil || *second.SegmentID != segmentID {
		t.Fatalf("second marker segment_id = %v, want %d", second.SegmentID, segmentID)
	}
	if first.Reason != "gap" || second.Reason != "diagnostic" {
		t.Fatalf("unexpected reasons: %q, %q", first.Reason, second.Reason)
	}
}

func TestInsertOffloadJobValidation(t *testing.T) {
	store := openTestStore(t)
	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     0,
		TargetBackend: "s3_primary",
	}); err == nil {
		t.Fatal("expected segment_id validation error")
	}

	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     1,
		TargetBackend: " ",
	}); err == nil {
		t.Fatal("expected target_backend validation error")
	}
}

func TestEnsurePendingOffloadJobValidation(t *testing.T) {
	store := openTestStore(t)

	if _, err := store.EnsurePendingOffloadJob(nil, 0, "s3_primary"); err == nil {
		t.Fatal("expected segment_id validation error")
	}

	if _, err := store.EnsurePendingOffloadJob(nil, 1, " "); err == nil {
		t.Fatal("expected target_backend validation error")
	}
}

func TestEnsurePendingOffloadJob(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 7, 13, 30, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/13/segment_idempotent.ts",
	})

	created, err := store.EnsurePendingOffloadJob(nil, segmentID, "s3_primary")
	if err != nil {
		t.Fatalf("EnsurePendingOffloadJob(first) failed: %v", err)
	}
	if !created {
		t.Fatal("first ensure must report created=true")
	}

	created, err = store.EnsurePendingOffloadJob(nil, segmentID, "s3_primary")
	if err != nil {
		t.Fatalf("EnsurePendingOffloadJob(second) failed: %v", err)
	}
	if created {
		t.Fatal("second ensure must report created=false")
	}

	var total int
	if err := store.db.QueryRow(
		`SELECT COUNT(*) FROM offload_jobs WHERE segment_id = ? AND target_backend = ? AND state = ?`,
		segmentID,
		"s3_primary",
		offloadJobStatePending,
	).Scan(&total); err != nil {
		t.Fatalf("count pending offload jobs failed: %v", err)
	}
	if total != 1 {
		t.Fatalf("pending offload job count = %d, want 1", total)
	}
}

func TestInsertAndListPendingOffloadJobs(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 7, 13, 0, 0, 0, time.UTC)
	segmentA := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/13/segment_a.ts",
	})
	segmentB := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(3 * time.Second),
		EndTime:      base.Add(5 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/13/segment_b.ts",
	})

	pastRetry := base.Add(-time.Minute)
	futureRetry := base.Add(time.Minute)

	idReadyNow, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentA,
		TargetBackend: "s3_primary",
		State:         "",
		Attempts:      0,
		NextRetryAt:   nil,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(ready now) failed: %v", err)
	}

	idRetryDue, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentB,
		TargetBackend: "s3_primary",
		State:         "pending",
		Attempts:      2,
		LastError:     "temporary network failure",
		NextRetryAt:   &pastRetry,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(retry due) failed: %v", err)
	}

	_, err = store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentB,
		TargetBackend: "s3_secondary",
		State:         "pending",
		NextRetryAt:   &futureRetry,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(future retry) failed: %v", err)
	}

	_, err = store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentA,
		TargetBackend: "s3_completed",
		State:         "completed",
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(completed) failed: %v", err)
	}

	pending, err := store.ListPendingOffloadJobs(nil, base, 10)
	if err != nil {
		t.Fatalf("ListPendingOffloadJobs() failed: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("expected 2 due pending jobs, got %d", len(pending))
	}

	if pending[0].ID != idReadyNow || pending[1].ID != idRetryDue {
		t.Fatalf("unexpected pending order ids=%d,%d want=%d,%d", pending[0].ID, pending[1].ID, idReadyNow, idRetryDue)
	}
	if pending[1].Attempts != 2 {
		t.Fatalf("retry attempts = %d, want 2", pending[1].Attempts)
	}
	if !strings.Contains(pending[1].LastError, "network") {
		t.Fatalf("retry last_error = %q", pending[1].LastError)
	}
	if pending[1].NextRetryAt == nil || !pending[1].NextRetryAt.Equal(pastRetry) {
		t.Fatalf("next_retry_at = %v, want %v", pending[1].NextRetryAt, pastRetry)
	}
}

func TestListOffloadStatusByBackendSummary(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 16, 0, 0, 0, time.UTC)
	segmentA := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/16/segment_summary_a.ts",
	})
	segmentB := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(3 * time.Second),
		EndTime:      base.Add(5 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/16/segment_summary_b.ts",
	})
	segmentC := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(6 * time.Second),
		EndTime:      base.Add(8 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/16/segment_summary_c.ts",
	})

	retryDue := base.Add(-time.Minute)
	retryFuture := base.Add(time.Minute)

	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentA,
		TargetBackend: "archive-ftp",
		State:         offloadJobStatePending,
		Attempts:      2,
		LastError:     "permission denied",
		NextRetryAt:   &retryFuture,
	}); err != nil {
		t.Fatalf("InsertOffloadJob(archive-ftp pending) failed: %v", err)
	}

	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentB,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
		Attempts:      1,
		LastError:     "",
	}); err != nil {
		t.Fatalf("InsertOffloadJob(s3 pending) failed: %v", err)
	}

	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentC,
		TargetBackend: "s3_primary",
		State:         offloadJobStateDegraded,
		Attempts:      4,
		LastError:     "network timeout",
		NextRetryAt:   &retryDue,
	}); err != nil {
		t.Fatalf("InsertOffloadJob(s3 degraded) failed: %v", err)
	}

	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentB,
		TargetBackend: "archive-ftp",
		State:         offloadJobStateCompleted,
		Attempts:      1,
		LastError:     "",
	}); err != nil {
		t.Fatalf("InsertOffloadJob(archive-ftp completed) failed: %v", err)
	}

	summary, err := store.ListOffloadStatusByBackend(nil, base)
	if err != nil {
		t.Fatalf("ListOffloadStatusByBackend() failed: %v", err)
	}
	if len(summary) != 2 {
		t.Fatalf("summary row count = %d, want 2", len(summary))
	}

	ftp := summary[0]
	if ftp.BackendName != "archive-ftp" {
		t.Fatalf("summary[0] backend = %q, want archive-ftp", ftp.BackendName)
	}
	if ftp.PendingBacklog != 1 || ftp.DegradedBacklog != 0 {
		t.Fatalf("archive-ftp backlog pending/degraded = %d/%d, want 1/0", ftp.PendingBacklog, ftp.DegradedBacklog)
	}
	if ftp.RetryDue != 0 {
		t.Fatalf("archive-ftp retry_due = %d, want 0", ftp.RetryDue)
	}
	if ftp.ErrorRows != 1 {
		t.Fatalf("archive-ftp error_rows = %d, want 1", ftp.ErrorRows)
	}

	s3 := summary[1]
	if s3.BackendName != "s3_primary" {
		t.Fatalf("summary[1] backend = %q, want s3_primary", s3.BackendName)
	}
	if s3.PendingBacklog != 1 || s3.DegradedBacklog != 1 {
		t.Fatalf("s3 backlog pending/degraded = %d/%d, want 1/1", s3.PendingBacklog, s3.DegradedBacklog)
	}
	if s3.RetryDue != 1 {
		t.Fatalf("s3 retry_due = %d, want 1", s3.RetryDue)
	}
	if s3.ErrorRows != 1 {
		t.Fatalf("s3 error_rows = %d, want 1", s3.ErrorRows)
	}
}

func TestListOffloadJobsBySegment(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 7, 13, 15, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/13/segment_list_by_segment.ts",
	})
	otherSegmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(3 * time.Second),
		EndTime:      base.Add(5 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/13/segment_list_by_segment_other.ts",
	})

	retryAt := base.Add(3 * time.Minute)
	firstID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
		Attempts:      1,
		LastError:     "temporary timeout",
		NextRetryAt:   &retryAt,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(first) failed: %v", err)
	}

	secondID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_archive",
		State:         offloadJobStateCompleted,
		Attempts:      2,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(second) failed: %v", err)
	}

	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     otherSegmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	}); err != nil {
		t.Fatalf("InsertOffloadJob(other segment) failed: %v", err)
	}

	leaseUntil := base.Add(10 * time.Minute)
	if _, err := store.db.Exec(
		`UPDATE offload_jobs
		    SET lease_owner = ?, lease_expires_at = ?
		  WHERE id = ?`,
		"worker-segment",
		leaseUntil.UnixMilli(),
		firstID,
	); err != nil {
		t.Fatalf("seed lease fields failed: %v", err)
	}

	jobs, err := store.ListOffloadJobsBySegment(nil, segmentID)
	if err != nil {
		t.Fatalf("ListOffloadJobsBySegment() failed: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("jobs length = %d, want 2", len(jobs))
	}
	if jobs[0].ID != firstID || jobs[1].ID != secondID {
		t.Fatalf("job order ids=%d,%d want=%d,%d", jobs[0].ID, jobs[1].ID, firstID, secondID)
	}
	if jobs[0].SegmentID != segmentID || jobs[1].SegmentID != segmentID {
		t.Fatalf("unexpected segment ids %d,%d want %d", jobs[0].SegmentID, jobs[1].SegmentID, segmentID)
	}
	if jobs[0].TargetBackend != "s3_primary" || jobs[0].State != offloadJobStatePending {
		t.Fatalf("job[0] backend/state=%q/%q", jobs[0].TargetBackend, jobs[0].State)
	}
	if jobs[0].Attempts != 1 || jobs[0].LastError != "temporary timeout" {
		t.Fatalf("job[0] attempts/last_error=%d/%q", jobs[0].Attempts, jobs[0].LastError)
	}
	if jobs[0].NextRetryAt == nil || !jobs[0].NextRetryAt.Equal(retryAt) {
		t.Fatalf("job[0] next_retry_at=%v want=%v", jobs[0].NextRetryAt, retryAt)
	}
	if jobs[0].LeaseOwner != "worker-segment" {
		t.Fatalf("job[0] lease_owner=%q want worker-segment", jobs[0].LeaseOwner)
	}
	if jobs[0].LeaseExpiresAt == nil || !jobs[0].LeaseExpiresAt.Equal(leaseUntil) {
		t.Fatalf("job[0] lease_expires_at=%v want=%v", jobs[0].LeaseExpiresAt, leaseUntil)
	}
	if jobs[0].CreatedAt.IsZero() || jobs[1].CreatedAt.IsZero() {
		t.Fatalf("created_at must be populated: %+v", jobs)
	}
}

func TestCountArchiveMarkersBySegmentReasonPrefix(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 7, 13, 45, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/13/segment_marker_count.ts",
	})
	otherSegmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(4 * time.Second),
		EndTime:      base.Add(6 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/13/segment_marker_count_other.ts",
	})

	mustInsertMarker := func(segment *int64, start, end time.Time, reason string) {
		t.Helper()
		if _, err := store.InsertArchiveMarker(nil, ArchiveMarkerInsert{
			SegmentID: segment,
			StartTime: start,
			EndTime:   end,
			Reason:    reason,
		}); err != nil {
			t.Fatalf("InsertArchiveMarker(%q) failed: %v", reason, err)
		}
	}

	mustInsertMarker(&segmentID, base.Add(-20*time.Second), base.Add(-18*time.Second), "cleanup.remote-delete.retry.timeout")
	mustInsertMarker(&segmentID, base.Add(-17*time.Second), base.Add(-15*time.Second), "cleanup.remote-delete.retry.backoff")
	mustInsertMarker(&segmentID, base.Add(-14*time.Second), base.Add(-12*time.Second), "cleanup.local-delete.retry.io")
	mustInsertMarker(&otherSegmentID, base.Add(-11*time.Second), base.Add(-9*time.Second), "cleanup.remote-delete.retry.other-segment")
	mustInsertMarker(nil, base.Add(-8*time.Second), base.Add(-6*time.Second), "cleanup.remote-delete.retry.unbound")

	count, err := store.CountArchiveMarkersBySegmentReasonPrefix(nil, segmentID, "cleanup.remote-delete.retry.")
	if err != nil {
		t.Fatalf("CountArchiveMarkersBySegmentReasonPrefix(remote prefix) failed: %v", err)
	}
	if count != 2 {
		t.Fatalf("remote prefix count = %d, want 2", count)
	}

	allCleanupCount, err := store.CountArchiveMarkersBySegmentReasonPrefix(nil, segmentID, "cleanup.")
	if err != nil {
		t.Fatalf("CountArchiveMarkersBySegmentReasonPrefix(cleanup prefix) failed: %v", err)
	}
	if allCleanupCount != 3 {
		t.Fatalf("cleanup prefix count = %d, want 3", allCleanupCount)
	}
}

func TestListOffloadJobsBySegmentMixedStates(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 7, 14, 10, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/14/segment_list_mixed_states.ts",
	})

	pendingID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_pending",
		State:         offloadJobStatePending,
		Attempts:      1,
		LastError:     "temporary network failure",
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(pending) failed: %v", err)
	}
	degradedID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_degraded",
		State:         offloadJobStateDegraded,
		Attempts:      4,
		LastError:     "access denied",
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(degraded) failed: %v", err)
	}
	doneID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_done",
		State:         offloadJobStateCompleted,
		Attempts:      2,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(completed) failed: %v", err)
	}

	jobs, err := store.ListOffloadJobsBySegment(nil, segmentID)
	if err != nil {
		t.Fatalf("ListOffloadJobsBySegment() failed: %v", err)
	}
	if len(jobs) != 3 {
		t.Fatalf("jobs length = %d, want 3", len(jobs))
	}
	if jobs[0].ID != pendingID || jobs[1].ID != degradedID || jobs[2].ID != doneID {
		t.Fatalf("unexpected mixed-state order ids=%d,%d,%d want=%d,%d,%d", jobs[0].ID, jobs[1].ID, jobs[2].ID, pendingID, degradedID, doneID)
	}
	if jobs[0].State != offloadJobStatePending || jobs[1].State != offloadJobStateDegraded || jobs[2].State != offloadJobStateCompleted {
		t.Fatalf("unexpected mixed-state values=%q,%q,%q", jobs[0].State, jobs[1].State, jobs[2].State)
	}
	if jobs[1].Attempts != 4 || jobs[1].LastError != "access denied" {
		t.Fatalf("degraded job attempts/last_error=%d/%q", jobs[1].Attempts, jobs[1].LastError)
	}
}

func TestMarkOffloadJobCompleted(t *testing.T) {
	store := openTestStore(t)
	start := time.Date(2026, 4, 7, 14, 0, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/14/segment_done.ts",
	})
	nextRetryAt := start.Add(2 * time.Minute)
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
		Attempts:      3,
		LastError:     "previous upload failure",
		NextRetryAt:   &nextRetryAt,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	if err := store.MarkOffloadJobCompleted(nil, jobID); err != nil {
		t.Fatalf("MarkOffloadJobCompleted() failed: %v", err)
	}

	var (
		state     string
		attempts  int
		lastError sql.NullString
		nextRetry sql.NullInt64
	)
	if err := store.db.QueryRow(
		`SELECT state, attempts, last_error, next_retry_at FROM offload_jobs WHERE id = ?`,
		jobID,
	).Scan(&state, &attempts, &lastError, &nextRetry); err != nil {
		t.Fatalf("query offload job failed: %v", err)
	}
	if state != offloadJobStateCompleted {
		t.Fatalf("state = %q, want %q", state, offloadJobStateCompleted)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if strings.TrimSpace(lastError.String) != "" {
		t.Fatalf("last_error = %q, want empty", lastError.String)
	}
	if nextRetry.Valid {
		t.Fatalf("next_retry_at must be NULL, got %d", nextRetry.Int64)
	}
}

func TestMarkOffloadJobRetryBackoff(t *testing.T) {
	outputDir := t.TempDir()
	store, err := Open(outputDir)
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}

	start := time.Date(2026, 4, 7, 14, 30, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/14/segment_retry_backoff.ts",
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
		Attempts:      0,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	nowA := time.Date(2026, 4, 7, 14, 30, 0, 0, time.UTC)
	first, err := store.MarkOffloadJobRetry(nil, jobID, "temporary put error", true, nowA)
	if err != nil {
		t.Fatalf("MarkOffloadJobRetry(first) failed: %v", err)
	}
	if first.State != offloadJobStateRetryWait {
		t.Fatalf("state = %q, want %q", first.State, offloadJobStateRetryWait)
	}
	if first.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", first.Attempts)
	}
	firstDelay := first.NextRetryAt.Sub(nowA)
	if firstDelay <= 0 {
		t.Fatalf("first retry delay = %s, want > 0", firstDelay)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}
	store, err = Open(outputDir)
	if err != nil {
		t.Fatalf("Open(reopen) failed: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Fatalf("Close(reopen) failed: %v", closeErr)
		}
	})

	var (
		state       string
		attempts    int
		lastError   sql.NullString
		nextRetryAt sql.NullInt64
	)
	if err := store.db.QueryRow(
		`SELECT state, attempts, last_error, next_retry_at FROM offload_jobs WHERE id = ?`,
		jobID,
	).Scan(&state, &attempts, &lastError, &nextRetryAt); err != nil {
		t.Fatalf("query offload job after reopen failed: %v", err)
	}
	if state != offloadJobStateRetryWait {
		t.Fatalf("state after reopen = %q, want %q", state, offloadJobStateRetryWait)
	}
	if attempts != 1 {
		t.Fatalf("attempts after reopen = %d, want 1", attempts)
	}
	if strings.TrimSpace(lastError.String) != "temporary put error" {
		t.Fatalf("last_error after reopen = %q", lastError.String)
	}
	if !nextRetryAt.Valid {
		t.Fatal("next_retry_at after reopen must be set")
	}

	nowB := nowA.Add(5 * time.Minute)
	second, err := store.MarkOffloadJobRetry(nil, jobID, "temporary put error again", true, nowB)
	if err != nil {
		t.Fatalf("MarkOffloadJobRetry(second) failed: %v", err)
	}
	if second.Attempts != 2 {
		t.Fatalf("attempts after second retry = %d, want 2", second.Attempts)
	}
	secondDelay := second.NextRetryAt.Sub(nowB)
	if secondDelay <= firstDelay {
		t.Fatalf("second retry delay = %s, want > first delay %s", secondDelay, firstDelay)
	}
}

func TestMarkOffloadJobRetryDegradedState(t *testing.T) {
	store := openTestStore(t)
	start := time.Date(2026, 4, 7, 14, 45, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/14/segment_retry_degraded.ts",
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
		Attempts:      2,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	now := time.Date(2026, 4, 7, 14, 46, 0, 0, time.UTC)
	marked, err := store.MarkOffloadJobRetry(nil, jobID, "access denied", false, now)
	if err != nil {
		t.Fatalf("MarkOffloadJobRetry() failed: %v", err)
	}
	if marked.State != offloadJobStateDegraded {
		t.Fatalf("state = %q, want %q", marked.State, offloadJobStateDegraded)
	}
	if marked.Attempts != 3 {
		t.Fatalf("attempts = %d, want 3", marked.Attempts)
	}
	if marked.NextRetryAt.Before(now) || marked.NextRetryAt.Equal(now) {
		t.Fatalf("next_retry_at = %s, want > %s", marked.NextRetryAt, now)
	}

	var (
		state       string
		attempts    int
		lastError   sql.NullString
		nextRetryAt sql.NullInt64
	)
	if err := store.db.QueryRow(
		`SELECT state, attempts, last_error, next_retry_at FROM offload_jobs WHERE id = ?`,
		jobID,
	).Scan(&state, &attempts, &lastError, &nextRetryAt); err != nil {
		t.Fatalf("query offload job failed: %v", err)
	}
	if state != offloadJobStateDegraded {
		t.Fatalf("persisted state = %q, want %q", state, offloadJobStateDegraded)
	}
	if attempts != 3 {
		t.Fatalf("persisted attempts = %d, want 3", attempts)
	}
	if strings.TrimSpace(lastError.String) != "access denied" {
		t.Fatalf("persisted last_error = %q", lastError.String)
	}
	if !nextRetryAt.Valid {
		t.Fatal("persisted next_retry_at must be set")
	}
}

func TestListPendingOffloadJobsIncludesDegradedDue(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 7, 15, 0, 0, 0, time.UTC)
	segmentA := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/15/segment_pending.ts",
	})
	segmentB := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(3 * time.Second),
		EndTime:      base.Add(5 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/15/segment_degraded_due.ts",
	})
	segmentC := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(6 * time.Second),
		EndTime:      base.Add(8 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/15/segment_degraded_future.ts",
	})

	degradedDue := base.Add(-time.Minute)
	degradedFuture := base.Add(time.Minute)

	pendingID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentA,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
		Attempts:      0,
		NextRetryAt:   nil,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(pending) failed: %v", err)
	}
	degradedDueID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentB,
		TargetBackend: "s3_primary",
		State:         offloadJobStateDegraded,
		Attempts:      3,
		LastError:     "access denied",
		NextRetryAt:   &degradedDue,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(degraded due) failed: %v", err)
	}
	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentC,
		TargetBackend: "s3_primary",
		State:         offloadJobStateDegraded,
		Attempts:      1,
		LastError:     "temporary network issue",
		NextRetryAt:   &degradedFuture,
	}); err != nil {
		t.Fatalf("InsertOffloadJob(degraded future) failed: %v", err)
	}

	jobs, err := store.ListPendingOffloadJobs(nil, base, 10)
	if err != nil {
		t.Fatalf("ListPendingOffloadJobs() failed: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("due offload jobs = %d, want 2", len(jobs))
	}
	if jobs[0].ID != pendingID || jobs[1].ID != degradedDueID {
		t.Fatalf("unexpected due job order ids=%d,%d want=%d,%d", jobs[0].ID, jobs[1].ID, pendingID, degradedDueID)
	}
	if jobs[1].State != offloadJobStateDegraded {
		t.Fatalf("degraded due job state = %q, want %q", jobs[1].State, offloadJobStateDegraded)
	}
}

func TestClaimDueOffloadJobsLeasesEligibleRows(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 19, 0, 0, 0, time.UTC)
	segmentA := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/19/segment_claim_a.ts",
	})
	segmentB := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(3 * time.Second),
		EndTime:      base.Add(5 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/19/segment_claim_b.ts",
	})
	segmentFuture := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(6 * time.Second),
		EndTime:      base.Add(8 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/19/segment_claim_future.ts",
	})
	segmentLeased := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(9 * time.Second),
		EndTime:      base.Add(11 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/19/segment_claim_leased.ts",
	})

	pastRetry := base.Add(-time.Minute)
	futureRetry := base.Add(2 * time.Minute)
	leaseUntil := base.Add(10 * time.Minute)
	jobA, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentA,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(jobA) failed: %v", err)
	}
	jobB, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentB,
		TargetBackend: "s3_primary",
		State:         offloadJobStateDegraded,
		NextRetryAt:   &pastRetry,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(jobB) failed: %v", err)
	}
	jobFuture, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentFuture,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
		NextRetryAt:   &futureRetry,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(jobFuture) failed: %v", err)
	}
	jobLeased, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentLeased,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(jobLeased) failed: %v", err)
	}
	if _, err := store.db.Exec(
		`UPDATE offload_jobs
		    SET lease_owner = ?, lease_expires_at = ?
		  WHERE id = ?`,
		"worker-active",
		leaseUntil.UnixMilli(),
		jobLeased,
	); err != nil {
		t.Fatalf("seed active lease failed: %v", err)
	}

	leaseOwner := "worker-claim-a"
	leaseTTL := 90 * time.Second
	claimed, err := store.ClaimDueOffloadJobs(nil, base, 10, leaseOwner, leaseTTL)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs() failed: %v", err)
	}
	if len(claimed) != 2 {
		t.Fatalf("claimed jobs = %d, want 2", len(claimed))
	}
	if claimed[0].ID != jobA || claimed[1].ID != jobB {
		t.Fatalf("claimed order ids=%d,%d want=%d,%d", claimed[0].ID, claimed[1].ID, jobA, jobB)
	}
	for i := range claimed {
		if claimed[i].LeaseOwner != leaseOwner {
			t.Fatalf("claim[%d] lease_owner = %q, want %q", i, claimed[i].LeaseOwner, leaseOwner)
		}
		if strings.TrimSpace(claimed[i].LeaseToken) == "" {
			t.Fatalf("claim[%d] lease_token must be set", i)
		}
		if claimed[i].LeaseExpiresAt == nil || !claimed[i].LeaseExpiresAt.Equal(base.Add(leaseTTL)) {
			t.Fatalf("claim[%d] lease_expires_at = %v, want %v", i, claimed[i].LeaseExpiresAt, base.Add(leaseTTL))
		}
	}

	reclaimed, err := store.ClaimDueOffloadJobs(nil, base, 10, "worker-claim-b", leaseTTL)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs(second) failed: %v", err)
	}
	if len(reclaimed) != 0 {
		t.Fatalf("second claim should return 0 rows, got %d", len(reclaimed))
	}

	leaseOwnerFuture, leaseExpiryFuture, err := readJobLease(t, store, jobFuture)
	if err != nil {
		t.Fatalf("read future lease failed: %v", err)
	}
	if strings.TrimSpace(leaseOwnerFuture.String) != "" || leaseExpiryFuture.Valid {
		t.Fatalf("future job lease fields should stay empty owner=%q expires_valid=%t", leaseOwnerFuture.String, leaseExpiryFuture.Valid)
	}
	leaseOwnerActive, leaseExpiryActive, err := readJobLease(t, store, jobLeased)
	if err != nil {
		t.Fatalf("read active lease failed: %v", err)
	}
	if strings.TrimSpace(leaseOwnerActive.String) != "worker-active" {
		t.Fatalf("active lease owner = %q, want worker-active", leaseOwnerActive.String)
	}
	if !leaseExpiryActive.Valid || leaseExpiryActive.Int64 != leaseUntil.UnixMilli() {
		t.Fatalf("active lease expiry = %v, want %d", leaseExpiryActive, leaseUntil.UnixMilli())
	}
}

func TestClaimDueOffloadJobsReclaimsExpiredLease(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 20, 0, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/20/segment_claim_expired.ts",
	})

	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}
	expiredAt := base.Add(-30 * time.Second)
	if _, err := store.db.Exec(
		`UPDATE offload_jobs
		    SET lease_owner = ?, lease_expires_at = ?
		  WHERE id = ?`,
		"worker-old",
		expiredAt.UnixMilli(),
		jobID,
	); err != nil {
		t.Fatalf("seed expired lease failed: %v", err)
	}

	claimed, err := store.ClaimDueOffloadJobs(nil, base, 5, "worker-new", 2*time.Minute)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs() failed: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed jobs = %d, want 1", len(claimed))
	}
	if claimed[0].ID != jobID {
		t.Fatalf("claimed job id = %d, want %d", claimed[0].ID, jobID)
	}
	if claimed[0].LeaseOwner != "worker-new" {
		t.Fatalf("lease owner = %q, want worker-new", claimed[0].LeaseOwner)
	}
	if strings.TrimSpace(claimed[0].LeaseToken) == "" {
		t.Fatal("lease token must be set after claim")
	}
	if claimed[0].LeaseExpiresAt == nil || !claimed[0].LeaseExpiresAt.Equal(base.Add(2*time.Minute)) {
		t.Fatalf("lease expiry = %v, want %v", claimed[0].LeaseExpiresAt, base.Add(2*time.Minute))
	}
}

func TestClaimDueOffloadJobsReclaimsLegacyNullLeaseExpiry(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 20, 25, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/20/segment_reclaim_legacy_null_lease.ts",
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}
	if _, err := store.db.Exec(
		`UPDATE offload_jobs
		    SET state = ?, lease_owner = ?, lease_token = ?, lease_expires_at = NULL
		  WHERE id = ?`,
		offloadJobStateInProgress,
		"worker-legacy",
		"token-legacy",
		jobID,
	); err != nil {
		t.Fatalf("seed legacy null lease failed: %v", err)
	}

	claimed, err := store.ClaimDueOffloadJobs(nil, base, 5, "worker-new", 2*time.Minute)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs() failed: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed jobs = %d, want 1", len(claimed))
	}
	if claimed[0].ID != jobID {
		t.Fatalf("claimed job id = %d, want %d", claimed[0].ID, jobID)
	}
	if claimed[0].LeaseOwner != "worker-new" {
		t.Fatalf("lease owner = %q, want worker-new", claimed[0].LeaseOwner)
	}
	if strings.TrimSpace(claimed[0].LeaseToken) == "" {
		t.Fatal("lease token must be refreshed on legacy reclaim")
	}
	if claimed[0].LeaseExpiresAt == nil || !claimed[0].LeaseExpiresAt.Equal(base.Add(2*time.Minute)) {
		t.Fatalf("lease expiry = %v, want %v", claimed[0].LeaseExpiresAt, base.Add(2*time.Minute))
	}
}

func TestRenewOffloadJobLeaseOwnedExtendsExpiry(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 20, 30, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/20/segment_renew_lease.ts",
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}
	claimed, err := store.ClaimDueOffloadJobs(nil, base, 1, "worker-renew", 30*time.Second)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs() failed: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != jobID {
		t.Fatalf("claimed jobs = %+v, want job id %d", claimed, jobID)
	}

	renewNow := base.Add(12 * time.Second)
	wantExpiry := renewNow.Add(2 * time.Minute).UTC()
	gotExpiry, err := store.RenewOffloadJobLeaseOwned(nil, jobID, claimed[0].LeaseOwner, claimed[0].LeaseToken, renewNow, 2*time.Minute)
	if err != nil {
		t.Fatalf("RenewOffloadJobLeaseOwned() failed: %v", err)
	}
	if !gotExpiry.Equal(wantExpiry) {
		t.Fatalf("renew expiry = %v, want %v", gotExpiry, wantExpiry)
	}

	owner, token, expiry, err := readJobLeaseDetails(t, store, jobID)
	if err != nil {
		t.Fatalf("readJobLeaseDetails() failed: %v", err)
	}
	if strings.TrimSpace(owner.String) != "worker-renew" {
		t.Fatalf("lease owner = %q, want worker-renew", owner.String)
	}
	if strings.TrimSpace(token.String) != strings.TrimSpace(claimed[0].LeaseToken) {
		t.Fatalf("lease token = %q, want %q", token.String, claimed[0].LeaseToken)
	}
	if !expiry.Valid || expiry.Int64 != wantExpiry.UnixMilli() {
		t.Fatalf("lease expiry = %v, want %d", expiry, wantExpiry.UnixMilli())
	}
}

func TestRenewOffloadJobLeaseOwnedRejectsStaleLease(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 20, 40, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/20/segment_renew_stale.ts",
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}
	claimed, err := store.ClaimDueOffloadJobs(nil, base, 1, "worker-renew-a", 30*time.Second)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs(first) failed: %v", err)
	}
	if len(claimed) != 1 || claimed[0].ID != jobID {
		t.Fatalf("first claim jobs = %+v, want job id %d", claimed, jobID)
	}
	reclaimedAt := base.Add(40 * time.Second)
	reclaimed, err := store.ClaimDueOffloadJobs(nil, reclaimedAt, 1, "worker-renew-b", 30*time.Second)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs(second) failed: %v", err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != jobID {
		t.Fatalf("second claim jobs = %+v, want job id %d", reclaimed, jobID)
	}

	_, err = store.RenewOffloadJobLeaseOwned(nil, jobID, claimed[0].LeaseOwner, claimed[0].LeaseToken, reclaimedAt.Add(5*time.Second), 2*time.Minute)
	if !errors.Is(err, ErrOffloadJobLeaseStale) {
		t.Fatalf("stale renew error = %v, want ErrOffloadJobLeaseStale", err)
	}
}

func TestMarkOffloadJobTransitionsClearLease(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 21, 0, 0, 0, time.UTC)
	leaseUntil := base.Add(5 * time.Minute)
	segmentDone := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/21/segment_clear_lease_done.ts",
	})
	doneJobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentDone,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(completed) failed: %v", err)
	}
	if _, err := store.db.Exec(
		`UPDATE offload_jobs
		    SET lease_owner = ?, lease_expires_at = ?
		  WHERE id = ?`,
		"worker-done",
		leaseUntil.UnixMilli(),
		doneJobID,
	); err != nil {
		t.Fatalf("seed done lease failed: %v", err)
	}
	if err := store.MarkOffloadJobCompleted(nil, doneJobID); err != nil {
		t.Fatalf("MarkOffloadJobCompleted() failed: %v", err)
	}
	ownerDone, expiresDone, err := readJobLease(t, store, doneJobID)
	if err != nil {
		t.Fatalf("read done lease failed: %v", err)
	}
	if strings.TrimSpace(ownerDone.String) != "" || expiresDone.Valid {
		t.Fatalf("done transition must clear lease fields owner=%q expires_valid=%t", ownerDone.String, expiresDone.Valid)
	}

	segmentRetry := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(5 * time.Second),
		EndTime:      base.Add(7 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/21/segment_clear_lease_retry.ts",
	})
	retryJobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentRetry,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob(retry) failed: %v", err)
	}
	if _, err := store.db.Exec(
		`UPDATE offload_jobs
		    SET lease_owner = ?, lease_expires_at = ?
		  WHERE id = ?`,
		"worker-retry",
		leaseUntil.UnixMilli(),
		retryJobID,
	); err != nil {
		t.Fatalf("seed retry lease failed: %v", err)
	}
	if _, err := store.MarkOffloadJobRetry(nil, retryJobID, "temporary transport failure", true, base); err != nil {
		t.Fatalf("MarkOffloadJobRetry() failed: %v", err)
	}
	ownerRetry, expiresRetry, err := readJobLease(t, store, retryJobID)
	if err != nil {
		t.Fatalf("read retry lease failed: %v", err)
	}
	if strings.TrimSpace(ownerRetry.String) != "" || expiresRetry.Valid {
		t.Fatalf("retry transition must clear lease fields owner=%q expires_valid=%t", ownerRetry.String, expiresRetry.Valid)
	}
}

func TestMarkOffloadJobRetryAddsJitterWithinBounds(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 21, 15, 0, 0, time.UTC)

	makeJob := func(rel string) int64 {
		segmentID := mustInsertSegment(t, store, SegmentInsert{
			StartTime:    base,
			EndTime:      base.Add(2 * time.Second),
			DurationMS:   2000,
			RelativePath: rel,
		})
		jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
			SegmentID:     segmentID,
			TargetBackend: "s3_primary",
			State:         offloadJobStatePending,
		})
		if err != nil {
			t.Fatalf("InsertOffloadJob(%q) failed: %v", rel, err)
		}
		return jobID
	}

	minDelay := offloadRetryBaseDelay - offloadRetryBaseDelay/offloadRetryJitterSpan
	maxDelay := offloadRetryBaseDelay + offloadRetryBaseDelay/offloadRetryJitterSpan

	seen := make(map[time.Duration]struct{})
	for i := 0; i < 8; i++ {
		jobID := makeJob(fmt.Sprintf("2026/04/08/21/segment_retry_jitter_%d.ts", i))
		res, err := store.MarkOffloadJobRetry(nil, jobID, "temporary failure", true, base)
		if err != nil {
			t.Fatalf("MarkOffloadJobRetry(job=%d) failed: %v", i, err)
		}
		delay := res.NextRetryAt.Sub(base)
		if delay < minDelay || delay > maxDelay {
			t.Fatalf("delay(job=%d) = %s, want within [%s, %s]", i, delay, minDelay, maxDelay)
		}
		seen[delay] = struct{}{}
	}
	if len(seen) < 2 {
		t.Fatalf("expected jitter to spread retry delays across jobs, got delays=%v", seen)
	}
}

func TestMarkOffloadJobRetryJitterPreservesMaxCap(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 21, 30, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/21/segment_retry_jitter_cap.ts",
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
		Attempts:      99,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	res, err := store.MarkOffloadJobRetry(nil, jobID, "temporary failure", true, base)
	if err != nil {
		t.Fatalf("MarkOffloadJobRetry() failed: %v", err)
	}

	delay := res.NextRetryAt.Sub(base)
	minDelay := offloadRetryMaxDelay - offloadRetryMaxDelay/offloadRetryJitterSpan
	if delay < minDelay || delay > offloadRetryMaxDelay {
		t.Fatalf("delay = %s, want within [%s, %s]", delay, minDelay, offloadRetryMaxDelay)
	}
}

func readJobLease(t *testing.T, store *Store, jobID int64) (sql.NullString, sql.NullInt64, error) {
	t.Helper()
	var (
		leaseOwner sql.NullString
		expiresAt  sql.NullInt64
	)
	err := store.db.QueryRow(
		`SELECT lease_owner, lease_expires_at FROM offload_jobs WHERE id = ?`,
		jobID,
	).Scan(&leaseOwner, &expiresAt)
	return leaseOwner, expiresAt, err
}

func readJobLeaseDetails(t *testing.T, store *Store, jobID int64) (sql.NullString, sql.NullString, sql.NullInt64, error) {
	t.Helper()
	var (
		leaseOwner sql.NullString
		leaseToken sql.NullString
		expiresAt  sql.NullInt64
	)
	err := store.db.QueryRow(
		`SELECT lease_owner, lease_token, lease_expires_at FROM offload_jobs WHERE id = ?`,
		jobID,
	).Scan(&leaseOwner, &leaseToken, &expiresAt)
	return leaseOwner, leaseToken, expiresAt, err
}

func TestCommitVerifiedOffloadTransaction(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 9, 0, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/09/segment_commit_ok.ts",
		SizeBytes:    4096,
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	verifiedAt := base.Add(5 * time.Minute)
	err = store.CommitVerifiedOffload(nil, CommitVerifiedOffloadInput{
		JobID:     jobID,
		SegmentID: segmentID,
		Remote: VerifiedStorageObject{
			BackendName: "s3_primary",
			ObjectKey:   "remote/2026/04/08/09/segment_commit_ok.ts",
			SizeBytes:   4096,
			Checksum:    "etag-commit-ok",
			VerifiedAt:  verifiedAt,
		},
	})
	if err != nil {
		t.Fatalf("CommitVerifiedOffload() failed: %v", err)
	}

	var segmentState string
	if err := store.db.QueryRow(`SELECT storage_state FROM segments WHERE id = ?`, segmentID).Scan(&segmentState); err != nil {
		t.Fatalf("query segment storage_state failed: %v", err)
	}
	if segmentState != "hybrid" {
		t.Fatalf("storage_state = %q, want %q", segmentState, "hybrid")
	}

	var (
		sizeBytes      int64
		checksum       sql.NullString
		lastVerifiedAt sql.NullInt64
	)
	if err := store.db.QueryRow(
		`SELECT size_bytes, checksum, last_verified_at
		   FROM storage_objects
		  WHERE segment_id = ? AND backend_name = ? AND object_key = ?`,
		segmentID,
		"s3_primary",
		"remote/2026/04/08/09/segment_commit_ok.ts",
	).Scan(&sizeBytes, &checksum, &lastVerifiedAt); err != nil {
		t.Fatalf("query remote storage object failed: %v", err)
	}
	if sizeBytes != 4096 {
		t.Fatalf("remote size_bytes = %d, want 4096", sizeBytes)
	}
	if strings.TrimSpace(checksum.String) != "etag-commit-ok" {
		t.Fatalf("remote checksum = %q, want %q", checksum.String, "etag-commit-ok")
	}
	if !lastVerifiedAt.Valid || lastVerifiedAt.Int64 != verifiedAt.UnixMilli() {
		t.Fatalf("remote last_verified_at = %v, want %d", lastVerifiedAt, verifiedAt.UnixMilli())
	}

	var (
		jobState  string
		lastError sql.NullString
		nextRetry sql.NullInt64
	)
	if err := store.db.QueryRow(
		`SELECT state, last_error, next_retry_at FROM offload_jobs WHERE id = ?`,
		jobID,
	).Scan(&jobState, &lastError, &nextRetry); err != nil {
		t.Fatalf("query offload job failed: %v", err)
	}
	if jobState != offloadJobStateCompleted {
		t.Fatalf("offload job state = %q, want %q", jobState, offloadJobStateCompleted)
	}
	if strings.TrimSpace(lastError.String) != "" {
		t.Fatalf("offload job last_error = %q, want empty", lastError.String)
	}
	if nextRetry.Valid {
		t.Fatalf("offload job next_retry_at must be NULL, got %d", nextRetry.Int64)
	}
}

func TestCommitVerifiedOffloadRollback(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 9, 30, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/09/segment_commit_rollback.ts",
		SizeBytes:    2048,
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	err = store.CommitVerifiedOffload(nil, CommitVerifiedOffloadInput{
		JobID:     jobID + 999,
		SegmentID: segmentID,
		Remote: VerifiedStorageObject{
			BackendName: "s3_primary",
			ObjectKey:   "remote/2026/04/08/09/segment_commit_rollback.ts",
			SizeBytes:   2048,
			Checksum:    "etag-rollback",
			VerifiedAt:  base.Add(4 * time.Minute),
		},
	})
	if err == nil {
		t.Fatal("expected CommitVerifiedOffload() to fail for unknown job id")
	}

	var segmentState string
	if err := store.db.QueryRow(`SELECT storage_state FROM segments WHERE id = ?`, segmentID).Scan(&segmentState); err != nil {
		t.Fatalf("query segment storage_state failed: %v", err)
	}
	if segmentState != storageStateLocal {
		t.Fatalf("storage_state = %q, want %q", segmentState, storageStateLocal)
	}

	var remoteRows int
	if err := store.db.QueryRow(
		`SELECT COUNT(*) FROM storage_objects WHERE segment_id = ? AND backend_name = ?`,
		segmentID,
		"s3_primary",
	).Scan(&remoteRows); err != nil {
		t.Fatalf("count remote storage rows failed: %v", err)
	}
	if remoteRows != 0 {
		t.Fatalf("remote storage rows = %d, want 0", remoteRows)
	}

	var jobState string
	if err := store.db.QueryRow(`SELECT state FROM offload_jobs WHERE id = ?`, jobID).Scan(&jobState); err != nil {
		t.Fatalf("query original offload job failed: %v", err)
	}
	if jobState != offloadJobStatePending {
		t.Fatalf("offload job state = %q, want %q", jobState, offloadJobStatePending)
	}
}

func TestCommitVerifiedOffloadLeaseFence(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 10, 0, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/10/segment_commit_lease_fence.ts",
		SizeBytes:    1024,
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	claimA, err := store.ClaimDueOffloadJobs(nil, base, 1, "worker-a", 30*time.Second)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs(worker-a) failed: %v", err)
	}
	if len(claimA) != 1 {
		t.Fatalf("claimA jobs = %d, want 1", len(claimA))
	}
	claimB, err := store.ClaimDueOffloadJobs(nil, base.Add(31*time.Second), 1, "worker-b", 30*time.Second)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs(worker-b) failed: %v", err)
	}
	if len(claimB) != 1 {
		t.Fatalf("claimB jobs = %d, want 1", len(claimB))
	}

	err = store.CommitVerifiedOffload(nil, CommitVerifiedOffloadInput{
		JobID:      jobID,
		SegmentID:  segmentID,
		LeaseOwner: claimA[0].LeaseOwner,
		LeaseToken: claimA[0].LeaseToken,
		Remote: VerifiedStorageObject{
			BackendName: "s3_primary",
			ObjectKey:   "remote/2026/04/08/10/segment_commit_lease_fence.ts",
			SizeBytes:   1024,
			Checksum:    "etag-a",
			VerifiedAt:  base.Add(1 * time.Minute),
		},
	})
	if !errors.Is(err, ErrOffloadJobLeaseStale) {
		t.Fatalf("stale commit error = %v, want ErrOffloadJobLeaseStale", err)
	}

	err = store.CommitVerifiedOffload(nil, CommitVerifiedOffloadInput{
		JobID:      jobID,
		SegmentID:  segmentID,
		LeaseOwner: claimB[0].LeaseOwner,
		LeaseToken: claimB[0].LeaseToken,
		Remote: VerifiedStorageObject{
			BackendName: "s3_primary",
			ObjectKey:   "remote/2026/04/08/10/segment_commit_lease_fence.ts",
			SizeBytes:   1024,
			Checksum:    "etag-b",
			VerifiedAt:  base.Add(2 * time.Minute),
		},
	})
	if err != nil {
		t.Fatalf("CommitVerifiedOffload(worker-b) failed: %v", err)
	}
}

func TestMarkOffloadJobRetryOwnedLeaseFence(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 10, 30, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/10/segment_retry_lease_fence.ts",
		SizeBytes:    1024,
	})
	jobID, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	})
	if err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	claimA, err := store.ClaimDueOffloadJobs(nil, base, 1, "worker-a", 30*time.Second)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs(worker-a) failed: %v", err)
	}
	if len(claimA) != 1 {
		t.Fatalf("claimA jobs = %d, want 1", len(claimA))
	}
	claimB, err := store.ClaimDueOffloadJobs(nil, base.Add(31*time.Second), 1, "worker-b", 30*time.Second)
	if err != nil {
		t.Fatalf("ClaimDueOffloadJobs(worker-b) failed: %v", err)
	}
	if len(claimB) != 1 {
		t.Fatalf("claimB jobs = %d, want 1", len(claimB))
	}

	_, err = store.MarkOffloadJobRetryOwned(nil, jobID, claimA[0].LeaseOwner, claimA[0].LeaseToken, "network timeout", true, base.Add(40*time.Second))
	if !errors.Is(err, ErrOffloadJobLeaseStale) {
		t.Fatalf("stale retry error = %v, want ErrOffloadJobLeaseStale", err)
	}

	result, err := store.MarkOffloadJobRetryOwned(nil, jobID, claimB[0].LeaseOwner, claimB[0].LeaseToken, "network timeout", true, base.Add(40*time.Second))
	if err != nil {
		t.Fatalf("MarkOffloadJobRetryOwned(worker-b) failed: %v", err)
	}
	if result.State != offloadJobStateRetryWait {
		t.Fatalf("retry result state = %q, want %q", result.State, offloadJobStateRetryWait)
	}
}

func TestListRetentionTransitionCandidatesSkipsLiveTail(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 9, 0, 0, 0, time.UTC)

	insertVerifiedHybrid := func(idx int) int64 {
		t.Helper()
		start := base.Add(time.Duration(idx) * 10 * time.Second)
		end := start.Add(2 * time.Second)
		relPath := fmt.Sprintf("2026/04/08/09/segment_retention_tail_%03d.ts", idx)
		segmentID := mustInsertSegment(t, store, SegmentInsert{
			StartTime:    start,
			EndTime:      end,
			DurationMS:   2000,
			RelativePath: relPath,
			SizeBytes:    1024,
			StorageState: storageStateHybrid,
		})
		if _, err := store.db.Exec(
			`INSERT INTO storage_objects(segment_id, backend_name, object_key, state, size_bytes, checksum, last_verified_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?)`,
			segmentID,
			"s3_primary",
			"remote/"+relPath,
			storageObjectActive,
			1024,
			fmt.Sprintf("etag-%03d", idx),
			base.Add(1*time.Hour).UnixMilli(),
		); err != nil {
			t.Fatalf("insert verified remote storage object failed: %v", err)
		}
		return segmentID
	}

	insertedIDs := make([]int64, 0, liveTailRetentionKeepSegments+5)
	for i := 0; i < liveTailRetentionKeepSegments+5; i++ {
		insertedIDs = append(insertedIDs, insertVerifiedHybrid(i))
	}

	candidates, err := store.ListRetentionTransitionCandidates(nil, base.Add(2*time.Hour), 128)
	if err != nil {
		t.Fatalf("ListRetentionTransitionCandidates() failed: %v", err)
	}
	if len(candidates) != 5 {
		t.Fatalf("retention candidates = %d, want %d", len(candidates), 5)
	}

	for i := 0; i < 5; i++ {
		if candidates[i].SegmentID != insertedIDs[i] {
			t.Fatalf("candidate[%d].segment_id=%d, want %d", i, candidates[i].SegmentID, insertedIDs[i])
		}
	}
}

func TestListRetentionTransitionCandidatesReturnsNoneForLiveTailOnly(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 9, 0, 0, 0, time.UTC)

	for i := 0; i < liveTailRetentionKeepSegments; i++ {
		start := base.Add(time.Duration(i) * 10 * time.Second)
		relPath := fmt.Sprintf("2026/04/08/09/segment_retention_tail_only_%03d.ts", i)
		segmentID := mustInsertSegment(t, store, SegmentInsert{
			StartTime:    start,
			EndTime:      start.Add(2 * time.Second),
			DurationMS:   2000,
			RelativePath: relPath,
			SizeBytes:    1024,
			StorageState: storageStateHybrid,
		})
		if _, err := store.db.Exec(
			`INSERT INTO storage_objects(segment_id, backend_name, object_key, state, size_bytes, last_verified_at)
			 VALUES(?, ?, ?, ?, ?, ?)`,
			segmentID,
			"s3_primary",
			"remote/"+relPath,
			storageObjectActive,
			1024,
			base.Add(1*time.Hour).UnixMilli(),
		); err != nil {
			t.Fatalf("insert verified remote storage object failed: %v", err)
		}
	}

	candidates, err := store.ListRetentionTransitionCandidates(nil, base.Add(2*time.Hour), 128)
	if err != nil {
		t.Fatalf("ListRetentionTransitionCandidates() failed: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("retention candidates = %d, want 0", len(candidates))
	}
}

func TestCompleteRetentionTransitionRequiresVerifiedRemote(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 10, 0, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/10/segment_retention_guard.ts",
		SizeBytes:    1024,
		StorageState: "hybrid",
	})

	if _, err := store.db.Exec(
		`INSERT INTO storage_objects(segment_id, backend_name, object_key, state, size_bytes, checksum, last_verified_at)
		 VALUES(?, ?, ?, ?, ?, ?, NULL)`,
		segmentID,
		"s3_primary",
		"remote/2026/04/08/10/segment_retention_guard.ts",
		storageObjectActive,
		1024,
		"etag-guard",
	); err != nil {
		t.Fatalf("insert remote storage object failed: %v", err)
	}

	if err := store.CompleteRetentionTransition(nil, segmentID); err == nil {
		t.Fatal("expected CompleteRetentionTransition() to fail without verified remote metadata")
	}

	var segmentState string
	if err := store.db.QueryRow(`SELECT storage_state FROM segments WHERE id = ?`, segmentID).Scan(&segmentState); err != nil {
		t.Fatalf("query segment storage_state failed: %v", err)
	}
	if segmentState != "hybrid" {
		t.Fatalf("storage_state = %q, want %q", segmentState, "hybrid")
	}

	var localRows int
	if err := store.db.QueryRow(
		`SELECT COUNT(*) FROM storage_objects WHERE segment_id = ? AND backend_name = ?`,
		segmentID,
		LocalBackendName,
	).Scan(&localRows); err != nil {
		t.Fatalf("count local storage rows failed: %v", err)
	}
	if localRows != 1 {
		t.Fatalf("local storage rows = %d, want 1", localRows)
	}

	verifiedAt := base.Add(6 * time.Minute).UnixMilli()
	if _, err := store.db.Exec(
		`UPDATE storage_objects
		    SET last_verified_at = ?
		  WHERE segment_id = ? AND backend_name = ?`,
		verifiedAt,
		segmentID,
		"s3_primary",
	); err != nil {
		t.Fatalf("update remote verification timestamp failed: %v", err)
	}

	if err := store.CompleteRetentionTransition(nil, segmentID); err != nil {
		t.Fatalf("CompleteRetentionTransition() after verification failed: %v", err)
	}

	if err := store.db.QueryRow(`SELECT storage_state FROM segments WHERE id = ?`, segmentID).Scan(&segmentState); err != nil {
		t.Fatalf("query segment storage_state after transition failed: %v", err)
	}
	if segmentState != "remote" {
		t.Fatalf("storage_state = %q, want %q", segmentState, "remote")
	}

	if err := store.db.QueryRow(
		`SELECT COUNT(*) FROM storage_objects WHERE segment_id = ? AND backend_name = ?`,
		segmentID,
		LocalBackendName,
	).Scan(&localRows); err != nil {
		t.Fatalf("count local storage rows after transition failed: %v", err)
	}
	if localRows != 0 {
		t.Fatalf("local storage rows after transition = %d, want 0", localRows)
	}
}

func TestFinalizeExpiredSegmentMetadataDeletesChildrenBeforeSegment(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 11, 0, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/11/segment_finalize_order.ts",
	})

	if _, err := store.db.Exec(
		`INSERT INTO storage_objects(segment_id, backend_name, object_key, state, size_bytes)
		 VALUES(?, ?, ?, ?, ?)`,
		segmentID,
		"s3_primary",
		"remote/2026/04/08/11/segment_finalize_order.ts",
		storageObjectActive,
		2048,
	); err != nil {
		t.Fatalf("insert remote storage object failed: %v", err)
	}
	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
		Attempts:      1,
		LastError:     "temporary timeout",
	}); err != nil {
		t.Fatalf("InsertOffloadJob(pending) failed: %v", err)
	}
	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_archive",
		State:         offloadJobStateCompleted,
	}); err != nil {
		t.Fatalf("InsertOffloadJob(completed) failed: %v", err)
	}

	if _, err := store.db.Exec(`CREATE TABLE deletion_audit(seq INTEGER PRIMARY KEY AUTOINCREMENT, table_name TEXT NOT NULL)`); err != nil {
		t.Fatalf("create deletion_audit table failed: %v", err)
	}
	triggerSQL := []string{
		fmt.Sprintf(`
			CREATE TRIGGER trg_del_storage_objects
			AFTER DELETE ON storage_objects
			WHEN OLD.segment_id = %d
			BEGIN
				INSERT INTO deletion_audit(table_name) VALUES('storage_objects');
			END`, segmentID),
		fmt.Sprintf(`
			CREATE TRIGGER trg_del_offload_jobs
			AFTER DELETE ON offload_jobs
			WHEN OLD.segment_id = %d
			BEGIN
				INSERT INTO deletion_audit(table_name) VALUES('offload_jobs');
			END`, segmentID),
		fmt.Sprintf(`
			CREATE TRIGGER trg_del_segments
			AFTER DELETE ON segments
			WHEN OLD.id = %d
			BEGIN
				INSERT INTO deletion_audit(table_name) VALUES('segments');
			END`, segmentID),
	}
	for _, stmt := range triggerSQL {
		if _, err := store.db.Exec(stmt); err != nil {
			t.Fatalf("create trigger failed: %v", err)
		}
	}

	if err := store.FinalizeExpiredSegmentMetadata(nil, segmentID); err != nil {
		t.Fatalf("FinalizeExpiredSegmentMetadata() failed: %v", err)
	}

	rows, err := store.db.Query(`SELECT table_name FROM deletion_audit ORDER BY seq ASC`)
	if err != nil {
		t.Fatalf("query deletion audit failed: %v", err)
	}
	defer rows.Close()

	events := make([]string, 0)
	for rows.Next() {
		var tableName string
		if err := rows.Scan(&tableName); err != nil {
			t.Fatalf("scan deletion audit failed: %v", err)
		}
		events = append(events, tableName)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate deletion audit failed: %v", err)
	}

	if len(events) < 3 {
		t.Fatalf("expected at least 3 delete events, got %d (%v)", len(events), events)
	}
	if events[len(events)-1] != "segments" {
		t.Fatalf("last delete event = %q, want segments (%v)", events[len(events)-1], events)
	}

	seenStorageBeforeSegment := false
	seenOffloadBeforeSegment := false
	for i := 0; i < len(events)-1; i++ {
		if events[i] == "segments" {
			t.Fatalf("segment delete event must be last, got events=%v", events)
		}
		if events[i] == "storage_objects" {
			seenStorageBeforeSegment = true
		}
		if events[i] == "offload_jobs" {
			seenOffloadBeforeSegment = true
		}
	}
	if !seenStorageBeforeSegment || !seenOffloadBeforeSegment {
		t.Fatalf("expected both child tables deleted before segment, events=%v", events)
	}
}

func TestFinalizeExpiredSegmentMetadataRemovesOffloadRows(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 11, 20, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/11/segment_finalize_offload_rows.ts",
	})
	otherSegmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base.Add(4 * time.Second),
		EndTime:      base.Add(6 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/11/segment_finalize_offload_rows_other.ts",
	})

	insertJob := func(segID int64, backend, state string) {
		t.Helper()
		if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
			SegmentID:     segID,
			TargetBackend: backend,
			State:         state,
		}); err != nil {
			t.Fatalf("InsertOffloadJob(segment=%d, backend=%q, state=%q) failed: %v", segID, backend, state, err)
		}
	}

	insertJob(segmentID, "s3_primary", offloadJobStatePending)
	insertJob(segmentID, "s3_archive", offloadJobStateCompleted)
	insertJob(segmentID, "s3_secondary", offloadJobStateDegraded)
	insertJob(otherSegmentID, "s3_primary", offloadJobStatePending)

	if err := store.FinalizeExpiredSegmentMetadata(nil, segmentID); err != nil {
		t.Fatalf("FinalizeExpiredSegmentMetadata() failed: %v", err)
	}

	var targetRows int
	if err := store.db.QueryRow(
		`SELECT COUNT(*) FROM offload_jobs WHERE segment_id = ?`,
		segmentID,
	).Scan(&targetRows); err != nil {
		t.Fatalf("count target offload rows failed: %v", err)
	}
	if targetRows != 0 {
		t.Fatalf("target offload rows = %d, want 0", targetRows)
	}

	var targetStorageRows int
	if err := store.db.QueryRow(
		`SELECT COUNT(*) FROM storage_objects WHERE segment_id = ?`,
		segmentID,
	).Scan(&targetStorageRows); err != nil {
		t.Fatalf("count target storage rows failed: %v", err)
	}
	if targetStorageRows != 0 {
		t.Fatalf("target storage rows = %d, want 0", targetStorageRows)
	}

	var otherRows int
	if err := store.db.QueryRow(
		`SELECT COUNT(*) FROM offload_jobs WHERE segment_id = ?`,
		otherSegmentID,
	).Scan(&otherRows); err != nil {
		t.Fatalf("count other-segment offload rows failed: %v", err)
	}
	if otherRows != 1 {
		t.Fatalf("other-segment offload rows = %d, want 1", otherRows)
	}
}

func TestFinalizeExpiredSegmentMetadataIdempotentOnMissingSegment(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 8, 11, 40, 0, 0, time.UTC)
	segmentID := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/11/segment_finalize_idempotent.ts",
	})

	if _, err := store.InsertOffloadJob(nil, OffloadJobInsert{
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
		State:         offloadJobStatePending,
	}); err != nil {
		t.Fatalf("InsertOffloadJob() failed: %v", err)
	}

	if err := store.FinalizeExpiredSegmentMetadata(nil, segmentID); err != nil {
		t.Fatalf("FinalizeExpiredSegmentMetadata(first) failed: %v", err)
	}
	if err := store.FinalizeExpiredSegmentMetadata(nil, segmentID); err != nil {
		t.Fatalf("FinalizeExpiredSegmentMetadata(second) must be idempotent: %v", err)
	}
	if err := store.FinalizeExpiredSegmentMetadata(nil, segmentID+1000); err != nil {
		t.Fatalf("FinalizeExpiredSegmentMetadata(missing id) must be idempotent: %v", err)
	}

	var (
		segmentRows int
		storageRows int
		offloadRows int
	)
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM segments WHERE id = ?`, segmentID).Scan(&segmentRows); err != nil {
		t.Fatalf("count segment rows failed: %v", err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM storage_objects WHERE segment_id = ?`, segmentID).Scan(&storageRows); err != nil {
		t.Fatalf("count storage rows failed: %v", err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM offload_jobs WHERE segment_id = ?`, segmentID).Scan(&offloadRows); err != nil {
		t.Fatalf("count offload rows failed: %v", err)
	}
	if segmentRows != 0 || storageRows != 0 || offloadRows != 0 {
		t.Fatalf("expected no rows after idempotent finalization, got segments=%d storage=%d offload=%d", segmentRows, storageRows, offloadRows)
	}
}
