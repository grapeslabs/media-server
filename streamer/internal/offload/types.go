package offload

import (
	"context"
	"strings"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/config"
)

const (
	defaultWorkerCount     = 4
	defaultPendingBatch    = 128
	defaultEventQueueCap   = 256
	defaultSweepInterval   = 5 * time.Minute
	defaultSummaryInterval = 2 * time.Minute
	defaultBackendUploads  = 2
)

type SegmentEnqueuedEvent struct {
	StreamUID     string
	OutputDir     string
	SegmentID     int64
	TargetBackend string
}

type ArchiveIndexStore interface {
	ListPendingOffloadJobs(ctx context.Context, now time.Time, limit int) ([]archiveindex.OffloadJobRecord, error)
	ClaimDueOffloadJobs(ctx context.Context, now time.Time, limit int, leaseOwner string, leaseTTL time.Duration) ([]archiveindex.OffloadJobRecord, error)
	RenewOffloadJobLeaseOwned(ctx context.Context, jobID int64, leaseOwner string, leaseToken string, now time.Time, leaseTTL time.Duration) (time.Time, error)
	ListOffloadStatusByBackend(ctx context.Context, now time.Time) ([]archiveindex.OffloadBackendStatus, error)
	FindSegmentByID(ctx context.Context, segmentID int64) (*archiveindex.SegmentRecord, error)
	QueryStorageObjectsBySegment(ctx context.Context, segmentID int64) ([]archiveindex.StorageObjectRecord, error)
	CommitVerifiedOffload(ctx context.Context, in archiveindex.CommitVerifiedOffloadInput) error
	ListRetentionTransitionCandidates(ctx context.Context, verifiedBefore time.Time, limit int) ([]archiveindex.RetentionTransitionCandidate, error)
	CompleteRetentionTransition(ctx context.Context, segmentID int64) error
	MarkOffloadJobRetry(ctx context.Context, jobID int64, reason string, retryable bool, now time.Time) (archiveindex.OffloadJobRetryResult, error)
	MarkOffloadJobRetryOwned(ctx context.Context, jobID int64, leaseOwner string, leaseToken string, reason string, retryable bool, now time.Time) (archiveindex.OffloadJobRetryResult, error)
}

type DispatcherOptions struct {
	WorkerCount     int
	PendingLimit    int
	EventQueue      int
	SweepInterval   time.Duration
	SummaryInterval time.Duration

	AcquireStore       func(outputDir string) (ArchiveIndexStore, error)
	ReleaseStore       func(outputDir string) error
	Now                func() time.Time
	LeaseOwner         string
	LeaseTTL           time.Duration
	BackendConcurrency map[string]int
}

type streamRegistration struct {
	config config.StreamConfig
}

type streamScheduleState struct {
	queued  bool
	running bool
}

func streamKey(streamUID string, outputDir string) string {
	return strings.TrimSpace(streamUID) + "\n" + strings.TrimSpace(outputDir)
}

func workerCountFromStorageBackends(backends []config.StorageBackendConfig) int {
	total := 0
	for i := range backends {
		cfg := backends[i]
		if strings.TrimSpace(cfg.Name) == "" {
			continue
		}
		if cfg.MaxConcurrentUploads > 0 {
			total += cfg.MaxConcurrentUploads
			continue
		}
		total++
	}
	if total <= 0 {
		return defaultWorkerCount
	}
	if total > 32 {
		return 32
	}
	return total
}

func BackendConcurrencyFromStorageBackends(backends []config.StorageBackendConfig) map[string]int {
	limits := make(map[string]int, len(backends))
	for i := range backends {
		cfg := backends[i]
		name := strings.TrimSpace(cfg.Name)
		if name == "" {
			continue
		}
		limit := cfg.MaxConcurrentUploads
		if limit <= 0 {
			limit = defaultBackendUploads
		}
		limits[name] = limit
	}
	return limits
}
