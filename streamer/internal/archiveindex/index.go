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
	storageObjectActive  = "active"
	storageObjectLocal   = "local"
	sqliteDriverName     = "sqlite"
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

type Store struct {
	outputDir string
	dbPath    string
	db        *sql.DB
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
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	relPath := strings.ReplaceAll(strings.TrimSpace(in.RelativePath), `\`, `/`)
	relPath = filepath.ToSlash(relPath)
	if relPath == "" {
		return 0, fmt.Errorf("archiveindex: empty relative_path")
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
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("archiveindex: begin tx: %w", err)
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
		return 0, fmt.Errorf("archiveindex: insert segment: %w", err)
	}
	segmentID, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("archiveindex: segment last insert id: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO storage_objects(segment_id, backend_type, object_key, state, size_bytes)
		 VALUES(?, ?, ?, ?, ?)`,
		segmentID,
		storageObjectLocal,
		relPath,
		storageObjectActive,
		in.SizeBytes,
	)
	if err != nil {
		return 0, fmt.Errorf("archiveindex: insert local storage object: %w", err)
	}

	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("archiveindex: commit tx: %w", err)
	}
	return segmentID, nil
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

func initSchema(db *sql.DB) error {
	stmts := []string{
		fmt.Sprintf(`PRAGMA busy_timeout=%d;`, defaultSQLiteTimeout),
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA synchronous=NORMAL;`,
		`PRAGMA foreign_keys=ON;`,
		`CREATE TABLE IF NOT EXISTS segments (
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
		`CREATE INDEX IF NOT EXISTS idx_seg_time ON segments(start_time, end_time);`,
		`CREATE INDEX IF NOT EXISTS idx_seg_created ON segments(created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_seg_state ON segments(storage_state);`,
		`CREATE TABLE IF NOT EXISTS storage_objects (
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
		`CREATE INDEX IF NOT EXISTS idx_so_segment ON storage_objects(segment_id);`,
		`CREATE INDEX IF NOT EXISTS idx_so_backend ON storage_objects(backend_type, state);`,
		`CREATE TABLE IF NOT EXISTS offload_jobs (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			segment_id     INTEGER NOT NULL REFERENCES segments(id) ON DELETE CASCADE,
			target_backend TEXT    NOT NULL,
			state          TEXT    NOT NULL DEFAULT 'pending',
			attempts       INTEGER NOT NULL DEFAULT 0,
			last_error     TEXT,
			created_at     INTEGER NOT NULL DEFAULT (strftime('%s','now')),
			next_retry_at  INTEGER
		);`,
		`CREATE INDEX IF NOT EXISTS idx_oj_state ON offload_jobs(state, next_retry_at);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("archiveindex: init schema failed: %w", err)
		}
	}
	return nil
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

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
