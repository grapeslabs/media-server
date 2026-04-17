package hlsarchive

import (
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"videostream/internal/archiveindex"
	"videostream/internal/config"
)

func insertStorageObjectForTest(t *testing.T, dbPath string, segmentID int64, backendName string, objectKey string, state string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(
		`INSERT INTO storage_objects(segment_id, backend_name, object_key, state, size_bytes) VALUES (?, ?, ?, ?, ?)`,
		segmentID,
		backendName,
		objectKey,
		state,
		int64(1024),
	); err != nil {
		t.Fatalf("insert storage object failed: %v", err)
	}
}

func updateSegmentStorageStateForTest(t *testing.T, dbPath string, segmentID int64, state string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`UPDATE segments SET storage_state = ? WHERE id = ?`, state, segmentID); err != nil {
		t.Fatalf("update segment storage state failed: %v", err)
	}
}

func deleteStorageObjectForBackendForTest(t *testing.T, dbPath string, segmentID int64, backendName string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(
		`DELETE FROM storage_objects WHERE segment_id = ? AND backend_name = ?`,
		segmentID,
		backendName,
	); err != nil {
		t.Fatalf("delete storage object failed: %v", err)
	}
}

func TestBuildResolverHints(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "stream_hints",
		OutputDir: t.TempDir(),
	}
	idx := openTestIndex(t, sc.OutputDir)

	start := time.Date(2026, 4, 7, 17, 0, 0, 0, time.UTC)
	relPath := "2026/04/07/17/segment_2026-04-07_17-00-00.ts"
	segmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: relPath,
		StorageState: "hybrid",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}

	insertStorageObjectForTest(t, idx.DBPath(), segmentID, "s3-main", "remote\\path\\segment.ts", "active")
	insertStorageObjectForTest(t, idx.DBPath(), segmentID, "sftp-edge", "stream/segment.ts", "active")
	insertStorageObjectForTest(t, idx.DBPath(), segmentID, "ftp-archive", "stream/stale.ts", "pending")
	insertStorageObjectForTest(t, idx.DBPath(), segmentID, "s3-main", "remote/path/segment.ts", "active")

	hints, err := BuildResolverHints(sc, "  ./2026\\04\\07\\17\\segment_2026-04-07_17-00-00.ts  ", 0)
	if err != nil {
		t.Fatalf("BuildResolverHints() failed: %v", err)
	}
	if len(hints) != 2 {
		t.Fatalf("hints len = %d, want 2 (%+v)", len(hints), hints)
	}
	if hints[0].BackendName != "s3-main" || hints[0].ObjectKey != "remote/path/segment.ts" {
		t.Fatalf("hint[0] = %+v", hints[0])
	}
	if hints[1].BackendName != "sftp-edge" || hints[1].ObjectKey != "stream/segment.ts" {
		t.Fatalf("hint[1] = %+v", hints[1])
	}
}

func TestBuildResolverHintsWithExplicitSegmentID(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "stream_hints_segment",
		OutputDir: t.TempDir(),
	}
	idx := openTestIndex(t, sc.OutputDir)

	start := time.Date(2026, 4, 7, 18, 0, 0, 0, time.UTC)
	segmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/18/segment_2026-04-07_18-00-00.ts",
		StorageState: "hybrid",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
	insertStorageObjectForTest(t, idx.DBPath(), segmentID, "s3-main", "direct/object.ts", "active")

	hints, err := BuildResolverHints(sc, "2026/04/07/18/missing.ts", segmentID)
	if err != nil {
		t.Fatalf("BuildResolverHints() failed: %v", err)
	}
	if len(hints) != 1 {
		t.Fatalf("hints len = %d, want 1", len(hints))
	}
	if hints[0].BackendName != "s3-main" || hints[0].ObjectKey != "direct/object.ts" {
		t.Fatalf("hint = %+v", hints[0])
	}
}

func TestBuildResolverHintsReturnsEmptyWhenNoSegmentOrRows(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "stream_hints_empty",
		OutputDir: t.TempDir(),
	}
	idx := openTestIndex(t, sc.OutputDir)

	start := time.Date(2026, 4, 7, 19, 0, 0, 0, time.UTC)
	_, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/07/19/segment_2026-04-07_19-00-00.ts",
		StorageState: "local",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}

	hints, err := BuildResolverHints(sc, "2026/04/07/19/segment_2026-04-07_19-00-00.ts", 0)
	if err != nil {
		t.Fatalf("BuildResolverHints() failed: %v", err)
	}
	if len(hints) != 0 {
		t.Fatalf("expected no hints for local-only segment, got %+v", hints)
	}

	hints, err = BuildResolverHints(sc, "2026/04/07/19/missing.ts", 0)
	if err != nil {
		t.Fatalf("BuildResolverHints(missing) failed: %v", err)
	}
	if len(hints) != 0 {
		t.Fatalf("expected no hints for missing segment, got %+v", hints)
	}
}

func TestReadableSegmentCandidatesFromIndexAndStorageState(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "stream_readable_candidates",
		OutputDir: t.TempDir(),
	}
	idx := openTestIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC)

	localSegmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/12/segment_local.ts",
		StorageState: "local",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal(local) failed: %v", err)
	}

	remoteSegmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    base.Add(2 * time.Second),
		EndTime:      base.Add(4 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/12/segment_remote.ts",
		StorageState: "remote",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal(remote) failed: %v", err)
	}
	updateSegmentStorageStateForTest(t, idx.DBPath(), remoteSegmentID, "remote")
	deleteStorageObjectForBackendForTest(t, idx.DBPath(), remoteSegmentID, archiveindex.LocalBackendName)
	insertStorageObjectForTest(t, idx.DBPath(), remoteSegmentID, "s3-main", "bucket\\stream\\segment_remote.ts", "active")
	insertStorageObjectForTest(t, idx.DBPath(), remoteSegmentID, "s3-main", "bucket/stream/segment_remote.ts", "active")

	unreadableSegmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    base.Add(4 * time.Second),
		EndTime:      base.Add(6 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/12/segment_unreadable.ts",
		StorageState: "remote",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal(unreadable) failed: %v", err)
	}
	updateSegmentStorageStateForTest(t, idx.DBPath(), unreadableSegmentID, "remote")
	deleteStorageObjectForBackendForTest(t, idx.DBPath(), unreadableSegmentID, archiveindex.LocalBackendName)
	insertStorageObjectForTest(t, idx.DBPath(), unreadableSegmentID, "s3-main", "bucket/stream/segment_unreadable.ts", "pending")

	candidates, err := QueryReadableSegmentCandidatesInRange(sc, base, base.Add(7*time.Second))
	if err != nil {
		t.Fatalf("QueryReadableSegmentCandidatesInRange() failed: %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates len = %d, want 2 (%+v)", len(candidates), candidates)
	}
	if candidates[0].ID != localSegmentID || candidates[0].RelativePath != "2026/04/08/12/segment_local.ts" {
		t.Fatalf("candidate[0] = %+v", candidates[0])
	}
	if len(candidates[0].ResolverHints) != 0 {
		t.Fatalf("candidate[0] hints = %+v, want none", candidates[0].ResolverHints)
	}
	if candidates[1].ID != remoteSegmentID || candidates[1].RelativePath != "2026/04/08/12/segment_remote.ts" {
		t.Fatalf("candidate[1] = %+v", candidates[1])
	}
	if len(candidates[1].ResolverHints) != 1 {
		t.Fatalf("candidate[1] hints len = %d, want 1 (%+v)", len(candidates[1].ResolverHints), candidates[1].ResolverHints)
	}
	if candidates[1].ResolverHints[0].BackendName != "s3-main" || candidates[1].ResolverHints[0].ObjectKey != "bucket/stream/segment_remote.ts" {
		t.Fatalf("candidate[1] hint = %+v", candidates[1].ResolverHints[0])
	}
}

func TestReadableSegmentCandidatesKeepRelativePathFormat(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "stream_readable_path_format",
		OutputDir: t.TempDir(),
	}
	idx := openTestIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 8, 13, 0, 0, 0, time.UTC)
	_, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "  ./2026\\04\\08\\13\\segment_2026-04-08_13-00-00.ts  ",
		StorageState: "local",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}

	candidates, err := QueryReadableSegmentCandidatesInRange(sc, base.Add(-time.Second), base.Add(3*time.Second))
	if err != nil {
		t.Fatalf("QueryReadableSegmentCandidatesInRange() failed: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("candidates len = %d, want 1", len(candidates))
	}
	if candidates[0].RelativePath != "2026/04/08/13/segment_2026-04-08_13-00-00.ts" {
		t.Fatalf("relative path = %q, want %q", candidates[0].RelativePath, "2026/04/08/13/segment_2026-04-08_13-00-00.ts")
	}
}

func TestReadableSegmentCandidatesNoDirectoryWalkFallback(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "stream_readable_no_walk",
		OutputDir: t.TempDir(),
	}
	idx := openTestIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 8, 14, 0, 0, 0, time.UTC)
	segmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: "2026/04/08/14/segment_remote_only.ts",
		StorageState: "remote",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
	updateSegmentStorageStateForTest(t, idx.DBPath(), segmentID, "remote")
	deleteStorageObjectForBackendForTest(t, idx.DBPath(), segmentID, archiveindex.LocalBackendName)
	insertStorageObjectForTest(t, idx.DBPath(), segmentID, "sftp-archive", "bucket/remote/segment_remote_only.ts", "active")

	candidates, err := QueryReadableSegmentCandidatesInRange(sc, base.Add(-time.Second), base.Add(3*time.Second))
	if err != nil {
		t.Fatalf("QueryReadableSegmentCandidatesInRange() failed: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("candidates len = %d, want 1 (%+v)", len(candidates), candidates)
	}
	if candidates[0].RelativePath != "2026/04/08/14/segment_remote_only.ts" {
		t.Fatalf("relative path = %q", candidates[0].RelativePath)
	}
	if len(candidates[0].ResolverHints) != 1 {
		t.Fatalf("hints len = %d, want 1 (%+v)", len(candidates[0].ResolverHints), candidates[0].ResolverHints)
	}
	if candidates[0].ResolverHints[0].BackendName != "sftp-archive" || candidates[0].ResolverHints[0].ObjectKey != "bucket/remote/segment_remote_only.ts" {
		t.Fatalf("hint = %+v", candidates[0].ResolverHints[0])
	}
}
