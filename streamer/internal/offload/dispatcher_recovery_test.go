package offload

import (
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
)

func TestDispatcherStartupBacklogRecovery(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/10/segment_startup_recovery.ts")
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            101,
				SegmentID:     201,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			201: {
				ID:           201,
				RelativePath: relPath,
			},
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}
	backend := &fakeWritableBackend{name: "s3_primary"}

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStream(config.StreamConfig{
		StreamUID:             "startup-recovery",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	waitForCondition(t, 750*time.Millisecond, func() bool {
		return store.CommitCalls() == 1
	}, "startup backlog recovery")
}

func TestDispatcherSweepRecoversMissedPendingJobs(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/11/segment_sweep_recovery.ts")
	store := &fakeIndexStore{
		segments: map[int64]archiveindex.SegmentRecord{
			301: {
				ID:           301,
				RelativePath: relPath,
			},
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}
	backend := &fakeWritableBackend{name: "s3_primary"}

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: 25 * time.Millisecond,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcher.RegisterStream(config.StreamConfig{
		StreamUID:             "sweep-recovery",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	waitForCondition(t, 750*time.Millisecond, func() bool {
		return store.ClaimCalls() >= 1
	}, "startup sweep baseline")

	store.SetJobs([]archiveindex.OffloadJobRecord{
		{
			ID:            111,
			SegmentID:     301,
			TargetBackend: "s3_primary",
			State:         "pending",
		},
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.CommitCalls() == 1
	}, "periodic sweep recovery")
}

func TestDispatcherRestartRecoversPendingJobs(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/12/segment_restart_recovery.ts")
	store := &fakeIndexStore{
		segments: map[int64]archiveindex.SegmentRecord{
			401: {
				ID:           401,
				RelativePath: relPath,
			},
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}
	backend := &fakeWritableBackend{name: "s3_primary"}

	dispatcherA, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcherA.RegisterStream(config.StreamConfig{
		StreamUID:             "restart-recovery",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcherA.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	if err := dispatcherA.Stop(2 * time.Second); err != nil {
		t.Fatalf("Stop() failed: %v", err)
	}

	store.SetJobs([]archiveindex.OffloadJobRecord{
		{
			ID:            121,
			SegmentID:     401,
			TargetBackend: "s3_primary",
			State:         "pending",
		},
	})

	dispatcherB, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcherB.RegisterStream(config.StreamConfig{
		StreamUID:             "restart-recovery",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcherB.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcherB.Stop(2 * time.Second)
	})

	waitForCondition(t, 750*time.Millisecond, func() bool {
		return store.CommitCalls() == 1
	}, "restart backlog recovery")
}

func TestDispatcherStopDrainsInFlightWork(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/13/segment_stop_drain.ts")
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            1001,
				SegmentID:     2001,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			2001: {
				ID:           2001,
				RelativePath: relPath,
			},
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}
	block := make(chan struct{})
	var started atomic.Bool
	backend := &fakeWritableBackend{
		name: "s3_primary",
		putFn: func(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
			started.Store(true)
			<-block
			return archivestorage.ObjectStat{BackendName: "s3_primary", ObjectKey: relPath}, nil
		},
	}

	now := time.Date(2026, 4, 8, 13, 0, 0, 0, time.UTC)
	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
		LeaseOwner:    "dispatcher-stop-drain",
		LeaseTTL:      time.Minute,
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
		StreamUID:             "stream-stop-drain",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stream-stop-drain",
		OutputDir:     outputDir,
		SegmentID:     2001,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return started.Load()
	}, "worker started upload before stop")

	stopDone := make(chan error, 1)
	go func() {
		stopDone <- dispatcher.Stop(2 * time.Second)
	}()

	time.Sleep(150 * time.Millisecond)
	select {
	case err := <-stopDone:
		t.Fatalf("Stop returned early before worker drained: %v", err)
	default:
	}

	close(block)
	if err := <-stopDone; err != nil {
		t.Fatalf("Stop() failed: %v", err)
	}

	waitForCondition(t, 2*time.Second, func() bool {
		return store.CommitCalls() == 1
	}, "commit after stop drain")
}

func TestDispatcherStopTimeoutLeavesRecoverableLease(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/14/segment_stop_timeout_lease.ts")
	jobID := int64(1002)
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            jobID,
				SegmentID:     2002,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			2002: {
				ID:           2002,
				RelativePath: relPath,
			},
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}
	block := make(chan struct{})
	backend := &fakeWritableBackend{
		name: "s3_primary",
		putFn: func(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
			<-block
			return archivestorage.ObjectStat{BackendName: "s3_primary", ObjectKey: relPath}, nil
		},
	}

	now := time.Date(2026, 4, 8, 14, 0, 0, 0, time.UTC)
	leaseTTL := 400 * time.Millisecond
	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
		LeaseOwner:    "dispatcher-timeout-a",
		LeaseTTL:      leaseTTL,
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
		StreamUID:             "stream-stop-timeout",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(50 * time.Millisecond)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stream-stop-timeout",
		OutputDir:     outputDir,
		SegmentID:     2002,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.ClaimCalls() == 1
	}, "job claim before timeout stop")

	err = dispatcher.Stop(100 * time.Millisecond)
	if err == nil {
		t.Fatal("Stop() must return timeout when in-flight work exceeds timeout")
	}
	if !strings.Contains(err.Error(), "timed out") && !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("Stop() error = %v, want timed-out context", err)
	}

	job, ok := store.JobByID(jobID)
	if !ok {
		t.Fatalf("expected job %d in fake store", jobID)
	}
	if job.LeaseOwner != "dispatcher-timeout-a" {
		t.Fatalf("lease owner = %q, want dispatcher-timeout-a", job.LeaseOwner)
	}
	if job.LeaseExpiresAt == nil || !job.LeaseExpiresAt.Equal(now.Add(leaseTTL)) {
		t.Fatalf("lease expiry = %v, want %v", job.LeaseExpiresAt, now.Add(leaseTTL))
	}
	if store.CommitCalls() != 0 {
		t.Fatalf("commit calls = %d, want 0 while worker is blocked", store.CommitCalls())
	}
	if store.RetryCalls() != 0 {
		t.Fatalf("retry calls = %d, want 0 while worker is blocked", store.RetryCalls())
	}
}

func TestDispatcherRestartRecoversExpiredLease(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/15/segment_restart_expired_lease.ts")
	jobID := int64(1003)
	store := &fakeIndexStore{
		jobs: []archiveindex.OffloadJobRecord{
			{
				ID:            jobID,
				SegmentID:     2003,
				TargetBackend: "s3_primary",
				State:         "pending",
			},
		},
		segments: map[int64]archiveindex.SegmentRecord{
			2003: {
				ID:           2003,
				RelativePath: relPath,
			},
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

	block := make(chan struct{})
	backendA := &fakeWritableBackend{
		name: "s3_primary",
		putFn: func(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
			<-block
			return archivestorage.ObjectStat{BackendName: "s3_primary", ObjectKey: relPath}, nil
		},
	}

	nowA := time.Date(2026, 4, 8, 15, 0, 0, 0, time.UTC)
	leaseTTL := 300 * time.Millisecond
	dispatcherA, err := NewDispatcher([]archivestorage.WritableBackend{backendA}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
		LeaseOwner:    "dispatcher-restart-a",
		LeaseTTL:      leaseTTL,
		Now: func() time.Time {
			return nowA
		},
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcherA.RegisterStream(config.StreamConfig{
		StreamUID:             "stream-restart-expired-lease",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcherA.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}

	dispatcherA.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stream-restart-expired-lease",
		OutputDir:     outputDir,
		SegmentID:     2003,
		TargetBackend: "s3_primary",
	})
	waitForCondition(t, 2*time.Second, func() bool {
		return store.ClaimCalls() == 1
	}, "initial dispatcher claim")

	if err := dispatcherA.Stop(100 * time.Millisecond); err == nil {
		t.Fatal("first dispatcher Stop() must timeout while blocked")
	}

	jobAfterTimeout, ok := store.JobByID(jobID)
	if !ok {
		t.Fatalf("expected job %d after timeout", jobID)
	}
	if jobAfterTimeout.LeaseOwner != "dispatcher-restart-a" {
		t.Fatalf("lease owner after timeout = %q, want dispatcher-restart-a", jobAfterTimeout.LeaseOwner)
	}

	backendB := &fakeWritableBackend{name: "s3_primary"}
	nowB := nowA.Add(2 * time.Second)
	dispatcherB, err := NewDispatcher([]archivestorage.WritableBackend{backendB}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
		LeaseOwner:    "dispatcher-restart-b",
		LeaseTTL:      time.Minute,
		Now: func() time.Time {
			return nowB
		},
		AcquireStore: func(outputDir string) (ArchiveIndexStore, error) {
			return provider.Acquire(outputDir)
		},
		ReleaseStore: provider.Release,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() failed: %v", err)
	}
	dispatcherB.RegisterStream(config.StreamConfig{
		StreamUID:             "stream-restart-expired-lease",
		OutputDir:             outputDir,
		ArchiveOffloadBackend: "s3_primary",
	})
	if err := dispatcherB.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcherB.Stop(2 * time.Second)
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.CommitCalls() == 1
	}, "second dispatcher recovered and committed job")

	claim, ok := store.LastClaimCall()
	if !ok {
		t.Fatal("expected claim call record after restart")
	}
	if claim.LeaseOwner != "dispatcher-restart-b" {
		t.Fatalf("recovery lease owner = %q, want dispatcher-restart-b", claim.LeaseOwner)
	}
	if backendB.PutCalls() != 1 {
		t.Fatalf("recovery backend put calls = %d, want 1", backendB.PutCalls())
	}
}
