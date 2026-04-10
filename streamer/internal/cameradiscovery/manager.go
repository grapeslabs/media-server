package cameradiscovery

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"videostream/internal/cameradiscovery/netutil"
	"videostream/internal/logging"

	"github.com/google/uuid"
)

type Manager struct {
	cfg         ManagerConfig
	mu          sync.RWMutex
	scans       map[string]*ScanTask
	cancels     map[string]context.CancelFunc
	activeScans int
	stopCleanup chan struct{}
	stopOnce    sync.Once
	scanWG      sync.WaitGroup
}

func NewManager(cfg ManagerConfig) *Manager {
	normalizeManagerConfig(&cfg)
	m := &Manager{
		cfg:         cfg,
		scans:       make(map[string]*ScanTask),
		cancels:     make(map[string]context.CancelFunc),
		stopCleanup: make(chan struct{}),
	}
	m.restoreScans()
	return m
}

func normalizeManagerConfig(cfg *ManagerConfig) {
	if cfg.MaxHosts <= 0 {
		cfg.MaxHosts = 256
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 1
	}
	if cfg.HostWorkers <= 0 {
		cfg.HostWorkers = 64
	}
	if cfg.PortTimeout <= 0 {
		cfg.PortTimeout = 600 * time.Millisecond
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = 2500 * time.Millisecond
	}
	if cfg.ResultTTL <= 0 {
		cfg.ResultTTL = 24 * time.Hour
	}
	if cfg.CleanupEvery <= 0 {
		cfg.CleanupEvery = 30 * time.Minute
	}
	if len(cfg.CommonPorts) == 0 {
		cfg.CommonPorts = []int{80, 443, 554, 8000, 8080, 34567, 37777, 8554}
	}
	if strings.TrimSpace(cfg.ScreenshotBase) == "" {
		cfg.ScreenshotBase = "/api/v1/camera-scan/screenshot"
	}
}

func (m *Manager) StartCleanupWorker() {
	if m == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(m.cfg.CleanupEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				m.CleanupExpired()
			case <-m.stopCleanup:
				return
			}
		}
	}()
}

func (m *Manager) Stop() {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		close(m.stopCleanup)
		m.mu.Lock()
		cancels := make([]context.CancelFunc, 0, len(m.cancels))
		for id, cancel := range m.cancels {
			cancels = append(cancels, cancel)
			delete(m.cancels, id)
		}
		m.mu.Unlock()
		for _, cancel := range cancels {
			cancel()
		}
		m.scanWG.Wait()
	})
}

func (m *Manager) StartScan(networkRange string) (*ScanTask, error) {
	if m == nil {
		return nil, fmt.Errorf("manager is nil")
	}
	if !m.cfg.Enabled {
		return nil, ErrScanDisabled
	}
	hosts, err := netutil.ExpandNetworkRange(networkRange, m.cfg.MaxHosts, m.cfg.PrivateOnly)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if m.activeScans >= m.cfg.MaxConcurrent {
		m.mu.Unlock()
		return nil, ErrTooManyScans
	}
	scanID := "scan_" + uuid.NewString()
	startedAt := time.Now().UTC()
	task := &ScanTask{
		ScanID:       scanID,
		NetworkRange: strings.TrimSpace(networkRange),
		Status:       ScanStatusRunning,
		Progress:     0,
		StartedAt:    startedAt,
		Summary: Summary{
			HostsTotal: len(hosts),
		},
		Cameras:  []CameraResult{},
		Warnings: []string{},
	}
	m.scans[scanID] = task
	m.activeScans++
	ctx, cancel := context.WithCancel(context.Background())
	m.cancels[scanID] = cancel
	m.mu.Unlock()

	_ = saveScanAtomic(m.statusDir(), task)

	initialSnapshot := cloneTask(task)
	m.scanWG.Add(1)
	go m.executeScan(ctx, task, hosts)
	return initialSnapshot, nil
}

func (m *Manager) executeScan(ctx context.Context, task *ScanTask, hosts []netip.Addr) {
	defer m.scanWG.Done()
	lastPersist := time.Now().Add(-10 * time.Second)
	update := func(progress int, cameras []CameraResult, summary Summary, warnings []string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		t := m.scans[task.ScanID]
		if t == nil {
			return
		}
		if progress < 0 {
			progress = 0
		}
		if progress > 100 {
			progress = 100
		}
		t.Progress = progress
		t.Summary = summary
		t.Cameras = cameras
		t.Warnings = warnings
		if time.Since(lastPersist) >= time.Second || progress == 100 {
			_ = saveScanAtomic(m.statusDir(), t)
			lastPersist = time.Now()
		}
	}

	cameras, summary, warnings, err := runScan(ctx, m.cfg, task.ScanID, hosts, update)

	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.scans[task.ScanID]
	if t == nil {
		return
	}
	now := time.Now().UTC()
	t.FinishedAt = &now
	t.Cameras = cameras
	t.Summary = summary
	t.Warnings = warnings
	t.Progress = 100

	if ctx.Err() != nil {
		t.Status = ScanStatusCanceled
		t.Error = "canceled"
	} else if err != nil {
		t.Status = ScanStatusFailed
		t.Error = err.Error()
	} else {
		t.Status = ScanStatusCompleted
		t.Error = ""
	}

	if cancel := m.cancels[task.ScanID]; cancel != nil {
		cancel()
		delete(m.cancels, task.ScanID)
	}
	if m.activeScans > 0 {
		m.activeScans--
	}
	_ = saveScanAtomic(m.statusDir(), t)
}

func (m *Manager) GetScan(scanID string) (*ScanTask, error) {
	if m == nil {
		return nil, ErrScanNotFound
	}
	id := strings.TrimSpace(scanID)
	if id == "" {
		return nil, ErrScanNotFound
	}
	m.mu.RLock()
	task := m.scans[id]
	if task == nil {
		m.mu.RUnlock()
		return nil, ErrScanNotFound
	}
	out := cloneTask(task)
	m.mu.RUnlock()
	return out, nil
}

func (m *Manager) CancelScan(scanID string) error {
	if m == nil {
		return ErrScanNotFound
	}
	id := strings.TrimSpace(scanID)
	if id == "" {
		return ErrScanNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	task := m.scans[id]
	if task == nil {
		return ErrScanNotFound
	}
	if task.Status != ScanStatusRunning {
		return ErrScanNotRunning
	}
	cancel := m.cancels[id]
	if cancel == nil {
		return ErrScanNotRunning
	}
	cancel()
	return nil
}

func (m *Manager) ScreenshotPath(scanID string, cameraID string) (string, error) {
	if !isSafeResourceID(scanID) || !isSafeResourceID(cameraID) {
		return "", fmt.Errorf("invalid screenshot args")
	}
	path := filepath.Join(m.cfg.ScreenshotDir, scanID, cameraID+".jpg")
	clean := filepath.Clean(path)
	base := filepath.Clean(m.cfg.ScreenshotDir)
	rel, err := filepath.Rel(base, clean)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("invalid screenshot path")
	}
	return clean, nil
}

func isSafeResourceID(v string) bool {
	s := strings.TrimSpace(v)
	if s == "" {
		return false
	}
	if strings.Contains(s, "/") || strings.Contains(s, "\\") || strings.Contains(s, "..") {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		switch r {
		case '-', '_', '.':
			continue
		default:
			return false
		}
	}
	return true
}

func (m *Manager) CleanupExpired() {
	if m == nil {
		return
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, task := range m.scans {
		if task.Status == ScanStatusRunning {
			continue
		}
		if task.FinishedAt == nil {
			continue
		}
		if now.Sub(*task.FinishedAt) < m.cfg.ResultTTL {
			continue
		}
		delete(m.scans, id)
		deleteScanArtifacts(m.statusDir(), m.cfg.ScreenshotDir, id)
	}
}

func (m *Manager) restoreScans() {
	loaded, err := loadAllScans(m.statusDir())
	if err != nil {
		logging.Warnf("camera_scan.restore_err: %v", err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range loaded {
		if t == nil || strings.TrimSpace(t.ScanID) == "" {
			continue
		}
		if t.Status == ScanStatusRunning {
			t.Status = ScanStatusFailed
			t.Error = "interrupted by restart"
			now := time.Now().UTC()
			t.FinishedAt = &now
		}
		m.scans[t.ScanID] = t
	}
}

func (m *Manager) statusDir() string {
	return filepath.Join(m.cfg.StatusDir, "camera_scan")
}

func cloneTask(in *ScanTask) *ScanTask {
	if in == nil {
		return nil
	}
	out := *in
	out.Cameras = cloneCameras(in.Cameras)
	out.Warnings = cloneWarnings(in.Warnings)
	return &out
}

func (m *Manager) EnsureDirs() error {
	if err := os.MkdirAll(m.statusDir(), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(m.cfg.ScreenshotDir, 0o755); err != nil {
		return err
	}
	return nil
}
