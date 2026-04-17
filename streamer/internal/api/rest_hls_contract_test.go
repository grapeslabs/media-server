package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"videostream/internal/apihelper"
	"videostream/internal/archiveindex"
	"videostream/internal/config"
)

func setupHLSArchiveManifestContractEnv(t *testing.T) (streamUID string, outputDir string, cleanup func()) {
	t.Helper()

	prevCfgMgr := apihelper.GlobalConfigManager
	base := t.TempDir()
	outputDir = filepath.Join(base, "stream-output")

	cfg := &config.Config{
		Streams: []config.StreamConfig{
			{
				StreamUID:       "stream_exists",
				OutputDir:       outputDir,
				SegmentDuration: 4,
				EnableHLS:       true,
				EnableRTSP:      true,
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

	return "stream_exists", outputDir, func() {
		apihelper.GlobalConfigManager = prevCfgMgr
	}
}

func insertHLSArchiveManifestSegment(t *testing.T, outputDir string, start time.Time, relPath string) {
	t.Helper()

	idx, err := archiveindex.Acquire(outputDir)
	if err != nil {
		t.Fatalf("archiveindex.Acquire() failed: %v", err)
	}
	defer func() {
		_ = archiveindex.Release(outputDir)
	}()

	_, err = idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     start,
		EndTime:       start.Add(4 * time.Second),
		DurationMS:    4000,
		Discontinuity: false,
		RelativePath:  relPath,
		SizeBytes:     2048,
		StorageState:  "local",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal(%q) failed: %v", relPath, err)
	}
}

func TestHandleStreamHLSArchiveManifestCompatibilityAcceptsTimeQueryAliases(t *testing.T) {
	streamUID, outputDir, cleanup := setupHLSArchiveManifestContractEnv(t)
	defer cleanup()

	base := time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC)
	relPath := "2026/04/08/12/segment_2026-04-08_12-00-00.ts"
	insertHLSArchiveManifestSegment(t, outputDir, base, relPath)

	camelReq := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/stream/"+streamUID+"/archive/index.m3u8?startTime=2026-04-08T12:00:00Z&endTime=2026-04-08T12:00:08Z",
		nil,
	)
	camelRec := httptest.NewRecorder()
	handleStreamHLS(camelRec, camelReq)

	snakeReq := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/stream/"+streamUID+"/archive/index.m3u8?start_time=2026-04-08T12:00:00Z&end_time=2026-04-08T12:00:08Z",
		nil,
	)
	snakeRec := httptest.NewRecorder()
	handleStreamHLS(snakeRec, snakeReq)

	if camelRec.Code != http.StatusOK {
		t.Fatalf("camelCase query status = %d, want %d, body=%s", camelRec.Code, http.StatusOK, camelRec.Body.String())
	}
	if snakeRec.Code != http.StatusOK {
		t.Fatalf("snake_case query status = %d, want %d, body=%s", snakeRec.Code, http.StatusOK, snakeRec.Body.String())
	}
	if camelRec.Body.String() != snakeRec.Body.String() {
		t.Fatalf("alias responses differ:\ncamel:\n%s\nsnake:\n%s", camelRec.Body.String(), snakeRec.Body.String())
	}
	if !strings.Contains(camelRec.Body.String(), "\n"+relPath+"\n") {
		t.Fatalf("manifest response must include relative segment path %q:\n%s", relPath, camelRec.Body.String())
	}
	if strings.Contains(camelRec.Body.String(), outputDir) {
		t.Fatalf("manifest response must not expose output dir %q:\n%s", outputDir, camelRec.Body.String())
	}
}

func TestHandleStreamHLSArchiveManifestCompatibilityMethodGuard(t *testing.T) {
	streamUID, outputDir, cleanup := setupHLSArchiveManifestContractEnv(t)
	defer cleanup()

	base := time.Date(2026, 4, 8, 13, 0, 0, 0, time.UTC)
	insertHLSArchiveManifestSegment(t, outputDir, base, "2026/04/08/13/segment_2026-04-08_13-00-00.ts")

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/stream/"+streamUID+"/archive/index.m3u8?startTime=2026-04-08T13:00:00Z&endTime=2026-04-08T13:00:08Z",
		nil,
	)
	rr := httptest.NewRecorder()
	handleStreamHLS(rr, req)

	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d, body=%s", rr.Code, http.StatusMethodNotAllowed, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "\"error\":\"method not allowed\"") {
		t.Fatalf("method guard response must preserve method-not-allowed error body, got=%s", rr.Body.String())
	}
}
