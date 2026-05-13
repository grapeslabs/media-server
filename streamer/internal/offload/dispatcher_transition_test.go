package offload

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
)

func TestDispatcherVerifiedUploadCommitsTransactionalState(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/15/segment_verified_commit.ts")
	jobID := int64(901)
	segmentID := int64(902)
	now := time.Date(2026, 4, 8, 15, 5, 0, 0, time.UTC)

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
		statFn: func(*config.StreamConfig, archivestorage.ObjectRef) (archivestorage.ObjectStat, error) {
			return archivestorage.ObjectStat{
				BackendName: "s3_primary",
				ObjectKey:   relPath,
				Size:        int64(len("ts-payload")),
				ETag:        "etag-verified",
			}, nil
		},
	}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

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
		StreamUID:                  "stream-verified",
		OutputDir:                  outputDir,
		ArchiveOffloadBackend:      "s3_primary",
		ArchiveLocalRetentionHours: 24,
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stream-verified",
		OutputDir:     outputDir,
		SegmentID:     segmentID,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.CommitCalls() == 1
	}, "verified commit API call")

	call, ok := store.LastCommitCall()
	if !ok {
		t.Fatal("expected commit call record")
	}
	if call.Input.JobID != jobID || call.Input.SegmentID != segmentID {
		t.Fatalf("commit input ids = job:%d segment:%d, want job:%d segment:%d", call.Input.JobID, call.Input.SegmentID, jobID, segmentID)
	}
	if call.Input.Remote.BackendName != "s3_primary" {
		t.Fatalf("remote backend = %q, want %q", call.Input.Remote.BackendName, "s3_primary")
	}
	wantRemoteKey, err := archivestorage.BuildRemoteObjectKey("stream-verified", relPath)
	if err != nil {
		t.Fatalf("BuildRemoteObjectKey() failed: %v", err)
	}
	if call.Input.Remote.ObjectKey != wantRemoteKey {
		t.Fatalf("remote object key = %q, want %q", call.Input.Remote.ObjectKey, wantRemoteKey)
	}
	if call.Input.Remote.SizeBytes != int64(len("ts-payload")) {
		t.Fatalf("remote size_bytes = %d, want %d", call.Input.Remote.SizeBytes, len("ts-payload"))
	}
	if call.Input.Remote.Checksum != "etag-verified" {
		t.Fatalf("remote checksum = %q, want %q", call.Input.Remote.Checksum, "etag-verified")
	}
	if !call.Input.Remote.VerifiedAt.Equal(now) {
		t.Fatalf("remote verified_at = %s, want %s", call.Input.Remote.VerifiedAt, now)
	}
	if backend.StatCalls() != 1 {
		t.Fatalf("backend Stat calls = %d, want 1", backend.StatCalls())
	}
	if store.DoneCalls() != 0 {
		t.Fatalf("legacy MarkOffloadJobDone calls = %d, want 0", store.DoneCalls())
	}
}

func TestDispatcherRetentionWindowDefersLocalDelete(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/16/segment_retention_defer.ts")
	segmentID := int64(920)
	now := time.Date(2026, 4, 8, 16, 0, 0, 0, time.UTC)
	localPath := filepath.Join(outputDir, filepath.FromSlash(relPath))

	store := &fakeIndexStore{
		segments: map[int64]archiveindex.SegmentRecord{},
		retentionCandidates: []fakeRetentionCandidate{
			{
				Candidate: archiveindex.RetentionTransitionCandidate{
					SegmentID:    segmentID,
					RelativePath: relPath,
				},
				VerifiedAt: now.Add(-1 * time.Hour),
			},
		},
		storageObjects: map[int64][]archiveindex.StorageObjectRecord{
			segmentID: {
				{
					SegmentID:   segmentID,
					BackendName: "s3_primary",
					ObjectKey:   "stream-retention-defer/" + relPath,
					State:       "active",
				},
			},
		},
	}
	backend := &fakeWritableBackend{name: "s3_primary"}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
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
		StreamUID:                  "stream-retention-defer",
		OutputDir:                  outputDir,
		ArchiveOffloadBackend:      "s3_primary",
		ArchiveLocalRetentionHours: 24,
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stream-retention-defer",
		OutputDir:     outputDir,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.RetentionListCalls() >= 1
	}, "retention candidate query")

	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("local payload must be retained before retention due, stat err=%v", err)
	}
	if store.RetentionTransitionCalls() != 0 {
		t.Fatalf("retention transition calls = %d, want 0", store.RetentionTransitionCalls())
	}
}

func TestDispatcherRetentionDueRemovesLocalPayloadFirst(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/17/segment_retention_due.ts")
	segmentID := int64(930)
	now := time.Date(2026, 4, 8, 17, 0, 0, 0, time.UTC)
	localPath := filepath.Join(outputDir, filepath.FromSlash(relPath))

	var payloadDeletedBeforeTransition atomic.Bool
	store := &fakeIndexStore{
		segments: map[int64]archiveindex.SegmentRecord{},
		retentionCandidates: []fakeRetentionCandidate{
			{
				Candidate: archiveindex.RetentionTransitionCandidate{
					SegmentID:    segmentID,
					RelativePath: relPath,
				},
				VerifiedAt: now.Add(-30 * time.Hour),
			},
		},
		storageObjects: map[int64][]archiveindex.StorageObjectRecord{
			segmentID: {
				{
					SegmentID:   segmentID,
					BackendName: "s3_primary",
					ObjectKey:   "stream-retention-due/" + relPath,
					State:       "active",
				},
			},
		},
		onCompleteRetention: func(segmentID int64) {
			_, statErr := os.Stat(localPath)
			payloadDeletedBeforeTransition.Store(os.IsNotExist(statErr))
		},
	}
	backend := &fakeWritableBackend{name: "s3_primary"}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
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
		StreamUID:                  "stream-retention-due",
		OutputDir:                  outputDir,
		ArchiveOffloadBackend:      "s3_primary",
		ArchiveLocalRetentionHours: 24,
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stream-retention-due",
		OutputDir:     outputDir,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.RetentionTransitionCalls() == 1
	}, "retention transition call")

	if _, err := os.Stat(localPath); !os.IsNotExist(err) {
		t.Fatalf("expected local payload to be removed before metadata transition, stat err=%v", err)
	}
	if !payloadDeletedBeforeTransition.Load() {
		t.Fatal("retention transition was called before local payload deletion")
	}
}

func TestDispatcherRetentionDeleteFailureKeepsMetadata(t *testing.T) {
	outputDir, relPath := createLocalSegmentFixture(t, "2026/04/08/18/segment_retention_delete_fail.ts")
	segmentID := int64(940)
	now := time.Date(2026, 4, 8, 18, 0, 0, 0, time.UTC)
	localPath := filepath.Join(outputDir, filepath.FromSlash(relPath))

	if err := os.Remove(localPath); err != nil {
		t.Fatalf("remove fixture file failed: %v", err)
	}
	if err := os.MkdirAll(localPath, 0o755); err != nil {
		t.Fatalf("create blocking directory failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(localPath, "nested"), []byte("x"), 0o644); err != nil {
		t.Fatalf("create nested file failed: %v", err)
	}

	store := &fakeIndexStore{
		segments: map[int64]archiveindex.SegmentRecord{},
		retentionCandidates: []fakeRetentionCandidate{
			{
				Candidate: archiveindex.RetentionTransitionCandidate{
					SegmentID:    segmentID,
					RelativePath: relPath,
				},
				VerifiedAt: now.Add(-48 * time.Hour),
			},
		},
		storageObjects: map[int64][]archiveindex.StorageObjectRecord{
			segmentID: {
				{
					SegmentID:   segmentID,
					BackendName: "s3_primary",
					ObjectKey:   "stream-retention-delete-fail/" + relPath,
					State:       "active",
				},
			},
		},
	}
	backend := &fakeWritableBackend{name: "s3_primary"}
	provider := &fakeStoreProvider{stores: map[string]*fakeIndexStore{outputDir: store}}

	dispatcher, err := NewDispatcher([]archivestorage.WritableBackend{backend}, DispatcherOptions{
		WorkerCount:   1,
		SweepInterval: time.Hour,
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
		StreamUID:                  "stream-retention-delete-fail",
		OutputDir:                  outputDir,
		ArchiveOffloadBackend:      "s3_primary",
		ArchiveLocalRetentionHours: 24,
	})
	if err := dispatcher.Start(); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = dispatcher.Stop(2 * time.Second)
	})

	dispatcher.NotifySegmentEnqueued(SegmentEnqueuedEvent{
		StreamUID:     "stream-retention-delete-fail",
		OutputDir:     outputDir,
		TargetBackend: "s3_primary",
	})

	waitForCondition(t, 2*time.Second, func() bool {
		return store.RetentionListCalls() >= 1
	}, "retention candidate query")

	time.Sleep(200 * time.Millisecond)
	if store.RetentionTransitionCalls() != 0 {
		t.Fatalf("retention transition calls = %d, want 0 when local delete fails", store.RetentionTransitionCalls())
	}
	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("blocking path should remain present after failed delete, stat err=%v", err)
	}
}
