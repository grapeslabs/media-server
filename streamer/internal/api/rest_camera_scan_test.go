package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"videostream/internal/apihelper"
	"videostream/internal/cameradiscovery"
	"videostream/internal/config"
)

func newCameraScanTestManager(t *testing.T) *cameradiscovery.Manager {
	t.Helper()
	base := t.TempDir()
	m := cameradiscovery.NewManager(cameradiscovery.ManagerConfig{
		Enabled:       true,
		StatusDir:     filepath.Join(base, "status"),
		ScreenshotDir: filepath.Join(base, "shots"),
		MaxHosts:      16,
		MaxConcurrent: 1,
		HostWorkers:   1,
		PortTimeout:   10 * time.Millisecond,
		ProbeTimeout:  30 * time.Millisecond,
		ResultTTL:     time.Hour,
		PrivateOnly:   false,
		CommonPorts:   []int{554},
	})
	if err := m.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs() failed: %v", err)
	}
	return m
}

func TestHandleCameraScanStartAndStatus(t *testing.T) {
	m := newCameraScanTestManager(t)
	defer m.Stop()

	prev := getCameraScanManager()
	setCameraScanManager(m)
	defer setCameraScanManager(prev)

	body := []byte(`{"networkRange":"127.0.0.1"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/camera-scan/start", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	handleCameraScanStart(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", rr.Code, rr.Body.String())
	}

	var startResp struct {
		Status string `json:"status"`
		Data   struct {
			ScanID   string `json:"scanId"`
			Status   string `json:"status"`
			Progress int    `json:"progress"`
		} `json:"data"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("unmarshal start response failed: %v", err)
	}
	if startResp.Status != "ok" || startResp.Data.ScanID == "" {
		t.Fatalf("unexpected start response: %s", rr.Body.String())
	}

	statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/camera-scan/status?scan_id="+startResp.Data.ScanID, nil)
	statusRR := httptest.NewRecorder()
	handleCameraScanStatus(statusRR, statusReq)
	if statusRR.Code != http.StatusOK {
		t.Fatalf("status endpoint code=%d body=%s", statusRR.Code, statusRR.Body.String())
	}
}

func TestHandleCameraScanStartInvalidRange(t *testing.T) {
	m := newCameraScanTestManager(t)
	defer m.Stop()

	prev := getCameraScanManager()
	setCameraScanManager(m)
	defer setCameraScanManager(prev)

	body := []byte(`{"networkRange":"999.999.999.999"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/camera-scan/start", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	handleCameraScanStart(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestHandleCameraScanCancelUnknown(t *testing.T) {
	m := newCameraScanTestManager(t)
	defer m.Stop()

	prev := getCameraScanManager()
	setCameraScanManager(m)
	defer setCameraScanManager(prev)

	body := []byte(`{"scan_id":"scan_missing"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/camera-scan/cancel", bytes.NewReader(body))
	rr := httptest.NewRecorder()
	handleCameraScanCancel(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestHandleCameraScanScreenshotNotFound(t *testing.T) {
	m := newCameraScanTestManager(t)
	defer m.Stop()

	prev := getCameraScanManager()
	setCameraScanManager(m)
	defer setCameraScanManager(prev)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/camera-scan/screenshot?scan_id=scan1&camera_id=cam1", nil)
	rr := httptest.NewRecorder()
	handleCameraScanScreenshot(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestHandleCameraScanStatusDuringShutdown(t *testing.T) {
	m := newCameraScanTestManager(t)
	defer m.Stop()

	prev := getCameraScanManager()
	setCameraScanManager(m)
	defer setCameraScanManager(prev)
	defer ShutdownCameraScanManager()

	task, err := m.StartScan("127.0.0.1")
	if err != nil {
		t.Fatalf("StartScan() failed: %v", err)
	}

	const requests = 64
	var wg sync.WaitGroup
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/camera-scan/status?scan_id="+task.ScanID, nil)
			rr := httptest.NewRecorder()
			handleCameraScanStatus(rr, req)

			switch rr.Code {
			case http.StatusOK, http.StatusNotFound, http.StatusInternalServerError:
				// Allowed outcomes while manager shutdown races with request handling.
			default:
				t.Errorf("unexpected status code during shutdown race: %d body=%s", rr.Code, rr.Body.String())
			}
		}()
	}

	ShutdownCameraScanManager()
	wg.Wait()
}

func TestCameraScanManagerCanReinitializeAfterShutdown(t *testing.T) {
	prevCfgMgr := apihelper.GlobalConfigManager
	base := t.TempDir()
	cfg := &config.Config{
		StatusFileDir:             filepath.Join(base, "status"),
		CameraScanScreenshotDir:   filepath.Join(base, "screenshots"),
		CameraScanEnabled:         true,
		CameraScanMaxHosts:        16,
		CameraScanMaxConcurrent:   1,
		CameraScanHostWorkers:     1,
		CameraScanCommonPorts:     []int{554},
		CameraScanPrivateOnly:     false,
		CameraScanResultTTLMin:    60,
	}
	if err := apihelper.InitConfigManager(filepath.Join(base, "config.toml"), cfg); err != nil {
		t.Fatalf("InitConfigManager() failed: %v", err)
	}
	defer func() {
		apihelper.GlobalConfigManager = prevCfgMgr
		ShutdownCameraScanManager()
	}()

	EnsureCameraScanManager()
	if getCameraScanManager() == nil {
		t.Fatalf("camera scan manager must initialize")
	}

	ShutdownCameraScanManager()
	if getCameraScanManager() != nil {
		t.Fatalf("camera scan manager must be cleared after shutdown")
	}

	EnsureCameraScanManager()
	if getCameraScanManager() == nil {
		t.Fatalf("camera scan manager must reinitialize after shutdown")
	}
}
