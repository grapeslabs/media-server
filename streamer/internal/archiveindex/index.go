package archiveindex

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	dbFileName           = "archive.db"
	defaultCleanupBatch  = 512
	defaultSQLiteTimeout = 5000
	storageStateLocal    = "local"
	storageStateHybrid   = "hybrid"
	storageStateRemote   = "remote"
	legacyStorageState   = "both"
	storageObjectActive  = "active"
	LocalBackendName     = "_local"
	sqliteDriverName     = "sqlite"

	ArchiveMarkerKindLoss          = "loss"
	ArchiveMarkerKindOrphanRemote  = "orphan_remote"
	ArchiveMarkerKindGap           = "gap"
	ArchiveMarkerKindDiscontinuity = "discontinuity"
)

type SegmentInsert struct {
	StartTime     time.Time
	EndTime       time.Time
	DurationMS    int64
	Discontinuity bool
	RelativePath  string
	SizeBytes     int64
	StorageState  string
}

type SegmentRecord struct {
	ID            int64
	StartTime     time.Time
	EndTime       time.Time
	DurationMS    int64
	Discontinuity bool
	RelativePath  string
	SizeBytes     int64
	StorageState  string
	CreatedAt     time.Time
}

type LiveStateRecord struct {
	MediaSequence    int64
	PlaylistSnapshot string
	UpdatedAt        time.Time
}

type Store struct {
	outputDir string
	dbPath    string
	db        *sql.DB
}

type SegmentFinalizeResult struct {
	SegmentID         int64
	OffloadJobCreated bool
}

func Open(outputDir string) (*Store, error) {
	normalized, err := normalizeOutputDir(outputDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(normalized, 0o755); err != nil {
		return nil, fmt.Errorf("archiveindex: mkdir output dir %q: %w", normalized, err)
	}

	dbPath := filepath.Join(normalized, dbFileName)
	db, err := sql.Open(sqliteDriverName, dbPath)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: open db %q: %w", dbPath, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	if err := initSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &Store{
		outputDir: normalized,
		dbPath:    dbPath,
		db:        db,
	}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) OutputDir() string {
	if s == nil {
		return ""
	}
	return s.outputDir
}

func (s *Store) DBPath() string {
	if s == nil {
		return ""
	}
	return s.dbPath
}

func (s *Store) InsertSegmentLocal(ctx context.Context, in SegmentInsert) (int64, error) {
	res, err := s.InsertSegmentWithOptionalOffload(ctx, in, "")
	if err != nil {
		return 0, err
	}
	return res.SegmentID, nil
}

func (s *Store) InsertSegmentWithOptionalOffload(ctx context.Context, in SegmentInsert, targetBackend string) (SegmentFinalizeResult, error) {
	var out SegmentFinalizeResult
	if s == nil || s.db == nil {
		return out, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	relPath := normalizeRelativePath(in.RelativePath)
	if relPath == "" {
		return out, fmt.Errorf("archiveindex: empty relative_path")
	}

	start := in.StartTime
	if start.IsZero() {
		start = time.Now().UTC()
	}
	start = start.UTC()

	durationMS := in.DurationMS
	if durationMS <= 0 {
		durationMS = in.EndTime.Sub(start).Milliseconds()
	}
	if durationMS <= 0 {
		durationMS = 1
	}

	end := in.EndTime.UTC()
	if end.IsZero() || !end.After(start) {
		end = start.Add(time.Duration(durationMS) * time.Millisecond)
	}

	storageState := strings.TrimSpace(in.StorageState)
	if storageState == "" {
		storageState = storageStateLocal
	} else if strings.EqualFold(storageState, legacyStorageState) {
		storageState = storageStateHybrid
	}
	targetBackend = strings.TrimSpace(targetBackend)
	nowUnix := time.Now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, fmt.Errorf("archiveindex: begin tx: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO segments(start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state)
		 VALUES(?, ?, ?, ?, ?, ?, ?)`,
		start.UnixMilli(),
		end.UnixMilli(),
		durationMS,
		boolToInt(in.Discontinuity),
		relPath,
		in.SizeBytes,
		storageState,
	)
	if err != nil {
		return out, fmt.Errorf("archiveindex: insert segment: %w", err)
	}
	segmentID, err := res.LastInsertId()
	if err != nil {
		return out, fmt.Errorf("archiveindex: segment last insert id: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO storage_objects(segment_id, backend_name, object_key, state, size_bytes)
		 VALUES(?, ?, ?, ?, ?)`,
		segmentID,
		LocalBackendName,
		relPath,
		storageObjectActive,
		in.SizeBytes,
	)
	if err != nil {
		return out, fmt.Errorf("archiveindex: insert local storage object: %w", err)
	}

	if targetBackend != "" {
		jobRes, execErr := tx.ExecContext(
			ctx,
			`INSERT OR IGNORE INTO offload_jobs(segment_id, target_backend, state, attempts, last_error, next_retry_at, updated_at)
			 VALUES(?, ?, ?, 0, '', NULL, ?)`,
			segmentID,
			targetBackend,
			offloadJobStatePending,
			nowUnix,
		)
		if execErr != nil {
			return out, fmt.Errorf("archiveindex: insert pending offload job: %w", execErr)
		}
		if rows, rowsErr := jobRes.RowsAffected(); rowsErr == nil && rows > 0 {
			out.OffloadJobCreated = true
		}
	}

	if err = tx.Commit(); err != nil {
		return out, fmt.Errorf("archiveindex: commit tx: %w", err)
	}
	out.SegmentID = segmentID
	return out, nil
}

func (s *Store) QuerySegmentsOverlap(ctx context.Context, start, end time.Time) ([]SegmentRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	start = start.UTC()
	end = end.UTC()
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state, created_at
		   FROM segments
		  WHERE start_time < ? AND end_time > ?
		  ORDER BY start_time ASC, id ASC`,
		end.UnixMilli(),
		start.UnixMilli(),
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: query overlap segments: %w", err)
	}
	defer rows.Close()
	return scanSegments(rows)
}

func (s *Store) QuerySegmentsByStartRange(ctx context.Context, start, end time.Time) ([]SegmentRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	start = start.UTC()
	end = end.UTC()
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state, created_at
		   FROM segments
		  WHERE start_time >= ? AND start_time < ?
		  ORDER BY start_time ASC, id ASC`,
		start.UnixMilli(),
		end.UnixMilli(),
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: query start range segments: %w", err)
	}
	defer rows.Close()
	return scanSegments(rows)
}

func (s *Store) QueryLatestSegments(ctx context.Context, limit int) ([]SegmentRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 20
	}

	rows, err := s.db.QueryContext(
		ctx,
		`WITH latest AS (
			SELECT id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state, created_at
			  FROM segments
			 ORDER BY end_time DESC, id DESC
			 LIMIT ?
		)
		SELECT id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state, created_at
		  FROM latest
		 ORDER BY end_time ASC, id ASC`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: query latest segments: %w", err)
	}
	defer rows.Close()
	return scanSegments(rows)
}

func (s *Store) QueryCleanupCandidates(ctx context.Context, endExclusive time.Time, limit int) ([]SegmentRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = defaultCleanupBatch
	}
	endExclusive = endExclusive.UTC()
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state, created_at
		   FROM segments
		  WHERE end_time <= ?
		  ORDER BY end_time ASC, id ASC
		  LIMIT ?`,
		endExclusive.UnixMilli(),
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: query cleanup candidates: %w", err)
	}
	defer rows.Close()
	return scanSegments(rows)
}

func (s *Store) DeleteSegmentByID(ctx context.Context, id int64) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM segments WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("archiveindex: delete segment %d: %w", id, err)
	}
	return nil
}

func (s *Store) FindClosestByStartTime(ctx context.Context, target time.Time, radius time.Duration) (*SegmentRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if radius < 0 {
		radius = -radius
	}
	target = target.UTC()
	minStart := target.Add(-radius).UnixMilli()
	maxStart := target.Add(radius).UnixMilli()
	targetMS := target.UnixMilli()
	row := s.db.QueryRowContext(
		ctx,
		`SELECT id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state, created_at
		   FROM segments
		  WHERE start_time BETWEEN ? AND ?
		  ORDER BY ABS(start_time - ?) ASC, start_time ASC, id ASC
		  LIMIT 1`,
		minStart,
		maxStart,
		targetMS,
	)
	seg, err := scanSegmentRow(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("archiveindex: find closest segment: %w", err)
	}
	return seg, nil
}

func (s *Store) FindSegmentByID(ctx context.Context, id int64) (*SegmentRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if id <= 0 {
		return nil, fmt.Errorf("archiveindex: invalid segment id")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	row := s.db.QueryRowContext(
		ctx,
		`SELECT id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state, created_at
		   FROM segments
		  WHERE id = ?
		  LIMIT 1`,
		id,
	)
	seg, err := scanSegmentRow(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("archiveindex: find segment by id: %w", err)
	}
	return seg, nil
}

func (s *Store) FindSegmentByRelativePath(ctx context.Context, relPath string) (*SegmentRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	normalized := normalizeRelativePath(relPath)
	if normalized == "" {
		return nil, nil
	}

	row := s.db.QueryRowContext(
		ctx,
		`SELECT id, start_time, end_time, duration_ms, discontinuity, relative_path, size_bytes, storage_state, created_at
		   FROM segments
		  WHERE relative_path = ?
		  ORDER BY id DESC
		  LIMIT 1`,
		normalized,
	)
	seg, err := scanSegmentRow(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("archiveindex: find segment by relative path: %w", err)
	}
	return seg, nil
}

func initSchema(db *sql.DB) error {
	pragmas := []string{
		fmt.Sprintf(`PRAGMA busy_timeout=%d;`, defaultSQLiteTimeout),
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA synchronous=NORMAL;`,
		`PRAGMA foreign_keys=ON;`,
		`PRAGMA wal_autocheckpoint=4096;`,
	}
	for _, stmt := range pragmas {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("archiveindex: init schema failed: %w", err)
		}
	}

	if err := ensureSegmentsSchema(db); err != nil {
		return err
	}
	if err := ensureStorageObjectsSchema(db); err != nil {
		return err
	}
	if err := ensureOffloadJobsSchema(db); err != nil {
		return err
	}
	if err := ensureArchiveMarkersSchema(db); err != nil {
		return err
	}
	if err := ensureLiveStateSchema(db); err != nil {
		return err
	}
	return nil
}

func (s *Store) UpsertLiveMediaSequence(ctx context.Context, mediaSequence int64) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if mediaSequence < 0 {
		mediaSequence = 0
	}
	nowUnix := time.Now().UTC().Unix()
	if _, err := s.db.ExecContext(
		ctx,
		`INSERT INTO live_state(id, media_sequence, updated_at)
		 VALUES(1, ?, ?)
		 ON CONFLICT(id) DO UPDATE
		       SET media_sequence = excluded.media_sequence,
		           updated_at = excluded.updated_at`,
		mediaSequence,
		nowUnix,
	); err != nil {
		return fmt.Errorf("archiveindex: upsert live media sequence: %w", err)
	}
	return nil
}

func (s *Store) GetLiveMediaSequence(ctx context.Context) (int64, bool, error) {
	state, ok, err := s.GetLiveState(ctx)
	if err != nil || !ok {
		return 0, ok, err
	}
	return state.MediaSequence, true, nil
}

func (s *Store) UpsertLiveState(ctx context.Context, mediaSequence int64, playlistSnapshot string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if mediaSequence < 0 {
		mediaSequence = 0
	}
	nowUnix := time.Now().UTC().Unix()
	if _, err := s.db.ExecContext(
		ctx,
		`INSERT INTO live_state(id, media_sequence, playlist_snapshot, updated_at)
		 VALUES(1, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE
		       SET media_sequence = excluded.media_sequence,
		           playlist_snapshot = excluded.playlist_snapshot,
		           updated_at = excluded.updated_at`,
		mediaSequence,
		playlistSnapshot,
		nowUnix,
	); err != nil {
		return fmt.Errorf("archiveindex: upsert live state: %w", err)
	}
	return nil
}

func (s *Store) GetLiveState(ctx context.Context) (LiveStateRecord, bool, error) {
	var out LiveStateRecord
	if s == nil || s.db == nil {
		return out, false, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var updatedAt int64
	if err := s.db.QueryRowContext(
		ctx,
		`SELECT media_sequence, playlist_snapshot, updated_at
		   FROM live_state
		  WHERE id = 1
		  LIMIT 1`,
	).Scan(&out.MediaSequence, &out.PlaylistSnapshot, &updatedAt); err != nil {
		if err == sql.ErrNoRows {
			return out, false, nil
		}
		return out, false, fmt.Errorf("archiveindex: get live state: %w", err)
	}
	if out.MediaSequence < 0 {
		out.MediaSequence = 0
	}
	out.UpdatedAt = time.Unix(updatedAt, 0).UTC()
	return out, true, nil
}

func ensureSegmentsSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS segments (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			start_time    INTEGER NOT NULL,
			end_time      INTEGER NOT NULL,
			duration_ms   INTEGER NOT NULL,
			discontinuity INTEGER NOT NULL DEFAULT 0,
			relative_path TEXT    NOT NULL,
			size_bytes    INTEGER NOT NULL DEFAULT 0,
			storage_state TEXT    NOT NULL DEFAULT 'local',
			created_at    INTEGER NOT NULL DEFAULT (strftime('%s','now')),
			CHECK(end_time > start_time),
			CHECK(duration_ms > 0)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_seg_time ON segments(start_time, end_time);`,
		`CREATE INDEX IF NOT EXISTS idx_seg_created ON segments(created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_seg_state ON segments(storage_state);`,
		`CREATE TRIGGER IF NOT EXISTS trg_segments_time_range_insert
		BEFORE INSERT ON segments
		FOR EACH ROW
		WHEN NEW.end_time <= NEW.start_time
		BEGIN
			SELECT RAISE(ABORT, 'archiveindex: invalid segment time range');
		END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_segments_time_range_update
		BEFORE UPDATE ON segments
		FOR EACH ROW
		WHEN NEW.end_time <= NEW.start_time
		BEGIN
			SELECT RAISE(ABORT, 'archiveindex: invalid segment time range');
		END;`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("archiveindex: ensure segments schema failed: %w", err)
		}
	}
	if _, err := db.Exec(`UPDATE segments SET storage_state = ? WHERE storage_state = ?`, storageStateHybrid, legacyStorageState); err != nil {
		return fmt.Errorf("archiveindex: migrate legacy storage_state values failed: %w", err)
	}
	return nil
}

func ensureStorageObjectsSchema(db *sql.DB) error {
	exists, err := tableExists(db, "storage_objects")
	if err != nil {
		return fmt.Errorf("archiveindex: check storage_objects table failed: %w", err)
	}
	if exists {
		columns, err := tableColumns(db, "storage_objects")
		if err != nil {
			return fmt.Errorf("archiveindex: read storage_objects columns failed: %w", err)
		}
		hasBackendName := containsString(columns, "backend_name")
		hasBackendType := containsString(columns, "backend_type")
		if !hasBackendName && hasBackendType {
			if err := migrateStorageObjectsBackendName(db); err != nil {
				return err
			}
		}
	} else {
		if _, err := db.Exec(`CREATE TABLE storage_objects (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			segment_id       INTEGER NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
			backend_name     TEXT    NOT NULL,
			object_key       TEXT    NOT NULL,
			state            TEXT    NOT NULL DEFAULT 'active',
			size_bytes       INTEGER NOT NULL DEFAULT 0,
			checksum         TEXT,
			created_at       INTEGER NOT NULL DEFAULT (strftime('%s','now')),
			last_verified_at INTEGER
		);`); err != nil {
			return fmt.Errorf("archiveindex: create storage_objects failed: %w", err)
		}
	}

	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_so_segment ON storage_objects(segment_id);`,
		`CREATE INDEX IF NOT EXISTS idx_so_backend ON storage_objects(backend_name, state);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_so_segment_backend_object ON storage_objects(segment_id, backend_name, object_key);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("archiveindex: ensure storage_objects indexes failed: %w", err)
		}
	}
	return nil
}

func migrateStorageObjectsBackendName(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("archiveindex: begin storage_objects migration: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if _, err = tx.Exec(`ALTER TABLE storage_objects RENAME TO storage_objects_legacy`); err != nil {
		return fmt.Errorf("archiveindex: rename legacy storage_objects failed: %w", err)
	}
	if _, err = tx.Exec(`CREATE TABLE storage_objects (
		id               INTEGER PRIMARY KEY AUTOINCREMENT,
		segment_id       INTEGER NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
		backend_name     TEXT    NOT NULL,
		object_key       TEXT    NOT NULL,
		state            TEXT    NOT NULL DEFAULT 'active',
		size_bytes       INTEGER NOT NULL DEFAULT 0,
		checksum         TEXT,
		created_at       INTEGER NOT NULL DEFAULT (strftime('%s','now')),
		last_verified_at INTEGER
	);`); err != nil {
		return fmt.Errorf("archiveindex: create migrated storage_objects failed: %w", err)
	}
	if _, err = tx.Exec(`INSERT INTO storage_objects(id, segment_id, backend_name, object_key, state, size_bytes, checksum, created_at, last_verified_at)
		SELECT id, segment_id, backend_type, object_key, state, size_bytes, checksum, created_at, last_verified_at
		FROM storage_objects_legacy`); err != nil {
		return fmt.Errorf("archiveindex: copy migrated storage_objects rows failed: %w", err)
	}
	if _, err = tx.Exec(`DROP TABLE storage_objects_legacy`); err != nil {
		return fmt.Errorf("archiveindex: drop legacy storage_objects failed: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("archiveindex: commit storage_objects migration failed: %w", err)
	}
	return nil
}

func ensureOffloadJobsSchema(db *sql.DB) error {
	exists, err := tableExists(db, "offload_jobs")
	if err != nil {
		return fmt.Errorf("archiveindex: check offload_jobs table failed: %w", err)
	}
	if !exists {
		if _, err := db.Exec(`CREATE TABLE offload_jobs (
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
			updated_at       INTEGER NOT NULL DEFAULT (strftime('%s','now')),
			CHECK(length(trim(target_backend)) > 0),
			CHECK(length(trim(state)) > 0),
			CHECK(attempts >= 0)
		);`); err != nil {
			return fmt.Errorf("archiveindex: create offload_jobs failed: %w", err)
		}
	} else {
		columns, err := tableColumns(db, "offload_jobs")
		if err != nil {
			return fmt.Errorf("archiveindex: read offload_jobs columns failed: %w", err)
		}
		if !containsString(columns, "lease_owner") {
			if _, err := db.Exec(`ALTER TABLE offload_jobs ADD COLUMN lease_owner TEXT`); err != nil {
				return fmt.Errorf("archiveindex: add offload_jobs.lease_owner failed: %w", err)
			}
		}
		if !containsString(columns, "lease_token") {
			if _, err := db.Exec(`ALTER TABLE offload_jobs ADD COLUMN lease_token TEXT`); err != nil {
				return fmt.Errorf("archiveindex: add offload_jobs.lease_token failed: %w", err)
			}
		}
		if !containsString(columns, "lease_expires_at") {
			if _, err := db.Exec(`ALTER TABLE offload_jobs ADD COLUMN lease_expires_at INTEGER`); err != nil {
				return fmt.Errorf("archiveindex: add offload_jobs.lease_expires_at failed: %w", err)
			}
		}
		if !containsString(columns, "updated_at") {
			if _, err := db.Exec(`ALTER TABLE offload_jobs ADD COLUMN updated_at INTEGER`); err != nil {
				return fmt.Errorf("archiveindex: add offload_jobs.updated_at failed: %w", err)
			}
		}
	}
	if _, err := db.Exec(`UPDATE offload_jobs SET state = ? WHERE state = ?`, offloadJobStateCompleted, offloadJobStateDone); err != nil {
		return fmt.Errorf("archiveindex: migrate offload_jobs done->completed failed: %w", err)
	}
	if _, err := db.Exec(`UPDATE offload_jobs SET updated_at = created_at WHERE updated_at IS NULL OR updated_at <= 0`); err != nil {
		return fmt.Errorf("archiveindex: backfill offload_jobs.updated_at failed: %w", err)
	}
	if _, err := db.Exec(
		`UPDATE offload_jobs
		    SET lease_owner = NULL,
		        lease_token = NULL
		  WHERE state = ?
		    AND lease_expires_at IS NULL
		    AND (lease_owner IS NOT NULL OR lease_token IS NOT NULL)`,
		offloadJobStateInProgress,
	); err != nil {
		return fmt.Errorf("archiveindex: sanitize legacy offload_jobs null lease owners failed: %w", err)
	}
	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_oj_state ON offload_jobs(state, next_retry_at);`,
		`CREATE INDEX IF NOT EXISTS idx_oj_lease_due ON offload_jobs(state, lease_expires_at);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("archiveindex: ensure offload_jobs indexes failed: %w", err)
		}
	}
	if _, err := db.Exec(`DROP INDEX IF EXISTS idx_oj_pending_segment_backend`); err != nil {
		return fmt.Errorf("archiveindex: drop legacy pending offload index failed: %w", err)
	}
	if _, err := db.Exec(
		`WITH ranked AS (
		     SELECT id,
		            ROW_NUMBER() OVER (
		                PARTITION BY segment_id, target_backend
		                ORDER BY
		                  CASE state
		                      WHEN 'completed' THEN 0
		                      WHEN 'in_progress' THEN 1
		                      WHEN 'retry_wait' THEN 2
		                      WHEN 'degraded' THEN 3
		                      WHEN 'pending' THEN 4
		                      ELSE 5
		                  END ASC,
		                  COALESCE(updated_at, created_at, 0) DESC,
		                  id DESC
		            ) AS rn
		       FROM offload_jobs
		)
		DELETE FROM offload_jobs
		 WHERE id IN (SELECT id FROM ranked WHERE rn > 1);`,
	); err != nil {
		return fmt.Errorf("archiveindex: dedupe offload jobs failed: %w", err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_oj_segment_backend ON offload_jobs(segment_id, target_backend)`); err != nil {
		return fmt.Errorf("archiveindex: ensure offload job uniqueness failed: %w", err)
	}
	return nil
}

func ensureArchiveMarkersSchema(db *sql.DB) error {
	exists, err := tableExists(db, "archive_markers")
	if err != nil {
		return fmt.Errorf("archiveindex: check archive_markers table failed: %w", err)
	}
	if !exists {
		if _, err := db.Exec(`CREATE TABLE archive_markers (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			segment_id  INTEGER REFERENCES segments(id) ON DELETE SET NULL,
			start_time  INTEGER NOT NULL,
			end_time    INTEGER NOT NULL,
			kind        TEXT    NOT NULL DEFAULT 'gap',
			reason      TEXT    NOT NULL,
			created_at  INTEGER NOT NULL DEFAULT (strftime('%s','now')),
			CHECK(end_time > start_time),
			CHECK(length(trim(kind)) > 0),
			CHECK(length(trim(reason)) > 0)
		);`); err != nil {
			return fmt.Errorf("archiveindex: create archive_markers failed: %w", err)
		}
	} else {
		columns, err := tableColumns(db, "archive_markers")
		if err != nil {
			return fmt.Errorf("archiveindex: read archive_markers columns failed: %w", err)
		}
		if !containsString(columns, "kind") {
			if _, err := db.Exec(`ALTER TABLE archive_markers ADD COLUMN kind TEXT`); err != nil {
				return fmt.Errorf("archiveindex: add archive_markers.kind failed: %w", err)
			}
		}
	}

	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_am_time ON archive_markers(start_time, end_time);`,
		`CREATE INDEX IF NOT EXISTS idx_am_segment ON archive_markers(segment_id);`,
		`CREATE INDEX IF NOT EXISTS idx_am_kind ON archive_markers(kind);`,
		`CREATE TRIGGER IF NOT EXISTS trg_archive_markers_time_range_insert
		BEFORE INSERT ON archive_markers
		FOR EACH ROW
		WHEN NEW.end_time <= NEW.start_time
		BEGIN
			SELECT RAISE(ABORT, 'archiveindex: invalid archive marker time range');
		END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_archive_markers_time_range_update
		BEFORE UPDATE ON archive_markers
		FOR EACH ROW
		WHEN NEW.end_time <= NEW.start_time
		BEGIN
			SELECT RAISE(ABORT, 'archiveindex: invalid archive marker time range');
		END;`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("archiveindex: ensure archive_markers schema failed: %w", err)
		}
	}
	if _, err := db.Exec(`UPDATE archive_markers SET kind = ? WHERE kind IS NULL OR TRIM(kind) = ''`, ArchiveMarkerKindGap); err != nil {
		return fmt.Errorf("archiveindex: backfill archive_markers.kind failed: %w", err)
	}
	if _, err := db.Exec(`UPDATE archive_markers SET kind = ? WHERE reason LIKE 'cleanup.orphan_remote%'`, ArchiveMarkerKindOrphanRemote); err != nil {
		return fmt.Errorf("archiveindex: classify orphan archive markers failed: %w", err)
	}
	if _, err := db.Exec(`UPDATE archive_markers SET kind = ? WHERE reason LIKE 'cleanup.remote-delete.retry%'`, ArchiveMarkerKindLoss); err != nil {
		return fmt.Errorf("archiveindex: classify loss archive markers failed: %w", err)
	}
	if _, err := db.Exec(`UPDATE archive_markers SET kind = ? WHERE LOWER(reason) LIKE 'discontinuity%'`, ArchiveMarkerKindDiscontinuity); err != nil {
		return fmt.Errorf("archiveindex: classify discontinuity archive markers failed: %w", err)
	}
	return nil
}

func ensureLiveStateSchema(db *sql.DB) error {
	exists, err := tableExists(db, "live_state")
	if err != nil {
		return fmt.Errorf("archiveindex: check live_state table failed: %w", err)
	}
	if !exists {
		if _, err := db.Exec(`CREATE TABLE live_state (
			id               INTEGER PRIMARY KEY CHECK (id = 1),
			media_sequence   INTEGER NOT NULL DEFAULT 0,
			playlist_snapshot TEXT   NOT NULL DEFAULT '',
			updated_at       INTEGER NOT NULL DEFAULT (strftime('%s','now'))
		);`); err != nil {
			return fmt.Errorf("archiveindex: create live_state failed: %w", err)
		}
	} else {
		columns, err := tableColumns(db, "live_state")
		if err != nil {
			return fmt.Errorf("archiveindex: read live_state columns failed: %w", err)
		}
		if !containsString(columns, "playlist_snapshot") {
			if _, err := db.Exec(`ALTER TABLE live_state ADD COLUMN playlist_snapshot TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("archiveindex: add live_state.playlist_snapshot failed: %w", err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO live_state(id, media_sequence, playlist_snapshot, updated_at)
	 VALUES(1, 0, '', strftime('%s','now'))
	 ON CONFLICT(id) DO NOTHING;`); err != nil {
		return fmt.Errorf("archiveindex: seed live_state row failed: %w", err)
	}
	return nil
}

func tableExists(db *sql.DB, name string) (bool, error) {
	var found int
	err := db.QueryRow(`SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ? LIMIT 1`, name).Scan(&found)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func tableColumns(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns := make([]string, 0)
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
			return nil, err
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return columns, nil
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func scanSegments(rows *sql.Rows) ([]SegmentRecord, error) {
	out := make([]SegmentRecord, 0)
	for rows.Next() {
		var (
			seg       SegmentRecord
			startMS   int64
			endMS     int64
			discInt   int
			createdAt int64
		)
		if err := rows.Scan(
			&seg.ID,
			&startMS,
			&endMS,
			&seg.DurationMS,
			&discInt,
			&seg.RelativePath,
			&seg.SizeBytes,
			&seg.StorageState,
			&createdAt,
		); err != nil {
			return nil, err
		}
		seg.StartTime = time.UnixMilli(startMS).UTC()
		seg.EndTime = time.UnixMilli(endMS).UTC()
		seg.Discontinuity = discInt == 1
		seg.CreatedAt = time.Unix(createdAt, 0).UTC()
		out = append(out, seg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanSegmentRow(row *sql.Row) (*SegmentRecord, error) {
	var (
		seg       SegmentRecord
		startMS   int64
		endMS     int64
		discInt   int
		createdAt int64
	)
	if err := row.Scan(
		&seg.ID,
		&startMS,
		&endMS,
		&seg.DurationMS,
		&discInt,
		&seg.RelativePath,
		&seg.SizeBytes,
		&seg.StorageState,
		&createdAt,
	); err != nil {
		return nil, err
	}
	seg.StartTime = time.UnixMilli(startMS).UTC()
	seg.EndTime = time.UnixMilli(endMS).UTC()
	seg.Discontinuity = discInt == 1
	seg.CreatedAt = time.Unix(createdAt, 0).UTC()
	return &seg, nil
}

func normalizeOutputDir(outputDir string) (string, error) {
	trimmed := strings.TrimSpace(outputDir)
	if trimmed == "" {
		return "", fmt.Errorf("archiveindex: output dir is empty")
	}
	abs, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", fmt.Errorf("archiveindex: resolve output dir %q: %w", trimmed, err)
	}
	return abs, nil
}

func normalizeRelativePath(relPath string) string {
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" {
		return ""
	}
	normalized := strings.ReplaceAll(trimmed, `\`, `/`)
	normalized = filepath.ToSlash(normalized)
	normalized = strings.TrimLeft(normalized, "/")
	for strings.HasPrefix(normalized, "./") {
		normalized = strings.TrimPrefix(normalized, "./")
	}
	if normalized == "." {
		return ""
	}
	return normalized
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
