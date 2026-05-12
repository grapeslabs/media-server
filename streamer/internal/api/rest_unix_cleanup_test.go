package api

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"videostream/internal/apihelper"
	"videostream/internal/archiveindex"
	"videostream/internal/config"
)

type archiveRemovalTestConfigManager struct {
	cfg *config.Config
}

func (m *archiveRemovalTestConfigManager) GetConfig() *config.Config {
	if m == nil || m.cfg == nil {
		return nil
	}
	cpy := *m.cfg
	cpy.Streams = append([]config.StreamConfig(nil), m.cfg.Streams...)
	cpy.StorageBackends = append([]config.StorageBackendConfig(nil), m.cfg.StorageBackends...)
	return &cpy
}

func (m *archiveRemovalTestConfigManager) SaveStream(sc config.StreamConfig, mode apihelper.StreamSaveMode) (bool, config.StreamConfig, error) {
	return false, config.StreamConfig{}, nil
}

func (m *archiveRemovalTestConfigManager) SaveToDisk() error { return nil }

func (m *archiveRemovalTestConfigManager) IsStreamExists(uid string) bool { return false }

func (m *archiveRemovalTestConfigManager) FindStreamByUID(uid string) (config.StreamConfig, bool) {
	return config.StreamConfig{}, false
}

func (m *archiveRemovalTestConfigManager) CurrentStreamRevision(uid string) uint64 { return 0 }

func (m *archiveRemovalTestConfigManager) RemoveStream(uid string) bool { return false }

type archiveRemovalTestStreamFactory struct {
	mu        sync.Mutex
	calls     int
	activeFor int
}

func (f *archiveRemovalTestStreamFactory) RemoveCompletely(uid string) bool { return true }

func (f *archiveRemovalTestStreamFactory) IsRunnerActive(uid string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.calls <= f.activeFor
}

type deferredStopTestStreamFactory struct {
	mu          sync.Mutex
	removeCalls int
}

func (f *deferredStopTestStreamFactory) RemoveCompletely(uid string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeCalls++
	return f.removeCalls >= 2
}

func (f *deferredStopTestStreamFactory) IsRunnerActive(uid string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.removeCalls < 2
}

func createIndexedArchiveDir(t *testing.T, outputDir string) {
	t.Helper()

	idx, err := archiveindex.Acquire(outputDir)
	if err != nil {
		t.Fatalf("archiveindex.Acquire() failed: %v", err)
	}
	defer func() {
		if releaseErr := archiveindex.Release(outputDir); releaseErr != nil {
			t.Fatalf("archiveindex.Release() failed: %v", releaseErr)
		}
	}()

	relPath := filepath.ToSlash(filepath.Join("2026", "04", "12", "segment.ts"))
	segmentPath := filepath.Join(outputDir, "2026", "04", "12", "segment.ts")
	if err := os.MkdirAll(filepath.Dir(segmentPath), 0o755); err != nil {
		t.Fatalf("MkdirAll(segment dir) failed: %v", err)
	}
	if err := os.WriteFile(segmentPath, []byte("segment"), 0o644); err != nil {
		t.Fatalf("WriteFile(segment) failed: %v", err)
	}

	start := time.Now().Add(-time.Minute).UTC()
	end := start.Add(10 * time.Second)
	if _, err := idx.InsertSegmentLocal(context.Background(), archiveindex.SegmentInsert{
		StartTime:    start,
		EndTime:      end,
		DurationMS:   end.Sub(start).Milliseconds(),
		RelativePath: relPath,
		SizeBytes:    7,
		StorageState: "local",
	}); err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
}

func TestRemoveArchiveDirInBackgroundInternalUsesConfigSnapshotWhenProviderDrifts(t *testing.T) {
	tmpDir := t.TempDir()
	targetDir := filepath.Join(tmpDir, "stream-output")
	createIndexedArchiveDir(t, targetDir)

	cm := &archiveRemovalTestConfigManager{
		cfg: &config.Config{
			Streams: []config.StreamConfig{
				{
					StreamUID: "other-stream",
					OutputDir: filepath.Join(tmpDir, "other-output"),
				},
			},
		},
	}
	cmCalls := 0
	restoreConfig := setConfigManagerProviderForTest(func() configManager {
		cmCalls++
		if cmCalls == 1 {
			return cm
		}
		return nil
	})
	defer restoreConfig()

	factory := &archiveRemovalTestStreamFactory{activeFor: 1}
	restoreFactory := setStreamFactoryProviderForTest(func() streamFactory { return factory })
	defer restoreFactory()

	prevDelay := archiveRemovalRetryDelay
	prevStableChecks := archiveRemovalStableChecksRequired
	archiveRemovalRetryDelay = time.Millisecond
	archiveRemovalStableChecksRequired = 1
	t.Cleanup(func() {
		archiveRemovalRetryDelay = prevDelay
		archiveRemovalStableChecksRequired = prevStableChecks
	})

	removeArchiveDirInBackgroundInternal("stream-uid", targetDir, true)

	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("target dir must be removed after config provider drift, stat err=%v", err)
	}
}

func TestRemoveArchiveDirForDeletedStreamSkipsNonManagedResidualFiles(t *testing.T) {
	targetDir := filepath.Join(t.TempDir(), "stream-output")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("WriteFile() failed: %v", err)
	}

	removed, skipped, err := removeArchiveDirForDeletedStream("stream-uid", targetDir, &config.Config{})
	if err != nil {
		t.Fatalf("removeArchiveDirForDeletedStream() failed: %v", err)
	}
	if removed {
		t.Fatalf("removeArchiveDirForDeletedStream() must not report root removed when unmanaged files remain")
	}
	if !skipped {
		t.Fatalf("removeArchiveDirForDeletedStream() must stop retrying when unmanaged files remain")
	}
	if _, err := os.Stat(filepath.Join(targetDir, "keep.txt")); err != nil {
		t.Fatalf("residual file must remain, stat err=%v", err)
	}
}

func TestRemoveArchiveDirForDeletedStreamRemovesManagedResidualFiles(t *testing.T) {
	targetDir := filepath.Join(t.TempDir(), "stream-output")
	hourDir := filepath.Join(targetDir, "2026", "05", "10", "18")
	if err := os.MkdirAll(hourDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() failed: %v", err)
	}
	files := []string{
		filepath.Join(targetDir, "archive.db-wal"),
		filepath.Join(targetDir, "archive.db-shm"),
		filepath.Join(hourDir, "segment_2026-05-10_18-07-00.ts"),
		filepath.Join(hourDir, "segment_2026-05-10_18-07-01.ts.tmp"),
	}
	for _, path := range files {
		if err := os.WriteFile(path, []byte("managed"), 0o644); err != nil {
			t.Fatalf("WriteFile(%q) failed: %v", path, err)
		}
	}

	removed, skipped, err := removeArchiveDirForDeletedStream("stream-uid", targetDir, &config.Config{})
	if err != nil {
		t.Fatalf("removeArchiveDirForDeletedStream() failed: %v", err)
	}
	if !removed {
		t.Fatalf("removeArchiveDirForDeletedStream() must report removal")
	}
	if skipped {
		t.Fatalf("removeArchiveDirForDeletedStream() must not skip managed residuals")
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("target dir must be removed, stat err=%v", err)
	}
}

func TestContinueRemovingStreamInBackgroundRetriesTimedOutStop(t *testing.T) {
	restoreConfig := setConfigManagerProviderForTest(func() configManager {
		return &archiveRemovalTestConfigManager{cfg: &config.Config{}}
	})
	defer restoreConfig()

	factory := &deferredStopTestStreamFactory{}
	restoreFactory := setStreamFactoryProviderForTest(func() streamFactory { return factory })
	defer restoreFactory()

	prevDelay := deferredStopRetryDelay
	prevAttempts := deferredStopMaxAttempts
	deferredStopRetryDelay = time.Millisecond
	deferredStopMaxAttempts = 4
	t.Cleanup(func() {
		deferredStopRetryDelay = prevDelay
		deferredStopMaxAttempts = prevAttempts
	})

	continueRemovingStreamInBackground("stream-uid")

	factory.mu.Lock()
	removeCalls := factory.removeCalls
	factory.mu.Unlock()
	if removeCalls != 2 {
		t.Fatalf("deferred stop must retry until success, got removeCalls=%d", removeCalls)
	}
}

func TestStartRESTUnixAPIFailsForExistingNonSocketPath(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "api.sock")
	if err := os.WriteFile(socketPath, []byte("not-a-socket"), 0o644); err != nil {
		t.Fatalf("WriteFile() failed: %v", err)
	}

	if err := StartRESTUnixAPI(socketPath); err == nil {
		t.Fatalf("StartRESTUnixAPI() must fail for existing non-socket path")
	}
}

func TestStartRESTTCPAPIResetsStateOnShutdown(t *testing.T) {
	ShutdownRESTAPI(time.Second)
	if err := StartRESTTCPAPI("127.0.0.1:0"); err != nil {
		t.Fatalf("StartRESTTCPAPI(first) failed: %v", err)
	}

	restMu.Lock()
	server := restTCPServer
	restMu.Unlock()
	if server == nil {
		t.Fatalf("restTCPServer must be initialized")
	}
	if server.ReadHeaderTimeout != restReadHeaderTimeout {
		t.Fatalf("ReadHeaderTimeout mismatch: got=%s want=%s", server.ReadHeaderTimeout, restReadHeaderTimeout)
	}
	if server.IdleTimeout != restIdleTimeout {
		t.Fatalf("IdleTimeout mismatch: got=%s want=%s", server.IdleTimeout, restIdleTimeout)
	}
	if server.MaxHeaderBytes != restMaxHeaderBytes {
		t.Fatalf("MaxHeaderBytes mismatch: got=%d want=%d", server.MaxHeaderBytes, restMaxHeaderBytes)
	}

	ShutdownRESTAPI(time.Second)

	restMu.Lock()
	server = restTCPServer
	restMu.Unlock()
	if server != nil {
		t.Fatalf("restTCPServer must be cleared after shutdown")
	}

	if err := StartRESTTCPAPI("127.0.0.1:0"); err != nil {
		t.Fatalf("StartRESTTCPAPI(second) failed after shutdown: %v", err)
	}
	ShutdownRESTAPI(time.Second)
}
