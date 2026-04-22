package api

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"videostream/internal/apihelper"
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

func TestRemoveArchiveDirInBackgroundInternalUsesConfigSnapshotWhenProviderDrifts(t *testing.T) {
	tmpDir := t.TempDir()
	targetDir := filepath.Join(tmpDir, "stream-output")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() failed: %v", err)
	}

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
