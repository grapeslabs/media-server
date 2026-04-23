package api

import (
	"errors"
	"net/http"
	"os"
	"sync"
	"time"

	"videostream/internal/cameradiscovery"
	"videostream/internal/logging"
)

var (
	GlobalCameraScanManager *cameradiscovery.Manager
	cameraScanInitOnce      sync.Once
	cameraScanManagerMu     sync.RWMutex
)

func getCameraScanManager() *cameradiscovery.Manager {
	cameraScanManagerMu.RLock()
	mgr := GlobalCameraScanManager
	cameraScanManagerMu.RUnlock()
	return mgr
}

func setCameraScanManager(mgr *cameradiscovery.Manager) {
	cameraScanManagerMu.Lock()
	GlobalCameraScanManager = mgr
	cameraScanManagerMu.Unlock()
}

func ensureCameraScanManager() *cameradiscovery.Manager {
	mgr := getCameraScanManager()
	if mgr != nil {
		return mgr
	}
	EnsureCameraScanManager()
	return getCameraScanManager()
}

func EnsureCameraScanManager() {
	if getCameraScanManager() != nil {
		return
	}
	cameraScanInitOnce.Do(func() {
		// Hard defaults: camera-scan API should stay operational even if optional
		// camera_scan_* fields are absent in config.
		mcfg := cameradiscovery.ManagerConfig{
			Enabled:        true,
			StatusDir:      "/var/www/status",
			ScreenshotDir:  "/var/www/status/camera_scan/screenshots",
			MaxHosts:       256,
			MaxConcurrent:  1,
			HostWorkers:    64,
			PortTimeout:    600 * time.Millisecond,
			ProbeTimeout:   2500 * time.Millisecond,
			ResultTTL:      24 * time.Hour,
			PrivateOnly:    false,
			CommonPorts:    []int{80, 443, 554, 8000, 8080, 34567, 37777, 8554},
			CleanupEvery:   30 * time.Minute,
			ScreenshotBase: "/api/v1/camera-scan/screenshot",
		}

		cm := currentConfigManager()
		if cm == nil {
			logging.Warn("camera_scan.init_warn: GlobalConfigManager is nil, using defaults")
		} else if cfg := cm.GetConfig(); cfg == nil {
			logging.Warn("camera_scan.init_warn: GetConfig() returned nil, using defaults")
		} else {
			mcfg.Enabled = cfg.CameraScanEnabled
			mcfg.StatusDir = cfg.StatusFileDir
			mcfg.ScreenshotDir = cfg.CameraScanScreenshotDir
			mcfg.MaxHosts = cfg.CameraScanMaxHosts
			mcfg.MaxConcurrent = cfg.CameraScanMaxConcurrent
			mcfg.HostWorkers = cfg.CameraScanHostWorkers
			mcfg.PortTimeout = cfg.CameraScanPortTimeout()
			mcfg.ProbeTimeout = cfg.CameraScanProbeTimeout()
			mcfg.ResultTTL = cfg.CameraScanResultTTL()
			mcfg.PrivateOnly = cfg.CameraScanPrivateOnly
			mcfg.CommonPorts = append([]int(nil), cfg.CameraScanCommonPorts...)
			mcfg.CleanupEvery = cfg.CameraScanCleanupEvery()
		}

		mgr := cameradiscovery.NewManager(mcfg)
		if err := mgr.EnsureDirs(); err != nil {
			logging.Errorf("camera_scan.init_dirs_err: %v", err)
		}
		mgr.StartCleanupWorker()
		setCameraScanManager(mgr)
		logging.Infof("camera_scan.manager: initialized successfully")
	})
	if getCameraScanManager() == nil {
		cameraScanManagerMu.Lock()
		cameraScanInitOnce = sync.Once{}
		cameraScanManagerMu.Unlock()
	}
}

func InitCameraScanManager() {
	EnsureCameraScanManager()
}

func ShutdownCameraScanManager() {
	cameraScanManagerMu.Lock()
	mgr := GlobalCameraScanManager
	GlobalCameraScanManager = nil
	cameraScanInitOnce = sync.Once{}
	cameraScanManagerMu.Unlock()
	if mgr == nil {
		return
	}
	mgr.Stop()
}

func registerCameraScanHandlers(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/camera-scan/start", withManagementAPILogging(handleCameraScanStart))
	mux.HandleFunc("/api/v1/camera-scan/status", withManagementAPILogging(handleCameraScanStatus))
	mux.HandleFunc("/api/v1/camera-scan/results", withManagementAPILogging(handleCameraScanResults))
	mux.HandleFunc("/api/v1/camera-scan/cancel", withManagementAPILogging(handleCameraScanCancel))
	mux.HandleFunc("/api/v1/camera-scan/screenshot", withManagementAPILogging(handleCameraScanScreenshot))
}

func handleCameraScanStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	mgr := ensureCameraScanManager()
	if mgr == nil {
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "camera scan manager not initialized"})
		return
	}
	var in struct {
		NetworkRange string `json:"networkRange"`
	}
	if err := readJSONBody(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid json: " + err.Error()})
		return
	}
	task, err := mgr.StartScan(in.NetworkRange)
	if err != nil {
		switch {
		case errors.Is(err, cameradiscovery.ErrTooManyScans):
			writeJSON(w, http.StatusTooManyRequests, apiResponse{Status: "error", Error: err.Error()})
		case errors.Is(err, cameradiscovery.ErrScanDisabled):
			writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: err.Error()})
		case errors.Is(err, cameradiscovery.ErrInvalidRange):
			writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: err.Error()})
		}
		return
	}
	writeJSON(w, http.StatusOK, apiResponse{
		Status: "ok",
		Data: map[string]interface{}{
			"scanId":   task.ScanID,
			"status":   task.Status,
			"progress": task.Progress,
		},
	})
}

func handleCameraScanStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	mgr := ensureCameraScanManager()
	if mgr == nil {
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "camera scan manager not initialized"})
		return
	}
	scanID := r.URL.Query().Get("scan_id")
	task, err := mgr.GetScan(scanID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "scan not found"})
		return
	}
	writeJSON(w, http.StatusOK, apiResponse{
		Status: "ok",
		Data: map[string]interface{}{
			"scanId":     task.ScanID,
			"status":     task.Status,
			"progress":   task.Progress,
			"startedAt":  task.StartedAt,
			"finishedAt": task.FinishedAt,
			"summary":    task.Summary,
			"error":      task.Error,
		},
	})
}

func handleCameraScanResults(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	mgr := ensureCameraScanManager()
	if mgr == nil {
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "camera scan manager not initialized"})
		return
	}
	scanID := r.URL.Query().Get("scan_id")
	task, err := mgr.GetScan(scanID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "scan not found"})
		return
	}
	writeJSON(w, http.StatusOK, apiResponse{
		Status: "ok",
		Data: map[string]interface{}{
			"scanId":   task.ScanID,
			"status":   task.Status,
			"progress": task.Progress,
			"summary":  task.Summary,
			"cameras":  task.Cameras,
			"warnings": task.Warnings,
		},
	})
}

func handleCameraScanCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	mgr := ensureCameraScanManager()
	if mgr == nil {
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "camera scan manager not initialized"})
		return
	}
	var in struct {
		ScanID string `json:"scan_id"`
	}
	if err := readJSONBody(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid json: " + err.Error()})
		return
	}
	err := mgr.CancelScan(in.ScanID)
	if err != nil {
		switch {
		case errors.Is(err, cameradiscovery.ErrScanNotFound):
			writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "scan not found"})
		case errors.Is(err, cameradiscovery.ErrScanNotRunning):
			writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "scan is not running"})
		default:
			writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: err.Error()})
		}
		return
	}
	writeJSON(w, http.StatusOK, apiResponse{Status: "ok"})
}

func handleCameraScanScreenshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	mgr := ensureCameraScanManager()
	if mgr == nil {
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "camera scan manager not initialized"})
		return
	}
	scanID := r.URL.Query().Get("scan_id")
	cameraID := r.URL.Query().Get("camera_id")
	path, err := mgr.ScreenshotPath(scanID, cameraID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "not found"})
		return
	}
	if _, err := os.Stat(path); err != nil {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "not found"})
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, path)
}
