package archiveindex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	offloadJobStatePending    = "pending"
	offloadJobStateInProgress = "in_progress"
	offloadJobStateRetryWait  = "retry_wait"
	offloadJobStateDegraded   = "degraded"
	offloadJobStateCompleted  = "completed"
	offloadJobStateDone       = "done" // legacy state value migrated at open

	offloadRetryBaseDelay  = 1 * time.Minute
	offloadRetryMaxDelay   = 30 * time.Minute
	offloadRetryJitterSpan = 5
	offloadDegradedAttempt = 5
)

var ErrOffloadJobLeaseStale = errors.New("archiveindex: offload job lease is stale")

type StorageObjectRecord struct {
	ID             int64
	SegmentID      int64
	BackendName    string
	ObjectKey      string
	State          string
	SizeBytes      int64
	Checksum       string
	CreatedAt      time.Time
	LastVerifiedAt *time.Time
}

type OffloadJobInsert struct {
	SegmentID     int64
	TargetBackend string
	State         string
	Attempts      int
	LastError     string
	NextRetryAt   *time.Time
}

type OffloadJobRecord struct {
	ID             int64
	SegmentID      int64
	TargetBackend  string
	State          string
	Attempts       int
	LastError      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	NextRetryAt    *time.Time
	LeaseOwner     string
	LeaseToken     string
	LeaseExpiresAt *time.Time
}

type OffloadJobRetryResult struct {
	State       string
	Attempts    int
	LastError   string
	NextRetryAt time.Time
}

type OffloadBackendStatus struct {
	BackendName      string
	PendingBacklog   int
	RetryWaitBacklog int
	DegradedBacklog  int
	RetryDue         int
	ErrorRows        int
}

type ArchiveMarkerInsert struct {
	SegmentID *int64
	StartTime time.Time
	EndTime   time.Time
	Kind      string
	Reason    string
}

type ArchiveMarkerRecord struct {
	ID        int64
	SegmentID *int64
	StartTime time.Time
	EndTime   time.Time
	Kind      string
	Reason    string
	CreatedAt time.Time
}

type VerifiedStorageObject struct {
	BackendName string
	ObjectKey   string
	SizeBytes   int64
	Checksum    string
	VerifiedAt  time.Time
}

type CommitVerifiedOffloadInput struct {
	JobID      int64
	SegmentID  int64
	LeaseOwner string
	LeaseToken string
	Remote     VerifiedStorageObject
}

type RetentionTransitionCandidate struct {
	SegmentID    int64
	RelativePath string
}

const defaultRetentionBatch = 256
const liveTailRetentionKeepSegments = 20

func (s *Store) QueryStorageObjectsBySegment(ctx context.Context, segmentID int64) ([]StorageObjectRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if segmentID <= 0 {
		return nil, fmt.Errorf("archiveindex: invalid segment_id")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, segment_id, backend_name, object_key, state, size_bytes, checksum, created_at, last_verified_at
		   FROM storage_objects
		  WHERE segment_id = ?
		  ORDER BY id ASC`,
		segmentID,
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: query storage objects: %w", err)
	}
	defer rows.Close()

	out := make([]StorageObjectRecord, 0)
	for rows.Next() {
		var (
			record         StorageObjectRecord
			checksum       sql.NullString
			createdAt      int64
			lastVerifiedAt sql.NullInt64
		)
		if err := rows.Scan(
			&record.ID,
			&record.SegmentID,
			&record.BackendName,
			&record.ObjectKey,
			&record.State,
			&record.SizeBytes,
			&checksum,
			&createdAt,
			&lastVerifiedAt,
		); err != nil {
			return nil, fmt.Errorf("archiveindex: scan storage objects: %w", err)
		}
		record.CreatedAt = time.Unix(createdAt, 0).UTC()
		record.Checksum = strings.TrimSpace(checksum.String)
		if lastVerifiedAt.Valid {
			v := time.UnixMilli(lastVerifiedAt.Int64).UTC()
			record.LastVerifiedAt = &v
		}
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archiveindex: iterate storage objects: %w", err)
	}
	return out, nil
}

func (s *Store) InsertOffloadJob(ctx context.Context, in OffloadJobInsert) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if in.SegmentID <= 0 {
		return 0, fmt.Errorf("archiveindex: invalid segment_id")
	}
	targetBackend := strings.TrimSpace(in.TargetBackend)
	if targetBackend == "" {
		return 0, fmt.Errorf("archiveindex: empty target_backend")
	}
	state := strings.TrimSpace(in.State)
	if state == "" {
		state = offloadJobStatePending
	}
	state = normalizeOffloadJobState(state)
	if in.Attempts < 0 {
		return 0, fmt.Errorf("archiveindex: invalid attempts")
	}
	var nextRetryAt any
	if in.NextRetryAt != nil {
		nextRetryAt = in.NextRetryAt.UTC().UnixMilli()
	}
	updatedAt := time.Now().UTC().Unix()

	res, err := s.db.ExecContext(
		ctx,
		`INSERT INTO offload_jobs(segment_id, target_backend, state, attempts, last_error, next_retry_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?)`,
		in.SegmentID,
		targetBackend,
		state,
		in.Attempts,
		strings.TrimSpace(in.LastError),
		nextRetryAt,
		updatedAt,
	)
	if err != nil {
		return 0, fmt.Errorf("archiveindex: insert offload job: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("archiveindex: offload job last insert id: %w", err)
	}
	return id, nil
}

func (s *Store) EnsurePendingOffloadJob(ctx context.Context, segmentID int64, targetBackend string) (bool, error) {
	if s == nil || s.db == nil {
		return false, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if segmentID <= 0 {
		return false, fmt.Errorf("archiveindex: invalid segment_id")
	}
	targetBackend = strings.TrimSpace(targetBackend)
	if targetBackend == "" {
		return false, fmt.Errorf("archiveindex: empty target_backend")
	}

	res, err := s.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO offload_jobs(segment_id, target_backend, state, attempts, last_error, next_retry_at, updated_at)
		 VALUES(?, ?, ?, 0, '', NULL, ?)`,
		segmentID,
		targetBackend,
		offloadJobStatePending,
		time.Now().UTC().Unix(),
	)
	if err != nil {
		return false, fmt.Errorf("archiveindex: ensure pending offload job insert: %w", err)
	}

	affected, err := res.RowsAffected()
	if err == nil && affected > 0 {
		return true, nil
	}

	var existingID int64
	err = s.db.QueryRowContext(
		ctx,
		`SELECT id
		   FROM offload_jobs
		  WHERE segment_id = ? AND target_backend = ?
		  ORDER BY id ASC
		  LIMIT 1`,
		segmentID,
		targetBackend,
	).Scan(&existingID)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, fmt.Errorf("archiveindex: ensure pending offload job lookup: row missing after insert-or-ignore")
		}
		return false, fmt.Errorf("archiveindex: ensure pending offload job lookup: %w", err)
	}

	return false, nil
}

func (s *Store) ListPendingOffloadJobs(ctx context.Context, now time.Time, limit int) ([]OffloadJobRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if limit <= 0 {
		limit = defaultCleanupBatch
	}

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, segment_id, target_backend, state, attempts, last_error, created_at, updated_at, next_retry_at, lease_owner, lease_token, lease_expires_at
		   FROM offload_jobs
		  WHERE (
		          (state = ? AND (next_retry_at IS NULL OR next_retry_at <= ?))
		          OR (state IN (?, ?) AND next_retry_at IS NOT NULL AND next_retry_at <= ?)
		          OR (state = ? AND lease_expires_at IS NOT NULL AND lease_expires_at <= ?)
		        )
		  ORDER BY CASE WHEN next_retry_at IS NULL THEN 0 ELSE 1 END ASC, next_retry_at ASC, id ASC
		  LIMIT ?`,
		offloadJobStatePending,
		now.UnixMilli(),
		offloadJobStateRetryWait,
		offloadJobStateDegraded,
		now.UnixMilli(),
		offloadJobStateInProgress,
		now.UnixMilli(),
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: list pending offload jobs: %w", err)
	}
	defer rows.Close()

	out := make([]OffloadJobRecord, 0)
	for rows.Next() {
		var (
			record      OffloadJobRecord
			lastError   sql.NullString
			createdAt   int64
			updatedAt   sql.NullInt64
			nextRetryAt sql.NullInt64
			leaseOwner  sql.NullString
			leaseToken  sql.NullString
			leaseExpiry sql.NullInt64
		)
		if err := rows.Scan(
			&record.ID,
			&record.SegmentID,
			&record.TargetBackend,
			&record.State,
			&record.Attempts,
			&lastError,
			&createdAt,
			&updatedAt,
			&nextRetryAt,
			&leaseOwner,
			&leaseToken,
			&leaseExpiry,
		); err != nil {
			return nil, fmt.Errorf("archiveindex: scan pending offload jobs: %w", err)
		}
		record.CreatedAt = time.Unix(createdAt, 0).UTC()
		if updatedAt.Valid {
			record.UpdatedAt = time.Unix(updatedAt.Int64, 0).UTC()
		}
		record.LastError = strings.TrimSpace(lastError.String)
		if nextRetryAt.Valid {
			v := time.UnixMilli(nextRetryAt.Int64).UTC()
			record.NextRetryAt = &v
		}
		record.LeaseOwner = strings.TrimSpace(leaseOwner.String)
		record.LeaseToken = strings.TrimSpace(leaseToken.String)
		if leaseExpiry.Valid {
			v := time.UnixMilli(leaseExpiry.Int64).UTC()
			record.LeaseExpiresAt = &v
		}
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archiveindex: iterate pending offload jobs: %w", err)
	}
	return out, nil
}

func (s *Store) ListOffloadJobsBySegment(ctx context.Context, segmentID int64) ([]OffloadJobRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if segmentID <= 0 {
		return nil, fmt.Errorf("archiveindex: invalid segment_id")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, segment_id, target_backend, state, attempts, last_error, created_at, updated_at, next_retry_at, lease_owner, lease_token, lease_expires_at
		   FROM offload_jobs
		  WHERE segment_id = ?
		  ORDER BY id ASC`,
		segmentID,
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: list offload jobs by segment: %w", err)
	}
	defer rows.Close()

	out := make([]OffloadJobRecord, 0)
	for rows.Next() {
		var (
			record      OffloadJobRecord
			lastError   sql.NullString
			createdAt   int64
			updatedAt   sql.NullInt64
			nextRetryAt sql.NullInt64
			leaseOwner  sql.NullString
			leaseToken  sql.NullString
			leaseExpiry sql.NullInt64
		)
		if err := rows.Scan(
			&record.ID,
			&record.SegmentID,
			&record.TargetBackend,
			&record.State,
			&record.Attempts,
			&lastError,
			&createdAt,
			&updatedAt,
			&nextRetryAt,
			&leaseOwner,
			&leaseToken,
			&leaseExpiry,
		); err != nil {
			return nil, fmt.Errorf("archiveindex: scan offload jobs by segment: %w", err)
		}
		record.CreatedAt = time.Unix(createdAt, 0).UTC()
		if updatedAt.Valid {
			record.UpdatedAt = time.Unix(updatedAt.Int64, 0).UTC()
		}
		record.LastError = strings.TrimSpace(lastError.String)
		if nextRetryAt.Valid {
			v := time.UnixMilli(nextRetryAt.Int64).UTC()
			record.NextRetryAt = &v
		}
		record.LeaseOwner = strings.TrimSpace(leaseOwner.String)
		record.LeaseToken = strings.TrimSpace(leaseToken.String)
		if leaseExpiry.Valid {
			v := time.UnixMilli(leaseExpiry.Int64).UTC()
			record.LeaseExpiresAt = &v
		}
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archiveindex: iterate offload jobs by segment: %w", err)
	}
	return out, nil
}

func (s *Store) ListOffloadStatusByBackend(ctx context.Context, now time.Time) ([]OffloadBackendStatus, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT target_backend,
		        SUM(CASE WHEN state = ? THEN 1 ELSE 0 END) AS pending_backlog,
		        SUM(CASE WHEN state = ? THEN 1 ELSE 0 END) AS retry_wait_backlog,
		        SUM(CASE WHEN state = ? THEN 1 ELSE 0 END) AS degraded_backlog,
		        SUM(CASE WHEN state IN (?, ?)
		                  AND next_retry_at IS NOT NULL
		                  AND next_retry_at <= ?
		                 THEN 1 ELSE 0 END) AS retry_due,
		        SUM(CASE WHEN state IN (?, ?, ?)
		                  AND TRIM(COALESCE(last_error, '')) <> ''
		                 THEN 1 ELSE 0 END) AS error_rows
		   FROM offload_jobs
		  WHERE TRIM(COALESCE(target_backend, '')) <> ''
		  GROUP BY target_backend
		  ORDER BY target_backend ASC`,
		offloadJobStatePending,
		offloadJobStateRetryWait,
		offloadJobStateDegraded,
		offloadJobStateRetryWait,
		offloadJobStateDegraded,
		now.UnixMilli(),
		offloadJobStatePending,
		offloadJobStateRetryWait,
		offloadJobStateDegraded,
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: list offload status by backend: %w", err)
	}
	defer rows.Close()

	out := make([]OffloadBackendStatus, 0)
	for rows.Next() {
		var row OffloadBackendStatus
		if err := rows.Scan(
			&row.BackendName,
			&row.PendingBacklog,
			&row.RetryWaitBacklog,
			&row.DegradedBacklog,
			&row.RetryDue,
			&row.ErrorRows,
		); err != nil {
			return nil, fmt.Errorf("archiveindex: scan offload status by backend: %w", err)
		}
		row.BackendName = strings.TrimSpace(row.BackendName)
		if row.BackendName == "" {
			continue
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archiveindex: iterate offload status by backend: %w", err)
	}
	return out, nil
}

func (s *Store) ClaimDueOffloadJobs(ctx context.Context, now time.Time, limit int, leaseOwner string, leaseTTL time.Duration) ([]OffloadJobRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if limit <= 0 {
		limit = defaultCleanupBatch
	}
	leaseOwner = strings.TrimSpace(leaseOwner)
	if leaseOwner == "" {
		return nil, fmt.Errorf("archiveindex: empty lease owner")
	}
	if leaseTTL <= 0 {
		return nil, fmt.Errorf("archiveindex: lease ttl must be positive")
	}
	leaseExpiresAt := now.Add(leaseTTL).UTC()

	rows, err := s.db.QueryContext(
		ctx,
		`WITH due AS (
			SELECT id
			  FROM offload_jobs
			 WHERE (
			         (state = ? AND (next_retry_at IS NULL OR next_retry_at <= ?))
			         OR (state IN (?, ?) AND next_retry_at IS NOT NULL AND next_retry_at <= ?)
			         OR (state = ? AND (lease_expires_at IS NULL OR lease_expires_at <= ?))
			       )
			   AND (lease_expires_at IS NULL OR lease_expires_at <= ?)
			 ORDER BY CASE WHEN next_retry_at IS NULL THEN 0 ELSE 1 END ASC, next_retry_at ASC, id ASC
			 LIMIT ?
		)
		UPDATE offload_jobs
		   SET state = ?,
		       lease_owner = ?,
		       lease_token = lower(hex(randomblob(16))),
		       lease_expires_at = ?,
		       updated_at = ?
		 WHERE id IN (SELECT id FROM due)
		RETURNING id, segment_id, target_backend, state, attempts, last_error, created_at, updated_at, next_retry_at, lease_owner, lease_token, lease_expires_at`,
		offloadJobStatePending,
		now.UnixMilli(),
		offloadJobStateRetryWait,
		offloadJobStateDegraded,
		now.UnixMilli(),
		offloadJobStateInProgress,
		now.UnixMilli(),
		now.UnixMilli(),
		limit,
		offloadJobStateInProgress,
		leaseOwner,
		leaseExpiresAt.UnixMilli(),
		now.Unix(),
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: claim due offload jobs: %w", err)
	}
	defer rows.Close()

	out := make([]OffloadJobRecord, 0)
	for rows.Next() {
		var (
			record      OffloadJobRecord
			lastError   sql.NullString
			createdAt   int64
			updatedAt   sql.NullInt64
			nextRetryAt sql.NullInt64
			rowLease    sql.NullString
			rowToken    sql.NullString
			rowExpiry   sql.NullInt64
		)
		if err := rows.Scan(
			&record.ID,
			&record.SegmentID,
			&record.TargetBackend,
			&record.State,
			&record.Attempts,
			&lastError,
			&createdAt,
			&updatedAt,
			&nextRetryAt,
			&rowLease,
			&rowToken,
			&rowExpiry,
		); err != nil {
			return nil, fmt.Errorf("archiveindex: scan claimed offload jobs: %w", err)
		}
		record.CreatedAt = time.Unix(createdAt, 0).UTC()
		if updatedAt.Valid {
			record.UpdatedAt = time.Unix(updatedAt.Int64, 0).UTC()
		}
		record.LastError = strings.TrimSpace(lastError.String)
		if nextRetryAt.Valid {
			v := time.UnixMilli(nextRetryAt.Int64).UTC()
			record.NextRetryAt = &v
		}
		record.LeaseOwner = strings.TrimSpace(rowLease.String)
		record.LeaseToken = strings.TrimSpace(rowToken.String)
		if rowExpiry.Valid {
			v := time.UnixMilli(rowExpiry.Int64).UTC()
			record.LeaseExpiresAt = &v
		}
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archiveindex: iterate claimed offload jobs: %w", err)
	}
	sort.Slice(out, func(i, j int) bool {
		left := out[i]
		right := out[j]
		if left.NextRetryAt == nil && right.NextRetryAt != nil {
			return true
		}
		if left.NextRetryAt != nil && right.NextRetryAt == nil {
			return false
		}
		if left.NextRetryAt != nil && right.NextRetryAt != nil {
			if !left.NextRetryAt.Equal(*right.NextRetryAt) {
				return left.NextRetryAt.Before(*right.NextRetryAt)
			}
		}
		return left.ID < right.ID
	})
	return out, nil
}

func (s *Store) RenewOffloadJobLeaseOwned(ctx context.Context, jobID int64, leaseOwner string, leaseToken string, now time.Time, leaseTTL time.Duration) (time.Time, error) {
	if s == nil || s.db == nil {
		return time.Time{}, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if jobID <= 0 {
		return time.Time{}, fmt.Errorf("archiveindex: invalid offload job id")
	}
	leaseOwner = strings.TrimSpace(leaseOwner)
	leaseToken = strings.TrimSpace(leaseToken)
	if leaseOwner == "" || leaseToken == "" {
		return time.Time{}, fmt.Errorf("archiveindex: renew offload lease requires lease_owner and lease_token")
	}
	if leaseTTL <= 0 {
		return time.Time{}, fmt.Errorf("archiveindex: lease ttl must be positive")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	leaseExpiresAt := now.Add(leaseTTL).UTC()

	res, err := s.db.ExecContext(
		ctx,
		`UPDATE offload_jobs
		    SET lease_expires_at = ?,
		        updated_at = ?
		  WHERE id = ?
		    AND state = ?
		    AND lease_owner = ?
		    AND lease_token = ?`,
		leaseExpiresAt.UnixMilli(),
		now.Unix(),
		jobID,
		offloadJobStateInProgress,
		leaseOwner,
		leaseToken,
	)
	if err != nil {
		return time.Time{}, fmt.Errorf("archiveindex: renew offload job lease: %w", err)
	}
	if rows, rowsErr := res.RowsAffected(); rowsErr == nil && rows == 0 {
		return time.Time{}, fmt.Errorf("%w: renew offload lease for job %d", ErrOffloadJobLeaseStale, jobID)
	}
	return leaseExpiresAt, nil
}

func (s *Store) MarkOffloadJobCompleted(ctx context.Context, jobID int64) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("archiveindex: store is nil")
	}
	if jobID <= 0 {
		return fmt.Errorf("archiveindex: invalid offload job id")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	res, err := s.db.ExecContext(
		ctx,
		`UPDATE offload_jobs
		    SET state = ?,
		        last_error = '',
		        next_retry_at = NULL,
		        lease_owner = NULL,
		        lease_token = NULL,
		        lease_expires_at = NULL,
		        updated_at = ?
		  WHERE id = ?`,
		offloadJobStateCompleted,
		time.Now().UTC().Unix(),
		jobID,
	)
	if err != nil {
		return fmt.Errorf("archiveindex: mark offload job completed: %w", err)
	}
	rows, err := res.RowsAffected()
	if err == nil && rows == 0 {
		return fmt.Errorf("archiveindex: mark offload job completed: job %d not found", jobID)
	}
	return nil
}

func (s *Store) CommitVerifiedOffload(ctx context.Context, in CommitVerifiedOffloadInput) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("archiveindex: store is nil")
	}
	if in.JobID <= 0 {
		return fmt.Errorf("archiveindex: invalid offload job id")
	}
	if in.SegmentID <= 0 {
		return fmt.Errorf("archiveindex: invalid segment id")
	}
	leaseOwner := strings.TrimSpace(in.LeaseOwner)
	leaseToken := strings.TrimSpace(in.LeaseToken)
	if (leaseOwner == "") != (leaseToken == "") {
		return fmt.Errorf("archiveindex: commit verified offload lease_owner and lease_token must be provided together")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	backendName := strings.TrimSpace(in.Remote.BackendName)
	if backendName == "" {
		return fmt.Errorf("archiveindex: empty remote backend_name")
	}
	objectKey := normalizeRelativePath(in.Remote.ObjectKey)
	if objectKey == "" {
		return fmt.Errorf("archiveindex: empty remote object_key")
	}
	if in.Remote.SizeBytes < 0 {
		return fmt.Errorf("archiveindex: invalid remote size_bytes")
	}
	checksum := strings.TrimSpace(in.Remote.Checksum)
	verifiedAt := in.Remote.VerifiedAt
	if verifiedAt.IsZero() {
		verifiedAt = time.Now().UTC()
	} else {
		verifiedAt = verifiedAt.UTC()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("archiveindex: begin verified offload tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO storage_objects(segment_id, backend_name, object_key, state, size_bytes, checksum, last_verified_at)
		 VALUES(?, ?, ?, ?, ?, NULLIF(?, ''), ?)
		 ON CONFLICT(segment_id, backend_name, object_key) DO UPDATE SET
		   state = excluded.state,
		   size_bytes = excluded.size_bytes,
		   checksum = excluded.checksum,
		   last_verified_at = excluded.last_verified_at`,
		in.SegmentID,
		backendName,
		objectKey,
		storageObjectActive,
		in.Remote.SizeBytes,
		checksum,
		verifiedAt.UnixMilli(),
	)
	if err != nil {
		return fmt.Errorf("archiveindex: upsert verified remote storage object: %w", err)
	}

	segmentRes, err := tx.ExecContext(
		ctx,
		`UPDATE segments
		    SET storage_state = ?
		  WHERE id = ?`,
		storageStateHybrid,
		in.SegmentID,
	)
	if err != nil {
		return fmt.Errorf("archiveindex: update segment storage state to hybrid: %w", err)
	}
	if rows, rowsErr := segmentRes.RowsAffected(); rowsErr == nil && rows == 0 {
		return fmt.Errorf("archiveindex: update segment storage state: segment %d not found", in.SegmentID)
	}

	var jobRes sql.Result
	if leaseOwner != "" && leaseToken != "" {
		jobRes, err = tx.ExecContext(
			ctx,
			`UPDATE offload_jobs
			    SET state = ?,
			        last_error = '',
			        next_retry_at = NULL,
			        lease_owner = NULL,
			        lease_token = NULL,
			        lease_expires_at = NULL,
			        updated_at = ?
			  WHERE id = ? AND segment_id = ? AND target_backend = ? AND state = ? AND lease_owner = ? AND lease_token = ?`,
			offloadJobStateCompleted,
			verifiedAt.Unix(),
			in.JobID,
			in.SegmentID,
			backendName,
			offloadJobStateInProgress,
			leaseOwner,
			leaseToken,
		)
	} else {
		jobRes, err = tx.ExecContext(
			ctx,
			`UPDATE offload_jobs
			    SET state = ?,
			        last_error = '',
			        next_retry_at = NULL,
			        lease_owner = NULL,
			        lease_token = NULL,
			        lease_expires_at = NULL,
			        updated_at = ?
			  WHERE id = ?
			    AND segment_id = ?
			    AND target_backend = ?
			    AND state IN (?, ?, ?, ?)`,
			offloadJobStateCompleted,
			verifiedAt.Unix(),
			in.JobID,
			in.SegmentID,
			backendName,
			offloadJobStatePending,
			offloadJobStateInProgress,
			offloadJobStateRetryWait,
			offloadJobStateDegraded,
		)
	}
	if err != nil {
		return fmt.Errorf("archiveindex: mark verified offload job completed: %w", err)
	}
	if rows, rowsErr := jobRes.RowsAffected(); rowsErr == nil && rows == 0 {
		if leaseOwner != "" && leaseToken != "" {
			return fmt.Errorf("%w: commit verified offload job %d segment %d backend %q", ErrOffloadJobLeaseStale, in.JobID, in.SegmentID, backendName)
		}
		return fmt.Errorf("archiveindex: mark verified offload job completed: job %d not found for segment %d backend %q", in.JobID, in.SegmentID, backendName)
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("archiveindex: commit verified offload tx: %w", err)
	}
	committed = true
	return nil
}

func (s *Store) ListRetentionTransitionCandidates(ctx context.Context, verifiedBefore time.Time, limit int) ([]RetentionTransitionCandidate, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if verifiedBefore.IsZero() {
		verifiedBefore = time.Now().UTC()
	} else {
		verifiedBefore = verifiedBefore.UTC()
	}
	if limit <= 0 {
		limit = defaultRetentionBatch
	}

	rows, err := s.db.QueryContext(
		ctx,
		`WITH live_tail AS (
		     SELECT id
		       FROM segments
		      ORDER BY end_time DESC, id DESC
		      LIMIT ?
		 )
		 SELECT s.id, s.relative_path
		   FROM segments s
		  WHERE s.storage_state = ?
		    AND s.id NOT IN (SELECT id FROM live_tail)
		    AND EXISTS (
		        SELECT 1
		          FROM storage_objects so
		         WHERE so.segment_id = s.id
		           AND so.backend_name <> ?
		           AND so.state = ?
		           AND so.last_verified_at IS NOT NULL
		           AND so.last_verified_at <= ?
		    )
		  ORDER BY s.end_time ASC, s.id ASC
		  LIMIT ?`,
		liveTailRetentionKeepSegments,
		storageStateHybrid,
		LocalBackendName,
		storageObjectActive,
		verifiedBefore.UnixMilli(),
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: list retention transition candidates: %w", err)
	}
	defer rows.Close()

	out := make([]RetentionTransitionCandidate, 0)
	for rows.Next() {
		var candidate RetentionTransitionCandidate
		if err := rows.Scan(&candidate.SegmentID, &candidate.RelativePath); err != nil {
			return nil, fmt.Errorf("archiveindex: scan retention transition candidate: %w", err)
		}
		out = append(out, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archiveindex: iterate retention transition candidates: %w", err)
	}
	return out, nil
}

func (s *Store) CompleteRetentionTransition(ctx context.Context, segmentID int64) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("archiveindex: store is nil")
	}
	if segmentID <= 0 {
		return fmt.Errorf("archiveindex: invalid segment id")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("archiveindex: begin retention transition tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var segmentState string
	if err = tx.QueryRowContext(
		ctx,
		`SELECT storage_state
		   FROM segments
		  WHERE id = ?
		  LIMIT 1`,
		segmentID,
	).Scan(&segmentState); err != nil {
		if err == sql.ErrNoRows {
			return fmt.Errorf("archiveindex: retention transition: segment %d not found", segmentID)
		}
		return fmt.Errorf("archiveindex: retention transition: load segment state: %w", err)
	}
	if strings.TrimSpace(segmentState) != storageStateHybrid {
		return fmt.Errorf("archiveindex: retention transition: segment %d storage_state is %q, want %q", segmentID, strings.TrimSpace(segmentState), storageStateHybrid)
	}

	var verifiedRemoteCount int
	if err = tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*)
		   FROM storage_objects
		  WHERE segment_id = ?
		    AND backend_name <> ?
		    AND state = ?
		    AND last_verified_at IS NOT NULL`,
		segmentID,
		LocalBackendName,
		storageObjectActive,
	).Scan(&verifiedRemoteCount); err != nil {
		return fmt.Errorf("archiveindex: retention transition: verify remote object presence: %w", err)
	}
	if verifiedRemoteCount == 0 {
		return fmt.Errorf("archiveindex: retention transition: segment %d has no verified remote object", segmentID)
	}

	if _, err = tx.ExecContext(
		ctx,
		`DELETE FROM storage_objects
		  WHERE segment_id = ? AND backend_name = ?`,
		segmentID,
		LocalBackendName,
	); err != nil {
		return fmt.Errorf("archiveindex: retention transition: delete local storage object metadata: %w", err)
	}

	updateRes, err := tx.ExecContext(
		ctx,
		`UPDATE segments
		    SET storage_state = ?
		  WHERE id = ?`,
		storageStateRemote,
		segmentID,
	)
	if err != nil {
		return fmt.Errorf("archiveindex: retention transition: update segment storage state: %w", err)
	}
	if rows, rowsErr := updateRes.RowsAffected(); rowsErr == nil && rows == 0 {
		return fmt.Errorf("archiveindex: retention transition: segment %d not found", segmentID)
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("archiveindex: commit retention transition tx: %w", err)
	}
	committed = true
	return nil
}

func (s *Store) FinalizeExpiredSegmentMetadata(ctx context.Context, segmentID int64) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("archiveindex: store is nil")
	}
	if segmentID <= 0 {
		return fmt.Errorf("archiveindex: invalid segment id")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("archiveindex: begin finalize expired segment metadata tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err = tx.ExecContext(
		ctx,
		`DELETE FROM storage_objects
		  WHERE segment_id = ?`,
		segmentID,
	); err != nil {
		return fmt.Errorf("archiveindex: finalize expired segment metadata delete storage objects: %w", err)
	}

	if _, err = tx.ExecContext(
		ctx,
		`DELETE FROM offload_jobs
		  WHERE segment_id = ?`,
		segmentID,
	); err != nil {
		return fmt.Errorf("archiveindex: finalize expired segment metadata delete offload jobs: %w", err)
	}

	if _, err = tx.ExecContext(
		ctx,
		`DELETE FROM segments
		  WHERE id = ?`,
		segmentID,
	); err != nil {
		return fmt.Errorf("archiveindex: finalize expired segment metadata delete segment: %w", err)
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("archiveindex: commit finalize expired segment metadata tx: %w", err)
	}
	committed = true
	return nil
}

func (s *Store) MarkOffloadJobFailure(ctx context.Context, jobID int64, lastError string) error {
	_, err := s.MarkOffloadJobRetry(ctx, jobID, lastError, true, time.Now().UTC())
	return err
}

func (s *Store) MarkOffloadJobRetry(ctx context.Context, jobID int64, lastError string, retryable bool, now time.Time) (OffloadJobRetryResult, error) {
	return s.MarkOffloadJobRetryOwned(ctx, jobID, "", "", lastError, retryable, now)
}

func (s *Store) MarkOffloadJobRetryOwned(ctx context.Context, jobID int64, leaseOwner string, leaseToken string, lastError string, retryable bool, now time.Time) (OffloadJobRetryResult, error) {
	var result OffloadJobRetryResult

	if s == nil || s.db == nil {
		return result, fmt.Errorf("archiveindex: store is nil")
	}
	if jobID <= 0 {
		return result, fmt.Errorf("archiveindex: invalid offload job id")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	leaseOwner = strings.TrimSpace(leaseOwner)
	leaseToken = strings.TrimSpace(leaseToken)
	if (leaseOwner == "") != (leaseToken == "") {
		return result, fmt.Errorf("archiveindex: mark offload job retry lease_owner and lease_token must be provided together")
	}
	errorText := strings.TrimSpace(lastError)
	if errorText == "" {
		errorText = "offload job failed"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("archiveindex: begin offload retry tx: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var attempts int
	if leaseOwner != "" && leaseToken != "" {
		err = tx.QueryRowContext(
			ctx,
			`SELECT attempts
			   FROM offload_jobs
			  WHERE id = ? AND state = ? AND lease_owner = ? AND lease_token = ?`,
			jobID,
			offloadJobStateInProgress,
			leaseOwner,
			leaseToken,
		).Scan(&attempts)
	} else {
		err = tx.QueryRowContext(
			ctx,
			`SELECT attempts
			   FROM offload_jobs
			  WHERE id = ?`,
			jobID,
		).Scan(&attempts)
	}
	if err != nil {
		if err == sql.ErrNoRows {
			if leaseOwner != "" && leaseToken != "" {
				var exists int
				existsErr := tx.QueryRowContext(ctx, `SELECT 1 FROM offload_jobs WHERE id = ?`, jobID).Scan(&exists)
				if existsErr == nil {
					return result, fmt.Errorf("%w: mark offload job retry %d", ErrOffloadJobLeaseStale, jobID)
				}
				if existsErr != nil && existsErr != sql.ErrNoRows {
					return result, fmt.Errorf("archiveindex: mark offload job retry lease check: %w", existsErr)
				}
			}
			return result, fmt.Errorf("archiveindex: mark offload job retry: job %d not found", jobID)
		}
		return result, fmt.Errorf("archiveindex: mark offload job retry load attempts: %w", err)
	}

	nextAttempts := attempts + 1
	nextRetryAt := now.Add(computeOffloadRetryDelay(nextAttempts, jobID)).UTC()
	nextState := offloadJobStateRetryWait
	if !retryable || nextAttempts >= offloadDegradedAttempt {
		nextState = offloadJobStateDegraded
	}

	var res sql.Result
	if leaseOwner != "" && leaseToken != "" {
		res, err = tx.ExecContext(
			ctx,
			`UPDATE offload_jobs
			    SET state = ?,
			        attempts = ?,
			        last_error = ?,
			        next_retry_at = ?,
			        lease_owner = NULL,
			        lease_token = NULL,
			        lease_expires_at = NULL,
			        updated_at = ?
			  WHERE id = ? AND state = ? AND lease_owner = ? AND lease_token = ?`,
			nextState,
			nextAttempts,
			errorText,
			nextRetryAt.UnixMilli(),
			now.Unix(),
			jobID,
			offloadJobStateInProgress,
			leaseOwner,
			leaseToken,
		)
	} else {
		res, err = tx.ExecContext(
			ctx,
			`UPDATE offload_jobs
			    SET state = ?,
			        attempts = ?,
			        last_error = ?,
			        next_retry_at = ?,
			        lease_owner = NULL,
			        lease_token = NULL,
			        lease_expires_at = NULL,
			        updated_at = ?
			  WHERE id = ?`,
			nextState,
			nextAttempts,
			errorText,
			nextRetryAt.UnixMilli(),
			now.Unix(),
			jobID,
		)
	}
	if err != nil {
		return result, fmt.Errorf("archiveindex: mark offload job retry update: %w", err)
	}
	rows, err := res.RowsAffected()
	if err == nil && rows == 0 {
		if leaseOwner != "" && leaseToken != "" {
			return result, fmt.Errorf("%w: mark offload job retry %d", ErrOffloadJobLeaseStale, jobID)
		}
		return result, fmt.Errorf("archiveindex: mark offload job retry: job %d not found", jobID)
	}
	if err = tx.Commit(); err != nil {
		return result, fmt.Errorf("archiveindex: mark offload job retry commit: %w", err)
	}

	result.State = nextState
	result.Attempts = nextAttempts
	result.LastError = errorText
	result.NextRetryAt = nextRetryAt
	return result, nil
}

func computeOffloadRetryDelay(attempt int, jobID int64) time.Duration {
	delay := computeOffloadRetryBaseDelay(attempt)
	return applyOffloadRetryJitter(delay, attempt, jobID)
}

func computeOffloadRetryBaseDelay(attempt int) time.Duration {
	if attempt <= 1 {
		return offloadRetryBaseDelay
	}
	delay := offloadRetryBaseDelay
	for i := 1; i < attempt; i++ {
		if delay >= offloadRetryMaxDelay {
			return offloadRetryMaxDelay
		}
		delay *= 2
		if delay > offloadRetryMaxDelay {
			return offloadRetryMaxDelay
		}
	}
	return delay
}

func applyOffloadRetryJitter(delay time.Duration, attempt int, jobID int64) time.Duration {
	if delay <= 0 {
		return delay
	}
	window := delay / offloadRetryJitterSpan
	if window <= 0 {
		return delay
	}

	seed := uint64(jobID)
	seed ^= uint64(attempt) * 0x9e3779b97f4a7c15
	seed ^= seed >> 33
	seed *= 0xff51afd7ed558ccd
	seed ^= seed >> 33

	spread := uint64(int64(window)*2 + 1)
	offset := int64(seed%spread) - int64(window)
	jittered := delay + time.Duration(offset)
	if jittered < offloadRetryBaseDelay {
		return offloadRetryBaseDelay
	}
	if jittered > offloadRetryMaxDelay {
		return offloadRetryMaxDelay
	}
	return jittered
}

func normalizeOffloadJobState(state string) string {
	state = strings.TrimSpace(strings.ToLower(state))
	switch state {
	case "", offloadJobStatePending:
		return offloadJobStatePending
	case offloadJobStateInProgress:
		return offloadJobStateInProgress
	case offloadJobStateRetryWait:
		return offloadJobStateRetryWait
	case offloadJobStateDegraded:
		return offloadJobStateDegraded
	case offloadJobStateCompleted, offloadJobStateDone:
		return offloadJobStateCompleted
	default:
		return state
	}
}

func (s *Store) InsertArchiveMarker(ctx context.Context, in ArchiveMarkerInsert) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	start := in.StartTime.UTC()
	end := in.EndTime.UTC()
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return 0, fmt.Errorf("archiveindex: invalid marker time range")
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return 0, fmt.Errorf("archiveindex: empty marker reason")
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = inferArchiveMarkerKind(reason)
	}
	switch kind {
	case ArchiveMarkerKindLoss, ArchiveMarkerKindOrphanRemote, ArchiveMarkerKindGap, ArchiveMarkerKindDiscontinuity:
	default:
		return 0, fmt.Errorf("archiveindex: invalid marker kind")
	}

	var segmentID any
	if in.SegmentID != nil {
		if *in.SegmentID <= 0 {
			return 0, fmt.Errorf("archiveindex: invalid marker segment_id")
		}
		segmentID = *in.SegmentID
	}

	res, err := s.db.ExecContext(
		ctx,
		`INSERT INTO archive_markers(segment_id, start_time, end_time, kind, reason)
		 VALUES(?, ?, ?, ?, ?)`,
		segmentID,
		start.UnixMilli(),
		end.UnixMilli(),
		kind,
		reason,
	)
	if err != nil {
		return 0, fmt.Errorf("archiveindex: insert archive marker: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("archiveindex: archive marker last insert id: %w", err)
	}
	return id, nil
}

func (s *Store) CountArchiveMarkersBySegmentReasonPrefix(ctx context.Context, segmentID int64, reasonPrefix string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("archiveindex: store is nil")
	}
	if segmentID <= 0 {
		return 0, fmt.Errorf("archiveindex: invalid segment_id")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	reasonPrefix = strings.TrimSpace(reasonPrefix)
	if reasonPrefix == "" {
		return 0, fmt.Errorf("archiveindex: empty marker reason prefix")
	}

	likePrefix := escapeSQLLikePrefix(reasonPrefix)
	var count int
	if err := s.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*)
		   FROM archive_markers
		  WHERE segment_id = ?
		    AND reason LIKE ? ESCAPE '\'`,
		segmentID,
		likePrefix,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("archiveindex: count archive markers by segment reason prefix: %w", err)
	}
	return count, nil
}

func (s *Store) QueryArchiveMarkersOverlap(ctx context.Context, start, end time.Time) ([]ArchiveMarkerRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("archiveindex: store is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	start = start.UTC()
	end = end.UTC()
	if !end.After(start) {
		return nil, fmt.Errorf("archiveindex: invalid marker query range")
	}

	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, segment_id, start_time, end_time, kind, reason, created_at
		   FROM archive_markers
		  WHERE start_time < ? AND end_time > ?
		  ORDER BY start_time ASC, id ASC`,
		end.UnixMilli(),
		start.UnixMilli(),
	)
	if err != nil {
		return nil, fmt.Errorf("archiveindex: query archive marker overlap: %w", err)
	}
	defer rows.Close()

	out := make([]ArchiveMarkerRecord, 0)
	for rows.Next() {
		var (
			record    ArchiveMarkerRecord
			segmentID sql.NullInt64
			startMS   int64
			endMS     int64
			createdAt int64
		)
		if err := rows.Scan(
			&record.ID,
			&segmentID,
			&startMS,
			&endMS,
			&record.Kind,
			&record.Reason,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("archiveindex: scan archive marker overlap: %w", err)
		}
		record.StartTime = time.UnixMilli(startMS).UTC()
		record.EndTime = time.UnixMilli(endMS).UTC()
		record.CreatedAt = time.Unix(createdAt, 0).UTC()
		if segmentID.Valid {
			v := segmentID.Int64
			record.SegmentID = &v
		}
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("archiveindex: iterate archive marker overlap: %w", err)
	}
	return out, nil
}

func escapeSQLLikePrefix(prefix string) string {
	escaped := strings.ReplaceAll(prefix, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `%`, `\%`)
	escaped = strings.ReplaceAll(escaped, `_`, `\_`)
	return escaped + `%`
}

func inferArchiveMarkerKind(reason string) string {
	reason = strings.TrimSpace(strings.ToLower(reason))
	switch {
	case strings.HasPrefix(reason, "cleanup.orphan_remote"):
		return ArchiveMarkerKindOrphanRemote
	case strings.HasPrefix(reason, "cleanup.remote-delete.retry"):
		return ArchiveMarkerKindLoss
	case strings.HasPrefix(reason, "discontinuity"):
		return ArchiveMarkerKindDiscontinuity
	default:
		return ArchiveMarkerKindGap
	}
}
