package offload

import (
	"bytes"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
)

func TestDispatcherRetryableFailureSchedulesBackoff(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/13/segment_retryable_failure.ts")
	jobID := int64(701)
	segmentID := int64(801)
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            jobID,
				SegmentID:     segmentID,
				TargetBackend: "s3_primary",
				State:         "pending",
				Attempts:      2,
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			segmentID: {
				ID:           segmentID,
				RelativePath: relPath,
			},
		},
	}
	backend := &fakeWritableBackend{
		name: "s3_primary",
		putFn: func(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
			return archivestorage.ObjectStat{}, archivestorage.Retryable(errors.New("upstream timeout"))
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}
	now := time.Date(2026, 4, 8, 13, 10, 0, 0, time.UTC)

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount: 1,
		Now: func() time.Time {
			return now
		},
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStream(config.StreamConfig{
		StreamUID:             "retryable-stream",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "retryable-stream",
		OutputDir:     outputDir,
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.RetryCalls() == 1
	}, "retryable failure persistence")

	call, ok := store.LastRetryCall()
	if !ok {
		t.Fatal("expected retry call record")
	}
	if call.JobID != jobID {
		t.Fatalf("retry job id = %d, want %d", call.JobID, jobID)
	}
	if !call.Retryable {
		t.Fatal("retryable flag = false, want true")
	}
	if !call.Now.Equal(now) {
		t.Fatalf("retry now = %s, want %s", call.Now, now)
	}
	if !strings.Contains(call.Reason, "upload segment") {
		t.Fatalf("retry reason = %q, want upload segment context", call.Reason)
	}
}

func TestDispatcherNonRetryableFailureMovesToDegraded(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/13/segment_nonretryable_failure.ts")
	jobID := int64(702)
	segmentID := int64(802)
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            jobID,
				SegmentID:     segmentID,
				TargetBackend: "s3_primary",
				State:         "pending",
				Attempts:      0,
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			segmentID: {
				ID:           segmentID,
				RelativePath: relPath,
			},
		},
	}
	backend := &fakeWritableBackend{
		name: "s3_primary",
		putFn: func(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
			return archivestorage.ObjectStat{}, errors.New("access denied")
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}
	now := time.Date(2026, 4, 8, 13, 20, 0, 0, time.UTC)

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount: 1,
		Now: func() time.Time {
			return now
		},
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStream(config.StreamConfig{
		StreamUID:             "degraded-stream",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "degraded-stream",
		OutputDir:     outputDir,
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.RetryCalls() == 1
	}, "non-retryable failure persistence")

	call, ok := store.LastRetryCall()
	if !ok {
		t.Fatal("expected retry call record")
	}
	if call.JobID != jobID {
		t.Fatalf("retry job id = %d, want %d", call.JobID, jobID)
	}
	if call.Retryable {
		t.Fatal("retryable flag = true, want false")
	}
	if call.Result.State != "degraded" {
		t.Fatalf("result state = %q, want degraded", call.Result.State)
	}
}

func TestDispatcherFailureLogIncludesRetryContext(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/14/segment_failure_logging.ts")
	jobID := int64(703)
	segmentID := int64(803)
	now := time.Date(2026, 4, 8, 14, 5, 0, 0, time.UTC)
	nextRetry := now.Add(10 * time.Minute)
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            jobID,
				SegmentID:     segmentID,
				TargetBackend: "s3_primary",
				State:         "pending",
				Attempts:      4,
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			segmentID: {
				ID:           segmentID,
				RelativePath: relPath,
			},
		},
		retryResultByJob: map[int64]archiveindex.OffloadJobRetryResult{
			jobID: {
				State:       "degraded",
				Attempts:    5,
				LastError:   "upload segment: access denied",
				NextRetryAt: nextRetry,
			},
		},
	}
	backend := &fakeWritableBackend{
		name: "s3_primary",
		putFn: func(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
			return archivestorage.ObjectStat{}, errors.New("access denied")
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

	var buf lockedBuffer
	originalWriter := log.Writer()
	originalFlags := log.Flags()
	originalPrefix := log.Prefix()
	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(originalWriter)
		log.SetFlags(originalFlags)
		log.SetPrefix(originalPrefix)
	})

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount: 1,
		Now: func() time.Time {
			return now
		},
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStream(config.StreamConfig{
		StreamUID:             "stream-log",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stream-log",
		OutputDir:     outputDir,
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.RetryCalls() == 1
	}, "failure retry call before log assertion")

	logs := buf.String()
	for _, want := range []string{
		"stream_uid=stream-log",
		"output_dir=" + outputDir,
		"segment_id=803",
		"backend=s3_primary",
		"attempts=5",
		"next_retry_at=" + nextRetry.Format(time.RFC3339),
		"retryable=false",
		"last_error=upload segment: access denied",
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("expected log to contain %q, logs=%q", want, logs)
		}
	}
}

func TestDispatcherReconcilesAfterStaleLeaseCommit(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/15/segment_stale_commit_reconcile.ts")
	jobID := int64(704)
	segmentID := int64(804)
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            jobID,
				SegmentID:     segmentID,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			segmentID: {
				ID:           segmentID,
				RelativePath: relPath,
			},
		},
	}
	backend := &fakeWritableBackend{
		name: "s3_primary",
		putFn: func(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
			store.mu.Lock()
			if len(store.jobs) > 0 {
				store.jobs[0].LeaseOwner = "worker-new"
				store.jobs[0].LeaseToken = "token-new"
			}
			store.mu.Unlock()
			return archivestorage.ObjectStat{BackendName: "s3_primary", ObjectKey: relPath, Size: int64(len("ts-payload"))}, nil
		},
		statFn: func(*config.StreamConfig, archivestorage.ObjectRef) (archivestorage.ObjectStat, error) {
			return archivestorage.ObjectStat{BackendName: "s3_primary", ObjectKey: relPath, Size: int64(len("ts-payload"))}, nil
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount: 1,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStream(config.StreamConfig{
		StreamUID:             "stale-reconcile-stream",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stale-reconcile-stream",
		OutputDir:     outputDir,
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		job, ok := store.JobByID(jobID)
		return ok && strings.TrimSpace(job.State) == "completed"
	}, "stale commit reconciliation")
	if store.CommitCalls() < 2 {
		t.Fatalf("commit calls = %d, want at least 2 (stale + reconciliation)", store.CommitCalls())
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
