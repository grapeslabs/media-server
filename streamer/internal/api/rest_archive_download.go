package api

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"videostream/internal/archive"
	"videostream/internal/config"
	"videostream/internal/logging"
	"videostream/internal/validation"
)

var (
	GlobalArchiveManager *archive.Manager
	archiveInitOnce      sync.Once
	archiveManagerMu     sync.RWMutex
)

func getArchiveManager() *archive.Manager {
	archiveManagerMu.RLock()
	mgr := GlobalArchiveManager
	archiveManagerMu.RUnlock()
	return mgr
}

func setArchiveManager(mgr *archive.Manager) {
	archiveManagerMu.Lock()
	GlobalArchiveManager = mgr
	archiveManagerMu.Unlock()
}

func EnsureArchiveManager() {
	if getArchiveManager() != nil {
		return
	}
	archiveInitOnce.Do(func() {
		cm := currentConfigManager()
		if cm == nil {
			logging.Critical("archive.init_err: GlobalConfigManager is nil")
			return
		}
		cfg := cm.GetConfig()
		if cfg == nil {
			logging.Critical("archive.init_err: GetConfig() returned nil")
			return
		}

		mgr := archive.NewManager(cfg)
		mgr.StartCleanupWorker()
		setArchiveManager(mgr)
		logging.Infof("archive.manager: initialized successfully")
	})
	if getArchiveManager() == nil {
		archiveManagerMu.Lock()
		archiveInitOnce = sync.Once{}
		archiveManagerMu.Unlock()
	}
}

func InitArchiveManager() {
	EnsureArchiveManager()
}

// ShutdownArchiveManager stops any running archive conversion processes.
func ShutdownArchiveManager() {
	archiveManagerMu.Lock()
	mgr := GlobalArchiveManager
	GlobalArchiveManager = nil
	archiveInitOnce = sync.Once{}
	archiveManagerMu.Unlock()
	if mgr == nil {
		return
	}
	mgr.StopAllProcesses()
}

// HandleArchiveAPI manages archive download, status, and file retrieval.
// rest is the path after /api/v1/stream/{uid}/archive/
func HandleArchiveAPI(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, rest string) {
	mgr := getArchiveManager()
	if mgr == nil {
		writeArchiveError(w, http.StatusInternalServerError, "archive manager not initialized")
		return
	}
	if sc == nil {
		writeArchiveError(w, http.StatusNotFound, "stream not found")
		return
	}
	if sc.ArchiveDisabled {
		writeArchiveError(w, http.StatusBadRequest, "archive disabled")
		return
	}

	rest = strings.Trim(rest, "/")
	if rest == "" {
		writeArchiveError(w, http.StatusNotFound, "not found")
		return
	}

	parts := strings.Split(rest, "/")
	action := parts[0]

	switch action {
	case "download":
		if len(parts) == 1 {
			handleCreateArchive(w, r, sc, mgr)
			return
		}
		if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
			writeArchiveError(w, http.StatusBadRequest, "request_id required")
			return
		}
		requestID := archive.NormalizeRequestID(parts[1])
		if !archive.IsValidRequestID(requestID) {
			writeArchiveError(w, http.StatusBadRequest, "Invalid request_id format")
			return
		}
		if r.Method == http.MethodDelete {
			handleDeleteArchive(w, sc, requestID, mgr)
			return
		}
		if r.Method == http.MethodGet {
			handleDownloadFile(w, r, sc, requestID, mgr)
			return
		}
		writeArchiveError(w, http.StatusMethodNotAllowed, "method not allowed")
		return

	case "status":
		if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
			writeArchiveError(w, http.StatusBadRequest, "request_id required")
			return
		}
		if r.Method != http.MethodGet {
			writeArchiveError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		handleGetStatus(w, sc, archive.NormalizeRequestID(parts[1]), mgr)
		return
	}

	writeArchiveError(w, http.StatusNotFound, "not found")
}

func handleCreateArchive(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, mgr *archive.Manager) {
	if r.Method != http.MethodPost {
		writeArchiveError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	start, end, err := parseArchiveRange(r)
	if err != nil {
		writeArchiveError(w, http.StatusBadRequest, err.Error())
		return
	}

	task, err := mgr.CreateTask(sc.StreamUID, start, end)
	if err != nil {
		logging.Errorf("archive.create_err: failed to create task for stream=%s: %v", sc.StreamUID, err)
		writeArchiveError(w, http.StatusInternalServerError, "failed to create task")
		return
	}
	logging.Infof("archive.create ok stream=%s request=%s remote=%s start=%s end=%s",
		sc.StreamUID, task.RequestID, r.RemoteAddr, start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))

	mgr.StartConversion(task, sc)

	writeArchiveJSON(w, http.StatusAccepted, map[string]string{
		"requestId": task.RequestID,
		"message":   "Archive creation started.",
		"expiresAt": formatExpiresAtValue(task.ExpiresAt),
	})
}

func handleGetStatus(w http.ResponseWriter, sc *config.StreamConfig, requestID string, mgr *archive.Manager) {
	if !archive.IsValidRequestID(requestID) {
		writeArchiveError(w, http.StatusBadRequest, "Invalid request_id format")
		return
	}

	task, ok := getScopedArchiveTask(sc, requestID, mgr)
	if !ok {
		writeArchiveJSON(w, http.StatusNotFound, map[string]string{
			"requestId": requestID,
			"status":    "NotFound",
		})
		return
	}

	if task.Status == archive.StatusCompleted {
		if _, statErr := os.Stat(task.Path); statErr != nil {
			mgr.UpdateTaskStatus(requestID, archive.StatusFailed, "Archive file missing")
			if updatedTask, reloadErr := mgr.GetTask(requestID); reloadErr == nil {
				task = updatedTask
			}
		}
	}

	resp := struct {
		RequestID string             `json:"requestId"`
		Status    archive.TaskStatus `json:"status"`
		ExpiresAt *string            `json:"expiresAt"`
		Error     *string            `json:"error"`
	}{
		RequestID: requestID,
		Status:    task.Status,
		ExpiresAt: formatExpiresAtPtr(task.ExpiresAt),
		Error:     task.Error,
	}

	writeArchiveJSON(w, http.StatusOK, resp)
}

func handleDownloadFile(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, requestID string, mgr *archive.Manager) {
	task, ok := getScopedArchiveTask(sc, requestID, mgr)
	if !ok {
		writeArchiveError(w, http.StatusNotFound, "task not found")
		return
	}

	if task.Status != archive.StatusCompleted {
		writeArchiveError(w, http.StatusBadRequest, "archive not ready")
		return
	}

	if _, err := os.Stat(task.Path); err != nil {
		writeArchiveError(w, http.StatusNotFound, "File not found")
		return
	}

	http.ServeFile(w, r, task.Path)
}

func handleDeleteArchive(w http.ResponseWriter, sc *config.StreamConfig, requestID string, mgr *archive.Manager) {
	if _, ok := getScopedArchiveTask(sc, requestID, mgr); !ok {
		writeArchiveError(w, http.StatusNotFound, "task not found")
		return
	}
	if err := mgr.DeleteTask(requestID); err != nil {
		logging.Errorf("archive.delete_err: failed for request=%s: %v", requestID, err)
		writeArchiveError(w, http.StatusInternalServerError, "failed to delete task")
		return
	}
	logging.Infof("archive.delete ok request=%s", requestID)
	w.WriteHeader(http.StatusNoContent)
}

func getScopedArchiveTask(sc *config.StreamConfig, requestID string, mgr *archive.Manager) (*archive.DownloadTask, bool) {
	task, err := mgr.GetTask(requestID)
	if err != nil {
		return nil, false
	}
	if sc == nil || task == nil || task.UID != sc.StreamUID {
		return nil, false
	}
	return task, true
}

func parseArchiveRange(r *http.Request) (time.Time, time.Time, error) {
	startTimeStr := r.URL.Query().Get("startTime")
	if startTimeStr == "" {
		startTimeStr = r.URL.Query().Get("start_time")
	}
	endTimeStr := r.URL.Query().Get("endTime")
	if endTimeStr == "" {
		endTimeStr = r.URL.Query().Get("end_time")
	}
	if startTimeStr == "" || endTimeStr == "" {
		return time.Time{}, time.Time{}, errArchive("startTime and endTime are required")
	}

	start, err := parseArchiveTime(startTimeStr)
	if err != nil {
		return time.Time{}, time.Time{}, errArchive("invalid startTime")
	}
	end, err := parseArchiveTime(endTimeStr)
	if err != nil {
		return time.Time{}, time.Time{}, errArchive("invalid endTime")
	}
	if !start.Before(end) {
		return time.Time{}, time.Time{}, errArchive("startTime must be before endTime")
	}
	return start, end, nil
}

func parseArchiveTime(raw string) (time.Time, error) {
	return validation.ParseArchiveTime(raw)
}

func formatExpiresAtValue(ts *time.Time) string {
	if ts == nil {
		return ""
	}
	return ts.UTC().Format(time.RFC3339)
}

func formatExpiresAtPtr(ts *time.Time) *string {
	if ts == nil {
		return nil
	}
	formatted := ts.UTC().Format(time.RFC3339)
	return &formatted
}

func writeArchiveJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeArchiveError(w http.ResponseWriter, status int, errMsg string) {
	writeArchiveJSON(w, status, map[string]string{"error": errMsg})
}

type errArchive string

func (e errArchive) Error() string {
	return string(e)
}
