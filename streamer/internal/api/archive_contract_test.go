package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
	"videostream/internal/apihelper"
	"videostream/internal/archive"
	"videostream/internal/config"
)

func setupArchiveContractEnv(t *testing.T) func() {
	t.Helper()

	prevCfgMgr := apihelper.GlobalConfigManager
	prevArchiveMgr := getArchiveManager()

	base := t.TempDir()
	cfg := &config.Config{
		Streams: []config.StreamConfig{
			{
				StreamUID: "stream_exists",
				OutputDir: filepath.Join(base, "hls", "stream_exists"),
			},
			{
				StreamUID: "stream_other",
				OutputDir: filepath.Join(base, "hls", "stream_other"),
			},
		},
		BaseArchiveDir:  filepath.Join(base, "hls"),
		ArchiveDir:      filepath.Join(base, "archive"),
		StatusFileDir:   filepath.Join(base, "status"),
		ArchiveLifetime: 30,
	}

	if err := apihelper.InitConfigManager(filepath.Join(base, "config.toml"), cfg); err != nil {
		t.Fatalf("InitConfigManager() failed: %v", err)
	}
	setArchiveManager(archive.NewManager(cfg))

	return func() {
		setArchiveManager(prevArchiveMgr)
		apihelper.GlobalConfigManager = prevCfgMgr
	}
}

func TestArchiveCreateReturns404ForUnknownStream(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/stream/stream_missing/archive/download?startTime=2026-03-22T10:00:00Z&endTime=2026-03-22T10:05:00Z",
		nil,
	)
	rr := httptest.NewRecorder()
	handleStreamHLS(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestArchiveStatusReturns400ForInvalidRequestID(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/stream/stream_exists/archive/status/invalid",
		nil,
	)
	rr := httptest.NewRecorder()
	handleStreamHLS(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestArchiveDeleteReturns400ForInvalidRequestID(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	req := httptest.NewRequest(
		http.MethodDelete,
		"/api/v1/stream/stream_exists/archive/download/invalid",
		nil,
	)
	rr := httptest.NewRecorder()
	handleStreamHLS(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestArchiveStatusIsScopedByStreamUID(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	task, err := getArchiveManager().CreateTask("stream_exists", time.Now().Add(-2*time.Minute), time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/stream/stream_other/archive/status/"+task.RequestID,
		nil,
	)
	rr := httptest.NewRecorder()
	handleStreamHLS(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-stream status, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestArchiveDownloadIsScopedByStreamUID(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	task, err := getArchiveManager().CreateTask("stream_exists", time.Now().Add(-2*time.Minute), time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/stream/stream_other/archive/download/"+task.RequestID,
		nil,
	)
	rr := httptest.NewRecorder()
	handleStreamHLS(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-stream download, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestArchiveDeleteIsScopedByStreamUID(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	task, err := getArchiveManager().CreateTask("stream_exists", time.Now().Add(-2*time.Minute), time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	req := httptest.NewRequest(
		http.MethodDelete,
		"/api/v1/stream/stream_other/archive/download/"+task.RequestID,
		nil,
	)
	rr := httptest.NewRecorder()
	handleStreamHLS(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-stream delete, got %d body=%s", rr.Code, rr.Body.String())
	}
	if _, getErr := getArchiveManager().GetTask(task.RequestID); getErr != nil {
		t.Fatalf("task must remain after denied cross-stream delete: %v", getErr)
	}
}

func TestArchiveManagerCanReinitializeAfterShutdown(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()
	defer ShutdownArchiveManager()

	if getArchiveManager() == nil {
		t.Fatalf("archive manager must be initialized for test")
	}

	ShutdownArchiveManager()
	if getArchiveManager() != nil {
		t.Fatalf("archive manager must be cleared after shutdown")
	}

	EnsureArchiveManager()
	if getArchiveManager() == nil {
		t.Fatalf("archive manager must reinitialize after shutdown")
	}
}
