package offload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
)

func TestDispatcherEventDedupeByStream(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/07/18/segment_1.ts")
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            1,
				SegmentID:     11,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			11: {
				ID:           11,
				RelativePath: relPath,
			},
		},
	}
	backend := &fakeWritableBackend{name: "s3_primary"}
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
		StreamUID:             "stream-a",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	for i := 0; i < 25; i++ {
		dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
			StreamUID:     "stream-a",
			OutputDir:     outputDir,
			SegmentID:     11,
			TargetBackend: "s3_primary",
		})
	}

	waitForCondition(t, 2*time.Second, func() bool {
		return backend.PutCalls() == 1
	}, "single upload execution")

	waitForCondition(t, 2*time.Second, func() bool {
		return store.ClaimCalls() >= 1
	}, "single stream drain scheduling")
}

func TestDispatcherNotifySegmentEnqueuedCoalescesBackpressureSignals(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/07/18/segment_prestart.ts")
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            1,
				SegmentID:     11,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			11: {
				ID:           11,
				RelativePath: relPath,
			},
		},
	}
	backend := &fakeWritableBackend{name: "s3_primary"}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount: 1,
		EventQueue:  1,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStream(config.StreamConfig{
		StreamUID:             "stream-prestart",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})

	before := runtime.NumGoroutine()
	for i := 0; i < 5000; i++ {
		dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
			StreamUID:     "stream-prestart",
			OutputDir:     outputDir,
			SegmentID:     11,
			TargetBackend: "s3_primary",
		})
	}
	time.Sleep(50 * time.Millisecond)
	after := runtime.NumGoroutine()
	if delta := after - before; delta > 64 {
		t.Fatalf("goroutine delta = %d, want <= 64", delta)
	}

	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return backend.PutCalls() == 1
	}, "single upload after coalesced pre-start notify")
}

func TestDispatcherWorkerPoolBounded(t *testing.T) {
	backend := &fakeWritableBackend{
		name: "s3_primary",
		putFn: func(sc *config.StreamConfig, ref archivestorage.ObjectRef, r io.Reader, meta archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
			return archivestorage.ObjectStat{}, nil
		},
	}
	provider := &fakeStoreProvider{stores: make(map[string]*fakeIndexStore)}

	const streamCount = 6
	const workerCount = 2
	for i := 0; i < streamCount; i++ {
		outputDir, relPath := createLocalSegmentFixture(t, filepath.ToSlash(filepath.Join("2026", "04", "07", "19", "segment_"+time.Now().Format("150405.000")+string(rune('a'+i))+".ts")))
		segmentID := int64(200 + i)
		jobID := int64(1000 + i)
		provider.stores[outputDir] = &fakeIndexStore{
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
	}

	block := make(chan struct{})
	var current int64
	var maxSeen int64
	backend.putFn = func(sc *config.StreamConfig, ref archivestorage.ObjectRef, r io.Reader, meta archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
		cur := atomic.AddInt64(&current, 1)
		for {
			prev := atomic.LoadInt64(&maxSeen)
			if cur <= prev || atomic.CompareAndSwapInt64(&maxSeen, prev, cur) {
				break
			}
		}
		<-block
		atomic.AddInt64(&current, -1)
		return archivestorage.ObjectStat{}, nil
	}

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount: workerCount,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	for outputDir := range provider.stores {
		dispatcher.RegisterStream(config.StreamConfig{
			StreamUID:             "stream-" + filepath.Base(outputDir),
			OutputDir:             outputDir,
			ArchiveOffloadBackend: "s3_primary",
		})
	}
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}

	for outputDir := range provider.stores {
		dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
			StreamUID:     "stream-" + filepath.Base(outputDir),
			OutputDir:     outputDir,
			SegmentID:     1,
			TargetBackend: "s3_primary",
		})
	}

	waitForCondition(t, 2*time.Second, func() bool {
		return atomic.LoadInt64(&maxSeen) >= workerCount
	}, "worker pool saturation")

	close(block)
	if err := dispatcher.Stop(2 * time.Second); err != nil {
		t.Fatalf("Stop() failed: %v", err)
	}
	if got := atomic.LoadInt64(&maxSeen); got > workerCount {
		t.Fatalf("max concurrent workers = %d, want <= %d", got, workerCount)
	}
}

func TestDispatcherExecutesPendingJob(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/07/20/segment_success.ts")
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            22,
				SegmentID:     33,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			33: {
				ID:           33,
				RelativePath: relPath,
			},
		},
	}
	backend := &fakeWritableBackend{name: "s3_primary"}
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
		StreamUID:             "stream-success",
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
		StreamUID:     "stream-success",
		OutputDir:     outputDir,
		SegmentID:     33,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.CommitCalls() == 1
	}, "job completion mark")

	if store.FailureCalls() != 0 {
		t.Fatalf("failure call count = %d, want 0", store.FailureCalls())
	}
}

func TestDispatcherRecordsUploadFailure(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/07/20/segment_failure.ts")
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            44,
				SegmentID:     55,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			55: {
				ID:           55,
				RelativePath: relPath,
			},
		},
	}
	backend := &fakeWritableBackend{
		name: "s3_primary",
		putFn: func(sc *config.StreamConfig, ref archivestorage.ObjectRef, r io.Reader, meta archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
			return archivestorage.ObjectStat{}, errors.New("upload failed")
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
		StreamUID:             "stream-failure",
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
		StreamUID:     "stream-failure",
		OutputDir:     outputDir,
		SegmentID:     55,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.FailureCalls() == 1
	}, "job failure mark")

	if store.CommitCalls() != 0 {
		t.Fatalf("commit call count = %d, want 0", store.CommitCalls())
	}
}

func TestDispatcherProcessLifecycle(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/07/21/segment_lifecycle.ts")
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            77,
				SegmentID:     88,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			88: {
				ID:           88,
				RelativePath: relPath,
			},
		},
	}
	backend := &fakeWritableBackend{name: "s3_primary"}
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
	dispatcher.RegisterStreams([]config.StreamConfig{
		{
			StreamUID:             "stream-life",
			OutputDir:             outputDir,
			ArchiveOffloadBackend: "s3_primary",
		},
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stream-life",
		OutputDir:     outputDir,
		SegmentID:     88,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.CommitCalls() == 1
	}, "lifecycle hook execution")

	if err := dispatcher.Stop(2 * time.Second); err != nil {
		t.Fatalf("Stop() failed: %v", err)
	}
}

func TestDispatcherIgnoresLocalOnlyStreams(t *testing.T) {
	outputDir, _ := createLocalSegmentFixture(t, "2026/04/07/22/segment_local.ts")
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            1,
				SegmentID:     1,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			1: {
				ID:           1,
				RelativePath: "2026/04/07/22/segment_local.ts",
			},
		},
	}
	backend := &fakeWritableBackend{name: "s3_primary"}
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
	dispatcher.RegisterStreams([]config.StreamConfig{
		{
			StreamUID:             "local-only",
			OutputDir:             outputDir,
			ArchiveOffloadBackend: "",
		},
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "local-only",
		OutputDir:     outputDir,
		SegmentID:     1,
		TargetBackend: "s3_primary",
	})

	time.Sleep(200 * time.Millisecond)
	if calls := store.ClaimCalls(); calls != 0 {
		t.Fatalf("claim calls = %d, want 0", calls)
	}
	if puts := backend.PutCalls(); puts != 0 {
		t.Fatalf("put calls = %d, want 0", puts)
	}
}

func TestDispatcherStatusSummaryLogsPerBackend(t *testing.T) {
	outputDirA := t.TempDir()
	outputDirB := t.TempDir()
	storeA := &fakeIndexStore{
		statusRows: []archiveindex.OffloadBackendStatus{
			{
				BackendName:     "s3_primary",
				PendingBacklog:  4,
				DegradedBacklog: 1,
				RetryDue:        2,
				ErrorRows:       1,
			},
		},
	}
	storeB := &fakeIndexStore{
		statusRows: []archiveindex.OffloadBackendStatus{
			{
				BackendName:     "archive-ftp",
				PendingBacklog:  3,
				DegradedBacklog: 0,
				RetryDue:        1,
				ErrorRows:       2,
			},
		},
	}
	provider := &fakeStoreProvider{
		stores: map[string]*fakeIndexStore{
			outputDirA: storeA,
			outputDirB: storeB,
		},
	}
	backends := []archivestorage.WritableBackend{
		&fakeWritableBackend{name: "s3_primary"},
		&fakeWritableBackend{name: "archive-ftp"},
	}

	var buf lockedBuffer
	prevOutput := log.Writer()
	prevFlags := log.Flags()
	prevPrefix := log.Prefix()
	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(prevOutput)
		log.SetFlags(prevFlags)
		log.SetPrefix(prevPrefix)
	})

	dispatcher, err := NewDispatcher(backends, DispatcherOptions{
		WorkerCount:     1,
		SummaryInterval: 20 * time.Millisecond,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStreams([]config.StreamConfig{
		{
			StreamUID:             "stream-s3",
			OutputDir:             outputDirA,
			ArchiveOffloadBackend: "s3_primary",
		},
		{
			StreamUID:             "stream-ftp",
			OutputDir:             outputDirB,
			ArchiveOffloadBackend: "archive-ftp",
		},
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	waitForCondition(t, 2*time.Second, func() bool {
		logs := buf.String()
		return strings.Contains(logs, "offload.dispatcher.status_summary backend=s3_primary") &&
			strings.Contains(logs, "offload.dispatcher.status_summary backend=archive-ftp")
	}, "status summary logs by backend")

	logs := buf.String()
	for _, want := range []string{
		"backend=s3_primary backlog=5 pending=4 retry_wait=0 degraded=1 retry_due=2 error_rows=1",
		"backend=archive-ftp backlog=3 pending=3 retry_wait=0 degraded=0 retry_due=1 error_rows=2",
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("expected summary log to contain %q, logs=%q", want, logs)
		}
	}
}

func TestDispatcherStatusSummaryThroughputIsIntervalScoped(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/15/segment_summary_throughput.ts")
	segmentID := int64(910)
	jobID := int64(810)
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
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

	var buf lockedBuffer
	prevOutput := log.Writer()
	prevFlags := log.Flags()
	prevPrefix := log.Prefix()
	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(prevOutput)
		log.SetFlags(prevFlags)
		log.SetPrefix(prevPrefix)
	})

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{
		&fakeWritableBackend{name: "s3_primary"},
	}, DispatcherOptions{
		WorkerCount:     1,
		SummaryInterval: 25 * time.Millisecond,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStream(config.StreamConfig{
		StreamUID:             "stream-summary-throughput",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.CommitCalls() == 1
	}, "summary throughput successful upload")

	waitForCondition(t, 2*time.Second, func() bool {
		logs := buf.String()
		return strings.Contains(logs, "backend=s3_primary") &&
			strings.Contains(logs, "throughput_ok=1") &&
			strings.Contains(logs, "throughput_ok=0")
	}, "summary throughput interval reset")
}

func TestDispatcherStatusSummaryEmitsDuringIdlePeriod(t *testing.T) {
	outputDir := t.TempDir()
	store := &fakeIndexStore{}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

	var buf lockedBuffer
	prevOutput := log.Writer()
	prevFlags := log.Flags()
	prevPrefix := log.Prefix()
	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(prevOutput)
		log.SetFlags(prevFlags)
		log.SetPrefix(prevPrefix)
	})

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{
		&fakeWritableBackend{name: "s3_primary"},
	}, DispatcherOptions{
		WorkerCount:     1,
		SummaryInterval: 20 * time.Millisecond,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStream(config.StreamConfig{
		StreamUID:             "stream-summary-idle",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	waitForCondition(t, 2*time.Second, func() bool {
		logs := buf.String()
		return strings.Contains(logs, "offload.dispatcher.status_summary backend=s3_primary") &&
			strings.Contains(logs, "backlog=0") &&
			strings.Contains(logs, "throughput_ok=0") &&
			strings.Contains(logs, "throughput_failed=0")
	}, "idle status summary emission")
}

func waitForCondition(t *testing.T, timeout time.Duration, check func() bool, label string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", label)
}

func createLocalSegmentFixture(t *testing.T, relativePath string) (string, string) {
	t.Helper()
	outputDir := t.TempDir()
	normalized := filepath.ToSlash(strings.TrimSpace(relativePath))
	if normalized == "" {
		t.Fatal("relativePath is empty")
	}
	segmentPath := filepath.Join(outputDir, filepath.FromSlash(normalized))
	if err := os.MkdirAll(filepath.Dir(segmentPath), 0o755); err != nil {
		t.Fatalf("mkdir fixture dir failed: %v", err)
	}
	if err := os.WriteFile(segmentPath, []byte("ts-payload"), 0o644); err != nil {
		t.Fatalf("write fixture segment failed: %v", err)
	}
	return outputDir, normalized
}

type fakeStoreProvider struct {
	stores map[string]*fakeIndexStore
}

func (p *fakeStoreProvider) Acquire(outputDir string) (ArchiveIndexStore, error) {
	store, ok := p.stores[outputDir]
	if !ok {
		return nil, errors.New("store not found")
	}
	return store, nil
}

func (p *fakeStoreProvider) Release(string) error {
	return nil
}

type fakeIndexStore struct {
	mu                       sync.Mutex
	jobs                     []archiveindex.OffloadJobRecord
	segments                 map[int64]archiveindex.SegmentRecord
	storageObjects           map[int64][]archiveindex.StorageObjectRecord
	jobAttempts              map[int64]int
	listCalls                int
	claimCalls               int
	doneCalls                int
	commitCalls              int
	retentionListCalls       int
	retentionTransitionCalls int
	retryCalls               int
	failureCalls             int
	statusSummaryCalls       int
	renewLeaseCalls          int
	failureReason            map[int64]string
	claimCallsLog            []fakeClaimCall
	retryCallsLog            []fakeRetryCall
	commitCallsLog           []fakeCommitCall
	retryResultByJob         map[int64]archiveindex.OffloadJobRetryResult
	retentionCandidates      []fakeRetentionCandidate
	statusRows               []archiveindex.OffloadBackendStatus
	onCompleteRetention      func(segmentID int64)
}

type fakeRetryCall struct {
	JobID     int64
	Reason    string
	Retryable bool
	Now       time.Time
	Result    archiveindex.OffloadJobRetryResult
}

type fakeCommitCall struct {
	Input archiveindex.CommitVerifiedOffloadInput
}

type fakeClaimCall struct {
	Now        time.Time
	Limit      int
	LeaseOwner string
	LeaseTTL   time.Duration
	ClaimedIDs []int64
}

type fakeRetentionCandidate struct {
	Candidate  archiveindex.RetentionTransitionCandidate
	VerifiedAt time.Time
}

func (s *fakeIndexStore) ListPendingOffloadJobs(context.Context, time.Time, int) ([]archiveindex.OffloadJobRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listCalls++
	out := make([]archiveindex.OffloadJobRecord, 0, len(s.jobs))
	for i := range s.jobs {
		job := cloneOffloadJobRecord(s.jobs[i])
		out = append(out, job)
		s.trackJobAttemptsLocked(job)
	}
	return out, nil
}

func (s *fakeIndexStore) ClaimDueOffloadJobs(_ context.Context, now time.Time, limit int, leaseOwner string, leaseTTL time.Duration) ([]archiveindex.OffloadJobRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	leaseOwner = strings.TrimSpace(leaseOwner)
	s.claimCalls++

	eligible := make([]int, 0, len(s.jobs))
	for i := range s.jobs {
		job := s.jobs[i]
		state := strings.TrimSpace(job.State)
		if state != "pending" && state != "retry_wait" && state != "degraded" && state != "in_progress" {
			continue
		}
		if state == "pending" {
			if job.NextRetryAt != nil && job.NextRetryAt.After(now) {
				continue
			}
		} else if state == "retry_wait" || state == "degraded" {
			if job.NextRetryAt == nil || job.NextRetryAt.After(now) {
				continue
			}
		} else if state == "in_progress" {
			if job.LeaseExpiresAt == nil || job.LeaseExpiresAt.After(now) {
				continue
			}
		}
		if job.LeaseExpiresAt != nil && job.LeaseExpiresAt.After(now) {
			continue
		}
		eligible = append(eligible, i)
	}
	sort.Slice(eligible, func(i, j int) bool {
		left := s.jobs[eligible[i]]
		right := s.jobs[eligible[j]]
		if left.NextRetryAt == nil && right.NextRetryAt != nil {
			return true
		}
		if left.NextRetryAt != nil && right.NextRetryAt == nil {
			return false
		}
		if left.NextRetryAt != nil && right.NextRetryAt != nil && !left.NextRetryAt.Equal(*right.NextRetryAt) {
			return left.NextRetryAt.Before(*right.NextRetryAt)
		}
		return left.ID < right.ID
	})
	if limit <= 0 || limit > len(eligible) {
		limit = len(eligible)
	}

	call := fakeClaimCall{
		Now:        now,
		Limit:      limit,
		LeaseOwner: leaseOwner,
		LeaseTTL:   leaseTTL,
	}
	out := make([]archiveindex.OffloadJobRecord, 0, limit)
	leaseExpiresAt := now.Add(leaseTTL).UTC()
	for i := 0; i < limit; i++ {
		idx := eligible[i]
		job := &s.jobs[idx]
		job.State = "in_progress"
		job.LeaseOwner = leaseOwner
		job.LeaseToken = fmt.Sprintf("%s-%d-%d", leaseOwner, now.UnixNano(), job.ID)
		expiry := leaseExpiresAt
		job.LeaseExpiresAt = &expiry
		s.trackJobAttemptsLocked(*job)
		call.ClaimedIDs = append(call.ClaimedIDs, job.ID)
		out = append(out, cloneOffloadJobRecord(*job))
	}
	s.claimCallsLog = append(s.claimCallsLog, call)
	return out, nil
}

func (s *fakeIndexStore) RenewOffloadJobLeaseOwned(_ context.Context, jobID int64, leaseOwner string, leaseToken string, now time.Time, leaseTTL time.Duration) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.renewLeaseCalls++

	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if leaseTTL <= 0 {
		return time.Time{}, errors.New("invalid lease ttl")
	}
	idx, ok := s.findJobIndexLocked(jobID)
	if !ok {
		return time.Time{}, archiveindex.ErrOffloadJobLeaseStale
	}
	job := &s.jobs[idx]
	if strings.TrimSpace(job.State) != "in_progress" ||
		strings.TrimSpace(job.LeaseOwner) != strings.TrimSpace(leaseOwner) ||
		strings.TrimSpace(job.LeaseToken) != strings.TrimSpace(leaseToken) {
		return time.Time{}, archiveindex.ErrOffloadJobLeaseStale
	}
	exp := now.Add(leaseTTL).UTC()
	job.LeaseExpiresAt = &exp
	job.UpdatedAt = now
	return exp, nil
}

func (s *fakeIndexStore) FindSegmentByID(_ context.Context, segmentID int64) (*archiveindex.SegmentRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.segments[segmentID]
	if !ok {
		return nil, nil
	}
	copyRecord := record
	return &copyRecord, nil
}

func (s *fakeIndexStore) QueryStorageObjectsBySegment(_ context.Context, segmentID int64) ([]archiveindex.StorageObjectRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := s.storageObjects[segmentID]
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]archiveindex.StorageObjectRecord, len(rows))
	copy(out, rows)
	return out, nil
}

func (s *fakeIndexStore) ListOffloadStatusByBackend(_ context.Context, now time.Time) ([]archiveindex.OffloadBackendStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusSummaryCalls++

	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if len(s.statusRows) > 0 {
		out := make([]archiveindex.OffloadBackendStatus, len(s.statusRows))
		copy(out, s.statusRows)
		return out, nil
	}

	agg := make(map[string]archiveindex.OffloadBackendStatus)
	for i := range s.jobs {
		job := s.jobs[i]
		backend := strings.TrimSpace(job.TargetBackend)
		if backend == "" {
			continue
		}
		row := agg[backend]
		row.BackendName = backend

		state := strings.TrimSpace(job.State)
		if state == "pending" {
			row.PendingBacklog++
		}
		if state == "retry_wait" {
			row.RetryWaitBacklog++
		}
		if state == "degraded" {
			row.DegradedBacklog++
		}
		if (state == "pending" || state == "retry_wait" || state == "degraded") && strings.TrimSpace(job.LastError) != "" {
			row.ErrorRows++
		}
		if (state == "retry_wait" || state == "degraded") && job.NextRetryAt != nil && !job.NextRetryAt.After(now) {
			row.RetryDue++
		}
		agg[backend] = row
	}

	keys := make([]string, 0, len(agg))
	for backend := range agg {
		keys = append(keys, backend)
	}
	sort.Strings(keys)

	out := make([]archiveindex.OffloadBackendStatus, 0, len(keys))
	for _, backend := range keys {
		out = append(out, agg[backend])
	}
	return out, nil
}

func (s *fakeIndexStore) MarkOffloadJobDone(context.Context, int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.doneCalls++
	return nil
}

func (s *fakeIndexStore) CommitVerifiedOffload(_ context.Context, in archiveindex.CommitVerifiedOffloadInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commitCalls++
	s.commitCallsLog = append(s.commitCallsLog, fakeCommitCall{Input: in})
	if idx, ok := s.findJobIndexLocked(in.JobID); ok {
		if strings.TrimSpace(in.LeaseOwner) != "" || strings.TrimSpace(in.LeaseToken) != "" {
			if s.jobs[idx].LeaseOwner != strings.TrimSpace(in.LeaseOwner) || s.jobs[idx].LeaseToken != strings.TrimSpace(in.LeaseToken) {
				return archiveindex.ErrOffloadJobLeaseStale
			}
		}
		s.jobs[idx].State = "completed"
		s.jobs[idx].LastError = ""
		s.jobs[idx].NextRetryAt = nil
		s.jobs[idx].LeaseOwner = ""
		s.jobs[idx].LeaseToken = ""
		s.jobs[idx].LeaseExpiresAt = nil
	}
	return nil
}

func (s *fakeIndexStore) ListRetentionTransitionCandidates(_ context.Context, verifiedBefore time.Time, limit int) ([]archiveindex.RetentionTransitionCandidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retentionListCalls++

	cutoff := verifiedBefore.UTC()
	out := make([]archiveindex.RetentionTransitionCandidate, 0, len(s.retentionCandidates))
	for i := range s.retentionCandidates {
		item := s.retentionCandidates[i]
		if !item.VerifiedAt.IsZero() && item.VerifiedAt.UTC().After(cutoff) {
			continue
		}
		out = append(out, item.Candidate)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *fakeIndexStore) CompleteRetentionTransition(_ context.Context, segmentID int64) error {
	s.mu.Lock()
	s.retentionTransitionCalls++
	callback := s.onCompleteRetention
	s.mu.Unlock()

	if callback != nil {
		callback(segmentID)
	}
	return nil
}

func (s *fakeIndexStore) MarkOffloadJobRetry(_ context.Context, jobID int64, reason string, retryable bool, now time.Time) (archiveindex.OffloadJobRetryResult, error) {
	return s.MarkOffloadJobRetryOwned(context.Background(), jobID, "", "", reason, retryable, now)
}

func (s *fakeIndexStore) MarkOffloadJobRetryOwned(_ context.Context, jobID int64, leaseOwner string, leaseToken string, reason string, retryable bool, now time.Time) (archiveindex.OffloadJobRetryResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := archiveindex.OffloadJobRetryResult{}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if s.jobAttempts == nil {
		s.jobAttempts = make(map[int64]int)
	}
	attempts := s.jobAttempts[jobID] + 1
	s.jobAttempts[jobID] = attempts
	result.State = "retry_wait"
	if !retryable || attempts >= 5 {
		result.State = "degraded"
	}
	result.Attempts = attempts
	result.LastError = reason
	result.NextRetryAt = now.Add(1 * time.Minute).UTC()
	if override, ok := s.retryResultByJob[jobID]; ok {
		result = override
	}
	s.retryCalls++
	s.failureCalls++
	if s.failureReason == nil {
		s.failureReason = make(map[int64]string)
	}
	s.failureReason[jobID] = reason
	s.retryCallsLog = append(s.retryCallsLog, fakeRetryCall{
		JobID:     jobID,
		Reason:    reason,
		Retryable: retryable,
		Now:       now,
		Result:    result,
	})
	if idx, ok := s.findJobIndexLocked(jobID); ok {
		if strings.TrimSpace(leaseOwner) != "" || strings.TrimSpace(leaseToken) != "" {
			if s.jobs[idx].LeaseOwner != strings.TrimSpace(leaseOwner) || s.jobs[idx].LeaseToken != strings.TrimSpace(leaseToken) {
				return result, archiveindex.ErrOffloadJobLeaseStale
			}
		}
		s.jobs[idx].State = result.State
		s.jobs[idx].Attempts = result.Attempts
		s.jobs[idx].LastError = result.LastError
		nextRetry := result.NextRetryAt.UTC()
		s.jobs[idx].NextRetryAt = &nextRetry
		s.jobs[idx].LeaseOwner = ""
		s.jobs[idx].LeaseToken = ""
		s.jobs[idx].LeaseExpiresAt = nil
	}
	return result, nil
}

func (s *fakeIndexStore) ListCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listCalls
}

func (s *fakeIndexStore) DoneCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.doneCalls
}

func (s *fakeIndexStore) ClaimCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimCalls
}

func (s *fakeIndexStore) RenewLeaseCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.renewLeaseCalls
}

func (s *fakeIndexStore) CommitCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commitCalls
}

func (s *fakeIndexStore) LastCommitCall() (fakeCommitCall, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.commitCallsLog) == 0 {
		return fakeCommitCall{}, false
	}
	return s.commitCallsLog[len(s.commitCallsLog)-1], true
}

func (s *fakeIndexStore) FailureCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failureCalls
}

func (s *fakeIndexStore) RetryCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retryCalls
}

func (s *fakeIndexStore) RetentionListCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retentionListCalls
}

func (s *fakeIndexStore) RetentionTransitionCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retentionTransitionCalls
}

func (s *fakeIndexStore) LastRetryCall() (fakeRetryCall, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.retryCallsLog) == 0 {
		return fakeRetryCall{}, false
	}
	return s.retryCallsLog[len(s.retryCallsLog)-1], true
}

func (s *fakeIndexStore) LastClaimCall() (fakeClaimCall, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.claimCallsLog) == 0 {
		return fakeClaimCall{}, false
	}
	return s.claimCallsLog[len(s.claimCallsLog)-1], true
}

func (s *fakeIndexStore) JobByID(jobID int64) (archiveindex.OffloadJobRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, ok := s.findJobIndexLocked(jobID)
	if !ok {
		return archiveindex.OffloadJobRecord{}, false
	}
	return cloneOffloadJobRecord(s.jobs[idx]), true
}

func (s *fakeIndexStore) SetJobs(jobs []archiveindex.OffloadJobRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(jobs) == 0 {
		s.jobs = nil
		return
	}
	s.jobs = make([]archiveindex.OffloadJobRecord, len(jobs))
	for i := range jobs {
		s.jobs[i] = cloneOffloadJobRecord(jobs[i])
		s.trackJobAttemptsLocked(s.jobs[i])
	}
}

func (s *fakeIndexStore) trackJobAttemptsLocked(job archiveindex.OffloadJobRecord) {
	if s.jobAttempts == nil {
		s.jobAttempts = make(map[int64]int)
	}
	s.jobAttempts[job.ID] = job.Attempts
}

func (s *fakeIndexStore) findJobIndexLocked(jobID int64) (int, bool) {
	for i := range s.jobs {
		if s.jobs[i].ID == jobID {
			return i, true
		}
	}
	return 0, false
}

func cloneOffloadJobRecord(job archiveindex.OffloadJobRecord) archiveindex.OffloadJobRecord {
	out := job
	if job.NextRetryAt != nil {
		next := job.NextRetryAt.UTC()
		out.NextRetryAt = &next
	}
	if job.LeaseExpiresAt != nil {
		exp := job.LeaseExpiresAt.UTC()
		out.LeaseExpiresAt = &exp
	}
	return out
}

type fakeWritableBackend struct {
	name      string
	mu        sync.Mutex
	putCalls  int
	statCalls int
	putFn     func(sc *config.StreamConfig, ref archivestorage.ObjectRef, r io.Reader, meta archivestorage.PutMeta) (archivestorage.ObjectStat, error)
	statFn    func(sc *config.StreamConfig, ref archivestorage.ObjectRef) (archivestorage.ObjectStat, error)
}

func (b *fakeWritableBackend) Name() string {
	return b.name
}

func (b *fakeWritableBackend) Open(*config.StreamConfig, archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
	return nil, archivestorage.ErrNotFound
}

func (b *fakeWritableBackend) Put(sc *config.StreamConfig, ref archivestorage.ObjectRef, r io.Reader, meta archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
	b.mu.Lock()
	b.putCalls++
	putFn := b.putFn
	b.mu.Unlock()

	if putFn != nil {
		return putFn(sc, ref, r, meta)
	}
	return archivestorage.ObjectStat{}, nil
}

func (b *fakeWritableBackend) Stat(sc *config.StreamConfig, ref archivestorage.ObjectRef) (archivestorage.ObjectStat, error) {
	b.mu.Lock()
	b.statCalls++
	statFn := b.statFn
	b.mu.Unlock()

	if statFn != nil {
		return statFn(sc, ref)
	}
	return archivestorage.ObjectStat{
		BackendName: ref.BackendName,
		ObjectKey:   ref.ObjectKey,
	}, nil
}

func (b *fakeWritableBackend) Delete(*config.StreamConfig, archivestorage.ObjectRef) error {
	return nil
}

func (b *fakeWritableBackend) PutCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.putCalls
}

func (b *fakeWritableBackend) StatCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statCalls
}
