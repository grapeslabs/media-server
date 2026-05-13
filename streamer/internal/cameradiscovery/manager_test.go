package cameradiscovery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"videostream/internal/cameradiscovery/netutil"
)

func newTestManager(t *testing.T, enabled bool) *Manager {
	t.Helper()
	base := t.TempDir()
	m := NewManager(ManagerConfig{
		Enabled:       enabled,
		StatusDir:     filepath.Join(base, "status"),
		ScreenshotDir: filepath.Join(base, "shots"),
		MaxHosts:      32,
		MaxConcurrent: 1,
		HostWorkers:   2,
		PortTimeout:   20 * time.Millisecond,
		ProbeTimeout:  50 * time.Millisecond,
		ResultTTL:     time.Minute,
		PrivateOnly:   false,
		CommonPorts:   []int{554, 8554, 80},
	})
	if err := m.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs() failed: %v", err)
	}
	return m
}

func TestManagerStartScanDisabled(t *testing.T) {
	m := newTestManager(t, false)
	_, err := m.StartScan("127.0.0.1")
	if !errors.Is(err, ErrScanDisabled) {
		t.Fatalf("expected ErrScanDisabled, got: %v", err)
	}
}

func TestManagerStartScanConcurrentLimit(t *testing.T) {
	m := newTestManager(t, true)

	m.mu.Lock()
	m.activeScans = 1
	m.mu.Unlock()

	_, err := m.StartScan("127.0.0.1")
	if !errors.Is(err, ErrTooManyScans) {
		t.Fatalf("expected ErrTooManyScans, got: %v", err)
	}
}

func TestManagerScreenshotPathValidation(t *testing.T) {
	m := newTestManager(t, true)

	p, err := m.ScreenshotPath("scan_123", "abc123")
	if err != nil {
		t.Fatalf("expected valid path, got err: %v", err)
	}
	if !filepath.IsAbs(p) {
		t.Fatalf("expected absolute path, got: %s", p)
	}

	if _, err := m.ScreenshotPath("scan_123", "../evil"); err == nil {
		t.Fatalf("expected error for traversal camera id")
	}
	if _, err := m.ScreenshotPath("scan/123", "cam1"); err == nil {
		t.Fatalf("expected error for invalid scan id")
	}
}

func TestManagerCleanupExpiredRemovesArtifacts(t *testing.T) {
	m := newTestManager(t, true)
	m.cfg.ResultTTL = time.Minute

	oldFinished := time.Now().UTC().Add(-2 * time.Minute)
	task := &ScanTask{
		ScanID:       "scan_old",
		NetworkRange: "127.0.0.1",
		Status:       ScanStatusCompleted,
		Progress:     100,
		StartedAt:    oldFinished.Add(-time.Minute),
		FinishedAt:   &oldFinished,
	}

	m.mu.Lock()
	m.scans[task.ScanID] = task
	m.mu.Unlock()

	if err := saveScanAtomic(m.statusDir(), task); err != nil {
		t.Fatalf("saveScanAtomic() failed: %v", err)
	}
	shotDir := filepath.Join(m.cfg.ScreenshotDir, task.ScanID)
	if err := os.MkdirAll(shotDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() failed: %v", err)
	}
	shotPath := filepath.Join(shotDir, "cam.jpg")
	if err := os.WriteFile(shotPath, []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile() failed: %v", err)
	}

	m.CleanupExpired()

	if _, err := m.GetScan(task.ScanID); !errors.Is(err, ErrScanNotFound) {
		t.Fatalf("expected scan removed from manager, got err: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.statusDir(), safeScanFilename(task.ScanID))); !os.IsNotExist(err) {
		t.Fatalf("expected status file removed, stat err: %v", err)
	}
	if _, err := os.Stat(shotDir); !os.IsNotExist(err) {
		t.Fatalf("expected screenshot dir removed, stat err: %v", err)
	}
}

func TestManagerRestoreRunningScanAsFailed(t *testing.T) {
	base := t.TempDir()
	statusRoot := filepath.Join(base, "status")
	if err := os.MkdirAll(filepath.Join(statusRoot, "camera_scan"), 0o755); err != nil {
		t.Fatalf("MkdirAll() failed: %v", err)
	}

	task := &ScanTask{
		ScanID:       "scan_restore",
		NetworkRange: "127.0.0.1",
		Status:       ScanStatusRunning,
		Progress:     25,
		StartedAt:    time.Now().UTC().Add(-time.Minute),
	}
	if err := saveScanAtomic(filepath.Join(statusRoot, "camera_scan"), task); err != nil {
		t.Fatalf("saveScanAtomic() failed: %v", err)
	}

	m := NewManager(ManagerConfig{
		Enabled:       true,
		StatusDir:     statusRoot,
		ScreenshotDir: filepath.Join(base, "shots"),
	})
	restored, err := m.GetScan("scan_restore")
	if err != nil {
		t.Fatalf("GetScan() failed: %v", err)
	}
	if restored.Status != ScanStatusFailed {
		t.Fatalf("expected restored status failed, got: %s", restored.Status)
	}
	if restored.FinishedAt == nil {
		t.Fatalf("expected finished_at set for restored interrupted scan")
	}
	if restored.Error == "" {
		t.Fatalf("expected restore error message")
	}
}

func TestManagerStopWaitsForScanWorkers(t *testing.T) {
	m := newTestManager(t, true)

	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.cancels["scan_stop_wait"] = cancel
	m.mu.Unlock()

	const workerDelay = 40 * time.Millisecond
	m.scanWG.Add(1)
	go func() {
		defer m.scanWG.Done()
		<-ctx.Done()
		time.Sleep(workerDelay)
	}()

	started := time.Now()
	m.Stop()
	elapsed := time.Since(started)

	if elapsed < workerDelay {
		t.Fatalf("Stop() returned too early: elapsed=%s expected_at_least=%s", elapsed, workerDelay)
	}
}

func TestNormalizeManagerConfigDefaultPorts(t *testing.T) {
	base := t.TempDir()
	m := NewManager(ManagerConfig{
		Enabled:       true,
		StatusDir:     filepath.Join(base, "status"),
		ScreenshotDir: filepath.Join(base, "shots"),
		CommonPorts:   nil,
	})
	defer m.Stop()

	required := []int{80, 443, 554, 8000, 8080, 34567, 37777}
	for _, p := range required {
		if !netutil.HasPort(m.cfg.CommonPorts, p) {
			t.Fatalf("expected default common ports to include %d, got %v", p, m.cfg.CommonPorts)
		}
	}
}
