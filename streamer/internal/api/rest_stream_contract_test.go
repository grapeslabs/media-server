package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"videostream/internal/apihelper"
	"videostream/internal/config"
)

func setupStreamContractEnv(t *testing.T) (http.Handler, func()) {
	t.Helper()

	prevCfgMgr := apihelper.GlobalConfigManager

	base := t.TempDir()
	cfg := &config.Config{
		BaseArchiveDir: "/tmp/media_server_api_tests",
		ArchiveDir:     filepath.Join(base, "archive"),
		StatusFileDir:  filepath.Join(base, "status"),
		Streams: []config.StreamConfig{
			{
				StreamUID:       "stream_exists",
				InputURL:        "rtsp://example.com/live",
				SegmentDuration: 10,
				EnableRTSP:      true,
				MountPath:       "existing",
			},
		},
	}

	if err := apihelper.InitConfigManager(filepath.Join(base, "config.toml"), cfg); err != nil {
		t.Fatalf("InitConfigManager() failed: %v", err)
	}

	mux := http.NewServeMux()
	registerHandlers(mux)

	return mux, func() {
		apihelper.GlobalConfigManager = prevCfgMgr
	}
}

func performJSONRequest(t *testing.T, handler http.Handler, method, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	reader := bytes.NewReader(body)
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func addTestStream(t *testing.T, handler http.Handler, uid, mount string) {
	t.Helper()
	payload := map[string]interface{}{
		"stream_uid":       uid,
		"url":              "rtsp://example.com/" + uid,
		"enable_hls":       false,
		"enable_rtsp":      true,
		"mount_path":       mount,
		"depthHours":       1,
		"segment_duration": 10,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal add payload failed: %v", err)
	}
	rr := performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/add", data)
	if rr.Code != http.StatusOK {
		t.Fatalf("add stream %s failed: status=%d body=%s", uid, rr.Code, rr.Body.String())
	}
}

func TestStreamListAndGetContract(t *testing.T) {
	handler, cleanup := setupStreamContractEnv(t)
	defer cleanup()

	rr := performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/list", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}

	var listResp struct {
		Status string `json:"status"`
		Data   struct {
			Count int `json:"count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list response failed: %v body=%s", err, rr.Body.String())
	}
	if listResp.Status != "ok" || listResp.Data.Count != 1 {
		t.Fatalf("unexpected list response: %s", rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/list", []byte(`{}`))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("list method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get", nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("get without uid expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get?stream_uid=missing", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("get missing expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get?stream_uid=stream_exists", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get existing expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestStreamListReturns500WhenConfigManagerUnavailable(t *testing.T) {
	restore := setConfigManagerProviderForTest(func() configManager { return nil })
	defer restore()

	mux := http.NewServeMux()
	registerHandlers(mux)

	rr := performJSONRequest(t, mux, http.MethodGet, "/api/v1/stream/list", nil)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("list without config manager expected 500, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestStreamAddAndUpdateContract(t *testing.T) {
	handler, cleanup := setupStreamContractEnv(t)
	defer cleanup()

	rr := performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/add", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("add method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/add", []byte(`{"stream_uid":"s"`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("add invalid json expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/add", []byte(`{
		"stream_uid":"stream_new",
		"url":"rtsp://example.com/new",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new",
		"unknown_field":"x"
	}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("add unknown field expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	addTestStream(t, handler, "stream_new", "/new")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/add", []byte(`{
		"stream_uid":"stream_new",
		"url":"rtsp://example.com/new2",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new2"
	}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("add duplicate expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/update", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("update method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/update", []byte(`{"stream_uid":"s"`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("update invalid json expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/update", []byte(`{
		"stream_uid":"stream_new",
		"url":"rtsp://example.com/new",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new",
		"unknown_field":"x"
	}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("update unknown field expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/update", []byte(`{
		"url":"rtsp://example.com/new",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new"
	}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("update missing uid expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/update", []byte(`{
		"stream_uid":"stream_missing",
		"url":"rtsp://example.com/missing",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/missing"
	}`))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("update missing stream expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/update", []byte(`{
		"stream_uid":"stream_new",
		"url":"rtsp://example.com/new-updated",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new-updated"
	}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("update existing expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestStreamPauseResumeDeleteContract(t *testing.T) {
	handler, cleanup := setupStreamContractEnv(t)
	defer cleanup()

	rr := performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/pause", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("pause method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{"stream_uid":"s"`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("pause invalid json expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{"stream_uid":"stream_exists","unknown":"x"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("pause unknown field expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("pause missing uid expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{"stream_uid":"stream_missing"}`))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("pause missing stream expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{"stream_uid":"stream_exists"}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("pause existing expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/resume", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("resume method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/resume", []byte(`{"stream_uid":"stream_exists","unknown":"x"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("resume unknown field expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/resume", []byte(`{"stream_uid":"stream_missing"}`))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("resume missing stream expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/resume", []byte(`{"stream_uid":"stream_exists"}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("resume existing expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/del", []byte(`{"stream_uid":"stream_exists"}`))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("delete method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del", nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("delete missing uid expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del", []byte(`{"stream_uid":"stream_exists"`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("delete invalid json expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del", []byte(`{"stream_uid":"stream_exists","unknown":"x"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("delete unknown field expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del?stream_uid=stream_missing", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("delete missing stream expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}

	addTestStream(t, handler, "stream_del", "/to-delete")

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del?stream_uid=stream_del", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete by query expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}

	addTestStream(t, handler, "stream_del_body", "/to-delete-body")
	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del", []byte(`{"stream_uid":"stream_del_body"}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("delete by body expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
}
