package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"testing"
	"videostream/internal/apihelper"
	"videostream/internal/config"
)

type saveFailConfigManager struct {
	cfg           *config.Config
	saveErr       error
	revisions     map[string]uint64
	saveCallCount int
}

func newSaveFailConfigManager(saveErr error) *saveFailConfigManager {
	return &saveFailConfigManager{
		cfg: &config.Config{
			BaseArchiveDir: "/tmp/media_server_api_tests",
			StorageBackends: []config.StorageBackendConfig{
				{
					Name:            "s3-main",
					Type:            "s3",
					Endpoint:        "s3.example.com",
					Bucket:          "archive",
					AccessKeyID:     "key",
					SecretAccessKey: "secret",
				},
			},
			Streams: []config.StreamConfig{
				{
					StreamUID:       "stream_exists",
					InputURL:        "rtsp://example.com/live",
					SegmentDuration: 10,
					EnableRTSP:      true,
					MountPath:       "existing",
				},
			},
		},
		saveErr:   saveErr,
		revisions: map[string]uint64{"stream_exists": 1},
	}
}

func (m *saveFailConfigManager) GetConfig() *config.Config {
	cpy := *m.cfg
	cpy.StorageBackends = append([]config.StorageBackendConfig(nil), m.cfg.StorageBackends...)
	cpy.Streams = append([]config.StreamConfig(nil), m.cfg.Streams...)
	return &cpy
}

func (m *saveFailConfigManager) SaveStream(sc config.StreamConfig, mode apihelper.StreamSaveMode) (bool, config.StreamConfig, error) {
	switch mode {
	case apihelper.StreamSaveModeAdd:
		for i := range m.cfg.Streams {
			if m.cfg.Streams[i].StreamUID == sc.StreamUID {
				return false, config.StreamConfig{}, errors.New("stream_uid already exists")
			}
		}
		m.cfg.Streams = append(m.cfg.Streams, sc)
		m.revisions[sc.StreamUID]++
		return true, sc, nil
	case apihelper.StreamSaveModeUpdateReplace:
		for i := range m.cfg.Streams {
			if m.cfg.Streams[i].StreamUID == sc.StreamUID {
				m.cfg.Streams[i] = sc
				m.revisions[sc.StreamUID]++
				return false, sc, nil
			}
		}
		return false, config.StreamConfig{}, errors.New("stream not found")
	default:
		return false, config.StreamConfig{}, errors.New("unsupported save mode")
	}
}

func (m *saveFailConfigManager) SaveToDisk() error {
	m.saveCallCount++
	return m.saveErr
}

func (m *saveFailConfigManager) IsStreamExists(uid string) bool {
	for i := range m.cfg.Streams {
		if m.cfg.Streams[i].StreamUID == uid {
			return true
		}
	}
	return false
}

func (m *saveFailConfigManager) FindStreamByUID(uid string) (config.StreamConfig, bool) {
	for i := range m.cfg.Streams {
		if m.cfg.Streams[i].StreamUID == uid {
			return m.cfg.Streams[i], true
		}
	}
	return config.StreamConfig{}, false
}

func (m *saveFailConfigManager) CurrentStreamRevision(uid string) uint64 {
	return m.revisions[uid]
}

func (m *saveFailConfigManager) RemoveStream(uid string) bool {
	for i := range m.cfg.Streams {
		if m.cfg.Streams[i].StreamUID == uid {
			m.cfg.Streams = append(m.cfg.Streams[:i], m.cfg.Streams[i+1:]...)
			m.revisions[uid]++
			return true
		}
	}
	return false
}

func setupStreamContractEnv(t *testing.T) (http.Handler, func()) {
	t.Helper()

	prevCfgMgr := apihelper.GlobalConfigManager

	base := t.TempDir()
	cfg := &config.Config{
		BaseArchiveDir: "/tmp/media_server_api_tests",
		ArchiveDir:     filepath.Join(base, "archive"),
		StatusFileDir:  filepath.Join(base, "status"),
		StorageBackends: []config.StorageBackendConfig{
			{
				Name:            "s3-main",
				Type:            "s3",
				Endpoint:        "s3.example.com",
				Bucket:          "archive",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
			},
		},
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
	reqPayload := map[string]interface{}{
		"stream_uid":       uid,
		"url":              "rtsp://example.com/" + uid,
		"enable_hls":       false,
		"enable_rtsp":      true,
		"mount_path":       mount,
		"depthHours":       1,
		"segment_duration": 10,
	}
	body, err := json.Marshal(reqPayload)
	if err != nil {
		t.Fatalf("marshal add payload failed: %v", err)
	}
	rr := performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/add", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("add stream %s failed: status=%d body=%s", uid, rr.Code, rr.Body.String())
	}
	respPayload := assertResponseEnvelope(t, rr, "ok", "status", "data")
	respData := decodeObjectField(t, respPayload, "data")
	assertStringField(t, respData, "stream_uid", uid)
}

func assertResponseEnvelope(t *testing.T, rr *httptest.ResponseRecorder, wantStatus string, wantKeys ...string) map[string]json.RawMessage {
	t.Helper()

	var payload map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal response failed: %v body=%s", err, rr.Body.String())
	}

	gotKeys := make([]string, 0, len(payload))
	for key := range payload {
		gotKeys = append(gotKeys, key)
	}
	sort.Strings(gotKeys)

	wantSet := make(map[string]struct{}, len(wantKeys))
	for _, key := range wantKeys {
		wantSet[key] = struct{}{}
	}
	wantSorted := append([]string(nil), wantKeys...)
	sort.Strings(wantSorted)

	if len(gotKeys) != len(wantKeys) {
		t.Fatalf("unexpected response keys: got=%v want=%v body=%s", gotKeys, wantSorted, rr.Body.String())
	}
	for _, key := range gotKeys {
		if _, ok := wantSet[key]; !ok {
			t.Fatalf("unexpected response key %q in body=%s", key, rr.Body.String())
		}
	}
	for _, key := range wantKeys {
		if _, ok := payload[key]; !ok {
			t.Fatalf("missing response key %q in body=%s", key, rr.Body.String())
		}
	}
	assertStringField(t, payload, "status", wantStatus)
	return payload
}

func decodeObjectField(t *testing.T, payload map[string]json.RawMessage, key string) map[string]json.RawMessage {
	t.Helper()

	var object map[string]json.RawMessage
	if err := json.Unmarshal(payload[key], &object); err != nil {
		t.Fatalf("unmarshal %s failed: %v raw=%s", key, err, string(payload[key]))
	}
	return object
}

func assertStringField(t *testing.T, payload map[string]json.RawMessage, key, want string) {
	t.Helper()

	var got string
	if err := json.Unmarshal(payload[key], &got); err != nil {
		t.Fatalf("unmarshal %s failed: %v raw=%s", key, err, string(payload[key]))
	}
	if got != want {
		t.Fatalf("%s mismatch: got=%q want=%q", key, got, want)
	}
}

func assertStringFieldNotEmpty(t *testing.T, payload map[string]json.RawMessage, key string) {
	t.Helper()

	var got string
	if err := json.Unmarshal(payload[key], &got); err != nil {
		t.Fatalf("unmarshal %s failed: %v raw=%s", key, err, string(payload[key]))
	}
	if got == "" {
		t.Fatalf("%s must not be empty", key)
	}
}

func assertIntField(t *testing.T, payload map[string]json.RawMessage, key string, want int) {
	t.Helper()

	var got int
	if err := json.Unmarshal(payload[key], &got); err != nil {
		t.Fatalf("unmarshal %s failed: %v raw=%s", key, err, string(payload[key]))
	}
	if got != want {
		t.Fatalf("%s mismatch: got=%d want=%d", key, got, want)
	}
}

func assertBoolField(t *testing.T, payload map[string]json.RawMessage, key string, want bool) {
	t.Helper()

	var got bool
	if err := json.Unmarshal(payload[key], &got); err != nil {
		t.Fatalf("unmarshal %s failed: %v raw=%s", key, err, string(payload[key]))
	}
	if got != want {
		t.Fatalf("%s mismatch: got=%t want=%t", key, got, want)
	}
}

func TestStreamListAndGetContract(t *testing.T) {
	handler, cleanup := setupStreamContractEnv(t)
	defer cleanup()

	rr := performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/list", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	listPayload := assertResponseEnvelope(t, rr, "ok", "status", "data")
	listData := decodeObjectField(t, listPayload, "data")
	var count int
	if err := json.Unmarshal(listData["count"], &count); err != nil {
		t.Fatalf("unmarshal list count failed: %v body=%s", err, rr.Body.String())
	}
	if count != 1 {
		t.Fatalf("unexpected list count: got=%d body=%s", count, rr.Body.String())
	}
	var streams []map[string]json.RawMessage
	if err := json.Unmarshal(listData["streams"], &streams); err != nil {
		t.Fatalf("unmarshal streams failed: %v body=%s", err, rr.Body.String())
	}
	if len(streams) != 1 {
		t.Fatalf("unexpected stream list length: got=%d body=%s", len(streams), rr.Body.String())
	}
	archiveFromList := decodeObjectField(t, streams[0], "archive")
	assertStringField(t, archiveFromList, "archive_offload_backend", "")
	assertIntField(t, archiveFromList, "archive_local_retention_hours", 0)

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/list", []byte(`{}`))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("list method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}
	methodGuard := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, methodGuard, "error", "method not allowed")

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get", nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("get without uid expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	getMissingUID := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, getMissingUID, "error", "stream_uid required")

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get?stream_uid=missing", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("get missing expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}
	getMissing := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, getMissing, "error", "stream not found")

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get?stream_uid=stream_exists", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get existing expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	getExisting := assertResponseEnvelope(t, rr, "ok", "status", "data")
	streamData := decodeObjectField(t, decodeObjectField(t, getExisting, "data"), "stream")
	assertStringField(t, streamData, "stream_uid", "stream_exists")
	assertStringField(t, streamData, "mount_path", "existing")
	archive := decodeObjectField(t, streamData, "archive")
	assertStringField(t, archive, "archive_offload_backend", "")
	assertIntField(t, archive, "archive_local_retention_hours", 0)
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
	addMethodGuard := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, addMethodGuard, "error", "method not allowed")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/add", []byte(`{"stream_uid":"s"`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("add invalid json expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	addInvalidJSON := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringFieldNotEmpty(t, addInvalidJSON, "error")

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
	addUnknownField := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringFieldNotEmpty(t, addUnknownField, "error")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/add", []byte(`{
		"stream_uid":"stream_new",
		"url":"rtsp://example.com/new",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new",
		"archive_offload_backend":"missing-backend",
		"archive_local_retention_hours":24
	}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("add invalid backend expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	addInvalidBackend := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringFieldNotEmpty(t, addInvalidBackend, "error")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/add", []byte(`{
		"stream_uid":"stream_new",
		"url":"rtsp://example.com/new",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new",
		"archive_offload_backend":"s3-main",
		"archive_local_retention_hours":24
	}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("add stream with offload fields expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	addSuccess := assertResponseEnvelope(t, rr, "ok", "status", "data")
	assertStringField(t, decodeObjectField(t, addSuccess, "data"), "stream_uid", "stream_new")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/add", []byte(`{
		"stream_uid":"stream_new",
		"url":"rtsp://example.com/new2",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new2",
		"archive_offload_backend":"s3-main",
		"archive_local_retention_hours":12
	}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("add duplicate expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	addDuplicate := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringFieldNotEmpty(t, addDuplicate, "error")

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/update", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("update method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}
	updateMethodGuard := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, updateMethodGuard, "error", "method not allowed")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/update", []byte(`{"stream_uid":"s"`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("update invalid json expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	updateInvalidJSON := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringFieldNotEmpty(t, updateInvalidJSON, "error")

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
	updateUnknownField := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringFieldNotEmpty(t, updateUnknownField, "error")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/update", []byte(`{
		"url":"rtsp://example.com/new",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new"
	}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("update missing uid expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	updateMissingUID := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, updateMissingUID, "error", "stream_uid required")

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
	updateMissing := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, updateMissing, "error", "not found")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/update", []byte(`{
		"stream_uid":"stream_new",
		"url":"rtsp://example.com/new-updated",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new-updated",
		"archive_offload_backend":"",
		"archive_local_retention_hours":12
	}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("update existing expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	assertResponseEnvelope(t, rr, "ok", "status")

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get?stream_uid=stream_new", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get updated stream expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	updated := assertResponseEnvelope(t, rr, "ok", "status", "data")
	updatedStream := decodeObjectField(t, decodeObjectField(t, updated, "data"), "stream")
	assertStringField(t, updatedStream, "stream_uid", "stream_new")
	assertStringField(t, updatedStream, "mount_path", "new-updated")
	assertStringField(t, updatedStream, "url", "rtsp://example.com/new-updated")
	updatedArchive := decodeObjectField(t, updatedStream, "archive")
	assertStringField(t, updatedArchive, "archive_offload_backend", "")
	assertIntField(t, updatedArchive, "archive_local_retention_hours", 12)

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/update", []byte(`{
		"stream_uid":"stream_new",
		"archive_disabled":true
	}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("partial update expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	assertResponseEnvelope(t, rr, "ok", "status")

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get?stream_uid=stream_new", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get stream after partial update expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	updated = assertResponseEnvelope(t, rr, "ok", "status", "data")
	updatedStream = decodeObjectField(t, decodeObjectField(t, updated, "data"), "stream")
	assertStringField(t, updatedStream, "stream_uid", "stream_new")
	assertStringField(t, updatedStream, "mount_path", "new-updated")
	assertStringField(t, updatedStream, "url", "rtsp://example.com/new-updated")
	updatedArchive = decodeObjectField(t, updatedStream, "archive")
	assertBoolField(t, updatedArchive, "disabled", true)
	assertStringField(t, updatedArchive, "archive_offload_backend", "")
	assertIntField(t, updatedArchive, "archive_local_retention_hours", 12)
}

func TestStreamPauseResumeDeleteContract(t *testing.T) {
	handler, cleanup := setupStreamContractEnv(t)
	defer cleanup()

	rr := performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/pause", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("pause method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}
	pauseMethodGuard := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, pauseMethodGuard, "error", "method not allowed")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{"stream_uid":"s"`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("pause invalid json expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	pauseInvalidJSON := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringFieldNotEmpty(t, pauseInvalidJSON, "error")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{"stream_uid":"stream_exists","unknown":"x"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("pause unknown field expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	pauseUnknown := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringFieldNotEmpty(t, pauseUnknown, "error")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("pause missing uid expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	pauseMissingUID := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, pauseMissingUID, "error", "stream_uid required")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{"stream_uid":"stream_missing"}`))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("pause missing stream expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}
	pauseMissing := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, pauseMissing, "error", "not found")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/pause", []byte(`{"stream_uid":"stream_exists"}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("pause existing expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	assertResponseEnvelope(t, rr, "ok", "status")

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/resume", nil)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("resume method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}
	resumeMethodGuard := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, resumeMethodGuard, "error", "method not allowed")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/resume", []byte(`{"stream_uid":"stream_exists","unknown":"x"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("resume unknown field expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	resumeUnknown := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringFieldNotEmpty(t, resumeUnknown, "error")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/resume", []byte(`{"stream_uid":"stream_missing"}`))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("resume missing stream expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}
	resumeMissing := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, resumeMissing, "error", "not found")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/resume", []byte(`{"stream_uid":"stream_exists"}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("resume existing expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	assertResponseEnvelope(t, rr, "ok", "status")

	rr = performJSONRequest(t, handler, http.MethodPost, "/api/v1/stream/del", []byte(`{"stream_uid":"stream_exists"}`))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("delete method guard expected 405, got %d body=%s", rr.Code, rr.Body.String())
	}
	deleteMethodGuard := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, deleteMethodGuard, "error", "method not allowed")

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del", nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("delete missing uid expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	deleteMissingUID := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, deleteMissingUID, "error", "stream_uid required")

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del", []byte(`{"stream_uid":"stream_exists"`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("delete invalid json expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	deleteInvalidJSON := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, deleteInvalidJSON, "error", "invalid json")

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del", []byte(`{"stream_uid":"stream_exists","unknown":"x"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("delete unknown field expected 400, got %d body=%s", rr.Code, rr.Body.String())
	}
	deleteUnknown := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, deleteUnknown, "error", "invalid json")

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del?stream_uid=stream_missing", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("delete missing stream expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}
	deleteMissing := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, deleteMissing, "error", "stream not found")

	addTestStream(t, handler, "stream_del", "/to-delete")

	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del?stream_uid=stream_del", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete by query expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	deleteQuery := assertResponseEnvelope(t, rr, "ok", "status", "data")
	assertStringField(t, decodeObjectField(t, deleteQuery, "data"), "deleted", "stream_del")

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get?stream_uid=stream_del", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("get deleted stream expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}
	deletedByQuery := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, deletedByQuery, "error", "stream not found")

	addTestStream(t, handler, "stream_del_body", "/to-delete-body")
	rr = performJSONRequest(t, handler, http.MethodDelete, "/api/v1/stream/del", []byte(`{"stream_uid":"stream_del_body"}`))
	if rr.Code != http.StatusOK {
		t.Fatalf("delete by body expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	deleteBody := assertResponseEnvelope(t, rr, "ok", "status", "data")
	assertStringField(t, decodeObjectField(t, deleteBody, "data"), "deleted", "stream_del_body")

	rr = performJSONRequest(t, handler, http.MethodGet, "/api/v1/stream/get?stream_uid=stream_del_body", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("get body-deleted stream expected 404, got %d body=%s", rr.Code, rr.Body.String())
	}
	deletedByBody := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, deletedByBody, "error", "stream not found")
}

func TestStorageBackendCRUDRoutesNotExposedInHandlers(t *testing.T) {
	handler, cleanup := setupStreamContractEnv(t)
	defer cleanup()

	cases := []struct {
		name   string
		method string
		path   string
		body   []byte
	}{
		{name: "list", method: http.MethodGet, path: "/api/v1/storage-backends/list"},
		{name: "get", method: http.MethodGet, path: "/api/v1/storage-backends/get?name=s3-main"},
		{name: "add", method: http.MethodPost, path: "/api/v1/storage-backends/add", body: []byte(`{"name":"s3-main"}`)},
		{name: "update", method: http.MethodPost, path: "/api/v1/storage-backends/update", body: []byte(`{"name":"s3-main"}`)},
		{name: "delete", method: http.MethodDelete, path: "/api/v1/storage-backends/del?name=s3-main"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := performJSONRequest(t, handler, tc.method, tc.path, tc.body)
			if rr.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for %s %s, got %d body=%s", tc.method, tc.path, rr.Code, rr.Body.String())
			}
		})
	}
}

func TestStreamAddReturns500OnSaveFailureAndRollsBack(t *testing.T) {
	cm := newSaveFailConfigManager(errors.New("disk full"))
	restore := setConfigManagerProviderForTest(func() configManager { return cm })
	defer restore()

	mux := http.NewServeMux()
	registerHandlers(mux)

	rr := performJSONRequest(t, mux, http.MethodPost, "/api/v1/stream/add", []byte(`{
		"stream_uid":"stream_new",
		"url":"rtsp://example.com/new",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/new"
	}`))
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("add save failure expected 500, got %d body=%s", rr.Code, rr.Body.String())
	}
	resp := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, resp, "error", "failed to persist config")
	if cm.IsStreamExists("stream_new") {
		t.Fatal("stream_new must be rolled back from in-memory config after save failure")
	}
}

func TestStreamUpdateReturns500OnSaveFailureAndRollsBack(t *testing.T) {
	cm := newSaveFailConfigManager(errors.New("disk full"))
	restore := setConfigManagerProviderForTest(func() configManager { return cm })
	defer restore()

	mux := http.NewServeMux()
	registerHandlers(mux)

	rr := performJSONRequest(t, mux, http.MethodPost, "/api/v1/stream/update", []byte(`{
		"stream_uid":"stream_exists",
		"url":"rtsp://example.com/live-updated",
		"enable_hls":false,
		"enable_rtsp":true,
		"mount_path":"/updated"
	}`))
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("update save failure expected 500, got %d body=%s", rr.Code, rr.Body.String())
	}
	resp := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, resp, "error", "failed to persist config")

	stored, ok := cm.FindStreamByUID("stream_exists")
	if !ok {
		t.Fatal("stream_exists must remain in config after rollback")
	}
	if stored.InputURL != "rtsp://example.com/live" {
		t.Fatalf("rollback url mismatch: got=%q want=%q", stored.InputURL, "rtsp://example.com/live")
	}
	if stored.MountPath != "existing" {
		t.Fatalf("rollback mount mismatch: got=%q want=%q", stored.MountPath, "existing")
	}
}

func TestStreamDeleteReturns500OnSaveFailureAndRestoresConfig(t *testing.T) {
	cm := newSaveFailConfigManager(errors.New("disk full"))
	restore := setConfigManagerProviderForTest(func() configManager { return cm })
	defer restore()

	mux := http.NewServeMux()
	registerHandlers(mux)

	rr := performJSONRequest(t, mux, http.MethodDelete, "/api/v1/stream/del?stream_uid=stream_exists", nil)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("delete save failure expected 500, got %d body=%s", rr.Code, rr.Body.String())
	}
	resp := assertResponseEnvelope(t, rr, "error", "status", "error")
	assertStringField(t, resp, "error", "failed to persist config")
	if !cm.IsStreamExists("stream_exists") {
		t.Fatal("stream_exists must be restored in config after delete save failure")
	}
}
