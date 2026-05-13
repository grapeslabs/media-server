package archiveindex

import (
	"database/sql"
	"fmt"
	"path/filepath"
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

func TestOpenSetsWALAutoCheckpoint(t *testing.T) {
	store := openTestStore(t)

	var checkpointPages int
	if err := store.db.QueryRow(`PRAGMA wal_autocheckpoint;`).Scan(&checkpointPages); err != nil {
		t.Fatalf("PRAGMA wal_autocheckpoint query failed: %v", err)
	}
	if checkpointPages != 4096 {
		t.Fatalf("wal_autocheckpoint = %d, want 4096", checkpointPages)
	}
}

func TestQueryLatestSegmentsReturnsNewestInAscendingOrder(t *testing.T) {
	store := openTestStore(t)
	base := time.Date(2026, 4, 9, 10, 0, 0, 0, time.UTC)

	for i := 0; i < 5; i++ {
		start := base.Add(time.Duration(i) * 2 * time.Second)
		relPath := fmt.Sprintf("2026/04/09/10/segment_%d.ts", i)
		mustInsertSegment(t, store, SegmentInsert{
			StartTime:    start,
			EndTime:      start.Add(2 * time.Second),
			DurationMS:   2000,
			RelativePath: relPath,
			StorageState: storageStateLocal,
		})
	}

	latest, err := store.QueryLatestSegments(nil, 3)
	if err != nil {
		t.Fatalf("QueryLatestSegments() failed: %v", err)
	}
	if len(latest) != 3 {
		t.Fatalf("latest count = %d, want 3", len(latest))
	}
	if latest[0].RelativePath != "2026/04/09/10/segment_2.ts" ||
		latest[1].RelativePath != "2026/04/09/10/segment_3.ts" ||
		latest[2].RelativePath != "2026/04/09/10/segment_4.ts" {
		t.Fatalf("latest ordering mismatch: %+v", latest)
	}
}

func TestLiveMediaSequenceStateRoundTrip(t *testing.T) {
	store := openTestStore(t)

	sequence, ok, err := store.GetLiveMediaSequence(nil)
	if err != nil {
		t.Fatalf("GetLiveMediaSequence(initial) failed: %v", err)
	}
	if !ok {
		t.Fatal("GetLiveMediaSequence(initial) must report existing state row")
	}
	if sequence != 0 {
		t.Fatalf("initial media sequence = %d, want 0", sequence)
	}

	if err := store.UpsertLiveMediaSequence(nil, 77); err != nil {
		t.Fatalf("UpsertLiveMediaSequence() failed: %v", err)
	}

	sequence, ok, err = store.GetLiveMediaSequence(nil)
	if err != nil {
		t.Fatalf("GetLiveMediaSequence(updated) failed: %v", err)
	}
	if !ok {
		t.Fatal("GetLiveMediaSequence(updated) must report existing state row")
	}
	if sequence != 77 {
		t.Fatalf("updated media sequence = %d, want 77", sequence)
	}

	state, ok, err := store.GetLiveState(nil)
	if err != nil {
		t.Fatalf("GetLiveState() failed: %v", err)
	}
	if !ok {
		t.Fatal("GetLiveState() must report existing state row")
	}
	if state.PlaylistSnapshot != "" {
		t.Fatalf("playlist snapshot after sequence-only update = %q, want empty", state.PlaylistSnapshot)
	}
}

func TestLiveStateRoundTripWithPlaylistSnapshot(t *testing.T) {
	store := openTestStore(t)
	snapshot := "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:21\n#EXTINF:4.000,\n2026/04/09/10/segment.ts\n"

	if err := store.UpsertLiveState(nil, 21, snapshot); err != nil {
		t.Fatalf("UpsertLiveState() failed: %v", err)
	}

	state, ok, err := store.GetLiveState(nil)
	if err != nil {
		t.Fatalf("GetLiveState() failed: %v", err)
	}
	if !ok {
		t.Fatal("GetLiveState() must report existing state row")
	}
	if state.MediaSequence != 21 {
		t.Fatalf("state media sequence = %d, want 21", state.MediaSequence)
	}
	if state.PlaylistSnapshot != snapshot {
		t.Fatalf("state playlist snapshot mismatch:\nwant:\n%s\ngot:\n%s", snapshot, state.PlaylistSnapshot)
	}
}

func TestInsertSegmentLocalPersistsSegmentAndStorageObject(t *testing.T) {
	store := openTestStore(t)
	if LocalBackendName != "_local" {
		t.Fatalf("LocalBackendName = %q, want %q", LocalBackendName, "_local")
	}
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
		`SELECT COUNT(*) FROM storage_objects WHERE segment_id = ? AND backend_name = ? AND object_key = ? AND state = ?`,
		id,
		LocalBackendName,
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
		StorageState: "  hybrid  ",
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
	if strings.TrimSpace(items[0].StorageState) != "hybrid" {
		t.Fatalf("storage_state = %q, want %q", items[0].StorageState, "hybrid")
	}
}

func TestOpenMigratesBackendTypeToBackendName(t *testing.T) {
	outputDir := t.TempDir()
	dbPath := filepath.Join(outputDir, dbFileName)

	legacyDB, err := sql.Open(sqliteDriverName, dbPath)
	if err != nil {
		t.Fatalf("open legacy db failed: %v", err)
	}
	legacyStatements := []string{
		`PRAGMA foreign_keys=ON;`,
		`CREATE TABLE segments (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			start_time    INTEGER NOT NULL,
			end_time      INTEGER NOT NULL,
			duration_ms   INTEGER NOT NULL,
			discontinuity INTEGER NOT NULL DEFAULT 0,
			relative_path TEXT    NOT NULL,
			size_bytes    INTEGER NOT NULL DEFAULT 0,
			storage_state TEXT    NOT NULL DEFAULT 'local',
			created_at    INTEGER NOT NULL DEFAULT (strftime('%s','now'))
		);`,
		`CREATE TABLE storage_objects (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			segment_id       INTEGER NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
			backend_type     TEXT    NOT NULL,
			object_key       TEXT    NOT NULL,
			state            TEXT    NOT NULL DEFAULT 'active',
			size_bytes       INTEGER NOT NULL DEFAULT 0,
			checksum         TEXT,
			created_at       INTEGER NOT NULL DEFAULT (strftime('%s','now')),
			last_verified_at INTEGER
		);`,
		`CREATE TABLE offload_jobs (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			segment_id       INTEGER NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
			target_backend   TEXT    NOT NULL,
			state            TEXT    NOT NULL DEFAULT 'pending',
			attempts         INTEGER NOT NULL DEFAULT 0,
			last_error       TEXT,
			created_at       INTEGER NOT NULL DEFAULT (strftime('%s','now')),
			next_retry_at    INTEGER,
			lease_owner      TEXT,
			lease_token      TEXT,
			lease_expires_at INTEGER,
			updated_at       INTEGER NOT NULL DEFAULT (strftime('%s','now'))
		);`,
		`INSERT INTO segments(start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state)
		 VALUES(?, ?, ?, ?, ?, ?, ?)`,
		`INSERT INTO storage_objects(segment_id, backend_type, object_key, state, size_bytes)
		 VALUES(?, ?, ?, ?, ?)`,
		`INSERT INTO offload_jobs(segment_id, target_backend, state, attempts, last_error, next_retry_at, lease_owner, lease_token, lease_expires_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
	}
	start := time.Date(2026, 4, 7, 9, 0, 0, 0, time.UTC).UnixMilli()
	end := time.Date(2026, 4, 7, 9, 0, 2, 0, time.UTC).UnixMilli()
	if _, err := legacyDB.Exec(legacyStatements[0]); err != nil {
		t.Fatalf("legacy pragma failed: %v", err)
	}
	if _, err := legacyDB.Exec(legacyStatements[1]); err != nil {
		t.Fatalf("legacy create segments failed: %v", err)
	}
	if _, err := legacyDB.Exec(legacyStatements[2]); err != nil {
		t.Fatalf("legacy create storage_objects failed: %v", err)
	}
	if _, err := legacyDB.Exec(legacyStatements[3]); err != nil {
		t.Fatalf("legacy create offload_jobs failed: %v", err)
	}
	if _, err := legacyDB.Exec(legacyStatements[4], start, end, 2000, 0, "2026/04/07/09/segment.ts", 100, storageStateLocal); err != nil {
		t.Fatalf("legacy insert segment failed: %v", err)
	}
	if _, err := legacyDB.Exec(legacyStatements[5], 1, "legacy_backend", "2026/04/07/09/segment.ts", storageObjectActive, 100); err != nil {
		t.Fatalf("legacy insert storage object failed: %v", err)
	}
	if _, err := legacyDB.Exec(legacyStatements[6], 1, "legacy_target", "done", 0, "", nil, nil, nil, nil, 0); err != nil {
		t.Fatalf("legacy insert offload job failed: %v", err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatalf("legacy close failed: %v", err)
	}

	store, err := Open(outputDir)
	if err != nil {
		t.Fatalf("Open() migration failed: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Fatalf("Close() failed: %v", closeErr)
		}
	})

	columns := listTableColumns(t, store.db, "storage_objects")
	if hasString(columns, "backend_type") {
		t.Fatalf("legacy backend_type column still present: %v", columns)
	}
	if !hasString(columns, "backend_name") {
		t.Fatalf("backend_name column missing after migration: %v", columns)
	}

	var (
		backendName string
		objectKey   string
		state       string
		sizeBytes   int64
	)
	if err := store.db.QueryRow(`SELECT backend_name, object_key, state, size_bytes FROM storage_objects WHERE segment_id = 1`).Scan(
		&backendName,
		&objectKey,
		&state,
		&sizeBytes,
	); err != nil {
		t.Fatalf("query migrated storage object failed: %v", err)
	}
	if backendName != "legacy_backend" {
		t.Fatalf("backend_name = %q, want legacy_backend", backendName)
	}
	if objectKey != "2026/04/07/09/segment.ts" || state != storageObjectActive || sizeBytes != 100 {
		t.Fatalf("migrated storage object mismatch: object_key=%q state=%q size=%d", objectKey, state, sizeBytes)
	}

	var offloadState string
	if err := store.db.QueryRow(`SELECT state FROM offload_jobs WHERE segment_id = 1 AND target_backend = 'legacy_target'`).Scan(&offloadState); err != nil {
		t.Fatalf("query migrated offload job failed: %v", err)
	}
	if offloadState != offloadJobStateCompleted {
		t.Fatalf("offload job state = %q, want %q", offloadState, offloadJobStateCompleted)
	}
}

func TestOpenDedupeOffloadJobsKeepsBestStateAndLatestUpdate(t *testing.T) {
	outputDir := t.TempDir()
	dbPath := filepath.Join(outputDir, dbFileName)

	legacyDB, err := sql.Open(sqliteDriverName, dbPath)
	if err != nil {
		t.Fatalf("open legacy db failed: %v", err)
	}
	start := time.Date(2026, 4, 9, 9, 0, 0, 0, time.UTC).UnixMilli()
	end := time.Date(2026, 4, 9, 9, 0, 2, 0, time.UTC).UnixMilli()
	if _, err := legacyDB.Exec(`CREATE TABLE segments (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		start_time    INTEGER NOT NULL,
		end_time      INTEGER NOT NULL,
		duration_ms   INTEGER NOT NULL,
		discontinuity INTEGER NOT NULL DEFAULT 0,
		relative_path TEXT    NOT NULL,
		size_bytes    INTEGER NOT NULL DEFAULT 0,
		storage_state TEXT    NOT NULL DEFAULT 'local',
		created_at    INTEGER NOT NULL DEFAULT (strftime('%s','now'))
	);`); err != nil {
		t.Fatalf("legacy create segments failed: %v", err)
	}
	if _, err := legacyDB.Exec(`CREATE TABLE offload_jobs (
		id               INTEGER PRIMARY KEY AUTOINCREMENT,
		segment_id       INTEGER NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		target_backend   TEXT    NOT NULL,
		state            TEXT    NOT NULL DEFAULT 'pending',
		attempts         INTEGER NOT NULL DEFAULT 0,
		last_error       TEXT,
		created_at       INTEGER NOT NULL DEFAULT (strftime('%s','now')),
		next_retry_at    INTEGER,
		lease_owner      TEXT,
		lease_token      TEXT,
		lease_expires_at INTEGER,
		updated_at       INTEGER NOT NULL DEFAULT (strftime('%s','now'))
	);`); err != nil {
		t.Fatalf("legacy create offload_jobs failed: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO segments(id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state)
		VALUES(1, ?, ?, 2000, 0, '2026/04/09/09/segment_1.ts', 100, 'local'),
		      (2, ?, ?, 2000, 0, '2026/04/09/09/segment_2.ts', 100, 'local')`,
		start, end, start+3000, end+3000,
	); err != nil {
		t.Fatalf("legacy insert segments failed: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO offload_jobs(segment_id, target_backend, state, attempts, updated_at)
		VALUES
		  (1, 'archive-s3', 'pending',   0, 200),
		  (1, 'archive-s3', 'completed', 1, 100),
		  (2, 'archive-s3', 'pending',   0, 101),
		  (2, 'archive-s3', 'pending',   1, 305)`); err != nil {
		t.Fatalf("legacy insert duplicate offload jobs failed: %v", err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatalf("legacy close failed: %v", err)
	}

	store, err := Open(outputDir)
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Fatalf("Close() failed: %v", closeErr)
		}
	})

	rows, err := store.db.Query(`SELECT segment_id, target_backend, state, attempts, updated_at
		FROM offload_jobs ORDER BY segment_id ASC`)
	if err != nil {
		t.Fatalf("query deduped offload_jobs failed: %v", err)
	}
	defer rows.Close()

	type row struct {
		segmentID int64
		backend   string
		state     string
		attempts  int
		updatedAt int64
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.segmentID, &r.backend, &r.state, &r.attempts, &r.updatedAt); err != nil {
			t.Fatalf("scan deduped row failed: %v", err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate deduped rows failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("deduped rows = %d, want 2", len(got))
	}
	if got[0].segmentID != 1 || got[0].state != offloadJobStateCompleted {
		t.Fatalf("segment 1 row = %+v, want completed row", got[0])
	}
	if got[1].segmentID != 2 || got[1].updatedAt != 305 {
		t.Fatalf("segment 2 row = %+v, want latest updated_at row", got[1])
	}
}

func TestOpenSanitizesLegacyInProgressNullLeaseOwnerToken(t *testing.T) {
	outputDir := t.TempDir()
	dbPath := filepath.Join(outputDir, dbFileName)

	legacyDB, err := sql.Open(sqliteDriverName, dbPath)
	if err != nil {
		t.Fatalf("open legacy db failed: %v", err)
	}
	start := time.Date(2026, 4, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	end := time.Date(2026, 4, 9, 10, 0, 2, 0, time.UTC).UnixMilli()
	if _, err := legacyDB.Exec(`CREATE TABLE segments (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		start_time    INTEGER NOT NULL,
		end_time      INTEGER NOT NULL,
		duration_ms   INTEGER NOT NULL,
		discontinuity INTEGER NOT NULL DEFAULT 0,
		relative_path TEXT    NOT NULL,
		size_bytes    INTEGER NOT NULL DEFAULT 0,
		storage_state TEXT    NOT NULL DEFAULT 'local',
		created_at    INTEGER NOT NULL DEFAULT (strftime('%s','now'))
	);`); err != nil {
		t.Fatalf("legacy create segments failed: %v", err)
	}
	if _, err := legacyDB.Exec(`CREATE TABLE offload_jobs (
		id               INTEGER PRIMARY KEY AUTOINCREMENT,
		segment_id       INTEGER NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		target_backend   TEXT    NOT NULL,
		state            TEXT    NOT NULL DEFAULT 'pending',
		attempts         INTEGER NOT NULL DEFAULT 0,
		last_error       TEXT,
		created_at       INTEGER NOT NULL DEFAULT (strftime('%s','now')),
		next_retry_at    INTEGER,
		lease_owner      TEXT,
		lease_token      TEXT,
		lease_expires_at INTEGER,
		updated_at       INTEGER NOT NULL DEFAULT (strftime('%s','now'))
	);`); err != nil {
		t.Fatalf("legacy create offload_jobs failed: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO segments(id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state)
		VALUES(1, ?, ?, 2000, 0, '2026/04/09/10/segment_legacy_null_lease.ts', 100, 'local')`, start, end); err != nil {
		t.Fatalf("legacy insert segment failed: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO offload_jobs(segment_id, target_backend, state, attempts, lease_owner, lease_token, lease_expires_at, updated_at)
		VALUES(1, 'archive-s3', 'in_progress', 2, 'worker-legacy', 'token-legacy', NULL, 150)`); err != nil {
		t.Fatalf("legacy insert offload job failed: %v", err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatalf("legacy close failed: %v", err)
	}

	store, err := Open(outputDir)
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Fatalf("Close() failed: %v", closeErr)
		}
	})

	var owner sql.NullString
	var token sql.NullString
	var state string
	if err := store.db.QueryRow(`SELECT state, lease_owner, lease_token FROM offload_jobs WHERE segment_id = 1`).Scan(&state, &owner, &token); err != nil {
		t.Fatalf("query migrated offload job failed: %v", err)
	}
	if state != offloadJobStateInProgress {
		t.Fatalf("state = %q, want %q", state, offloadJobStateInProgress)
	}
	if strings.TrimSpace(owner.String) != "" || strings.TrimSpace(token.String) != "" {
		t.Fatalf("legacy null-lease owner/token must be cleared, owner=%q token=%q", owner.String, token.String)
	}
}

func TestFindSegmentByRelativePath(t *testing.T) {
	store := openTestStore(t)
	start := time.Date(2026, 4, 7, 16, 0, 0, 0, time.UTC)
	wantPath := "2026/04/07/16/segment_2026-04-07_16-00-00.ts"
	id := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: wantPath,
		StorageState: storageStateLocal,
	})

	got, err := store.FindSegmentByRelativePath(nil, "  ./2026\\04\\07\\16\\segment_2026-04-07_16-00-00.ts  ")
	if err != nil {
		t.Fatalf("FindSegmentByRelativePath() failed: %v", err)
	}
	if got == nil {
		t.Fatal("FindSegmentByRelativePath() returned nil")
	}
	if got.ID != id {
		t.Fatalf("segment id = %d, want %d", got.ID, id)
	}
	if got.RelativePath != wantPath {
		t.Fatalf("relative_path = %q, want %q", got.RelativePath, wantPath)
	}
}

func TestFindSegmentByRelativePathReturnsNilWhenMissing(t *testing.T) {
	store := openTestStore(t)

	got, err := store.FindSegmentByRelativePath(nil, "2026/04/07/16/missing.ts")
	if err != nil {
		t.Fatalf("FindSegmentByRelativePath() failed: %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil result for missing path, got %+v", got)
	}

	got, err = store.FindSegmentByRelativePath(nil, "   ")
	if err != nil {
		t.Fatalf("FindSegmentByRelativePath(empty) failed: %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil result for empty path, got %+v", got)
	}
}

func TestFindSegmentByID(t *testing.T) {
	store := openTestStore(t)
	start := time.Date(2026, 4, 7, 17, 0, 0, 0, time.UTC)
	wantPath := "2026/04/07/17/segment_2026-04-07_17-00-00.ts"
	id := mustInsertSegment(t, store, SegmentInsert{
		StartTime:    start,
		EndTime:      start.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: wantPath,
		StorageState: storageStateLocal,
	})

	got, err := store.FindSegmentByID(nil, id)
	if err != nil {
		t.Fatalf("FindSegmentByID() failed: %v", err)
	}
	if got == nil {
		t.Fatal("FindSegmentByID() returned nil")
	}
	if got.ID != id {
		t.Fatalf("segment id = %d, want %d", got.ID, id)
	}
	if got.RelativePath != wantPath {
		t.Fatalf("relative_path = %q, want %q", got.RelativePath, wantPath)
	}
}

func listTableColumns(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		t.Fatalf("table_info(%s) failed: %v", table, err)
	}
	defer rows.Close()

	out := make([]string, 0)
	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			defaultV  sql.NullString
			primaryID int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultV, &primaryID); err != nil {
			t.Fatalf("scan table_info(%s) failed: %v", table, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate table_info(%s) failed: %v", table, err)
	}
	return out
}

func hasString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
