package api

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
	"videostream/internal/apihelper"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
)

func openTimeshiftIndex(t *testing.T, outputDir string) *archiveindex.Store {
	t.Helper()
	idx, err := archiveindex.Acquire(outputDir)
	if err != nil {
		t.Fatalf("archiveindex.Acquire() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = archiveindex.Release(outputDir)
	})
	return idx
}

func insertTimeshiftSegment(t *testing.T, idx *archiveindex.Store, start time.Time, relPath string) int64 {
	t.Helper()

	segmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     start,
		EndTime:       start.Add(4 * time.Second),
		DurationMS:    4000,
		Discontinuity: false,
		RelativePath:  relPath,
		SizeBytes:     2048,
		StorageState:  "local",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
	return segmentID
}

func insertTimeshiftStorageObject(t *testing.T, dbPath string, segmentID int64, backendName string, objectKey string, state string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() failed: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(
		`INSERT INTO storage_objects(segment_id, backend_name, object_key, state, size_bytes) VALUES (?, ?, ?, ?, ?)`,
		segmentID,
		backendName,
		objectKey,
		state,
		int64(2048),
	); err != nil {
		t.Fatalf("insert storage object failed: %v", err)
	}
}

func updateTimeshiftSegmentStorageState(t *testing.T, dbPath string, segmentID int64, state string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() failed: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`UPDATE segments SET storage_state = ? WHERE id = ?`, state, segmentID); err != nil {
		t.Fatalf("update segment storage state failed: %v", err)
	}
}

func deleteTimeshiftStorageObjectForBackend(t *testing.T, dbPath string, segmentID int64, backendName string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() failed: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(
		`DELETE FROM storage_objects WHERE segment_id = ? AND backend_name = ?`,
		segmentID,
		backendName,
	); err != nil {
		t.Fatalf("delete storage object failed: %v", err)
	}
}

type timeshiftReadSeekCloser struct {
	*bytes.Reader
}

func (r timeshiftReadSeekCloser) Close() error {
	return nil
}

type timeshiftResolverBackend struct {
	name      string
	openFn    func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error)
	callOrder *[]string
	calls     []archivestorage.ObjectRef
}

func (b *timeshiftResolverBackend) Name() string {
	return b.name
}

func (b *timeshiftResolverBackend) Open(_ *config.StreamConfig, ref archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
	b.calls = append(b.calls, ref)
	if b.callOrder != nil {
		*b.callOrder = append(*b.callOrder, b.name)
	}
	if b.openFn == nil {
		return nil, archivestorage.ErrNotFound
	}
	return b.openFn(ref)
}

func (b *timeshiftResolverBackend) Put(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, nil
}

func (b *timeshiftResolverBackend) Stat(*config.StreamConfig, archivestorage.ObjectRef) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, archivestorage.ErrNotFound
}

func (b *timeshiftResolverBackend) Delete(*config.StreamConfig, archivestorage.ObjectRef) error {
	return nil
}

func timeshiftSegmentObject(name string, payload string) *archivestorage.SegmentObject {
	return &archivestorage.SegmentObject{
		Name:        name,
		Size:        int64(len(payload)),
		ContentType: "video/MP2T",
		ModTime:     time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC),
		Reader:      timeshiftReadSeekCloser{Reader: bytes.NewReader([]byte(payload))},
	}
}

func TestFindClosestSegmentUsesArchiveIndex(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "timeshift_idx_stream",
		OutputDir: t.TempDir(),
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 6, 12, 0, 0, 0, time.UTC)
	rel := "2026/04/06/12/segment_2026-04-06_12-00-00.ts"
	insertTimeshiftSegment(t, idx, base, rel)

	gotPath, gotDiff, err := findClosestSegment(sc, base.Add(2*time.Second), 10)
	if err != nil {
		t.Fatalf("findClosestSegment() failed: %v", err)
	}
	if gotPath != rel {
		t.Fatalf("path = %q, want %q", gotPath, rel)
	}
	if gotDiff > 2.1 {
		t.Fatalf("diff too large: %.3f", gotDiff)
	}
}

func TestFindClosestSegmentReturnsErrorOutsideRadius(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "timeshift_idx_radius",
		OutputDir: t.TempDir(),
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 6, 13, 0, 0, 0, time.UTC)
	insertTimeshiftSegment(t, idx, base, "2026/04/06/13/segment_2026-04-06_13-00-00.ts")

	_, _, err := findClosestSegment(sc, base.Add(30*time.Second), 3)
	if err == nil {
		t.Fatal("expected error when no segment is within radius")
	}
}

func TestFindClosestSegmentUsesArchiveIndexDownloadUsesHintedResolver(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "timeshift_idx_download_hints",
		OutputDir: t.TempDir(),
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 7, 15, 0, 0, 0, time.UTC)
	relPath := "2026/04/07/15/segment_2026-04-07_15-00-00.ts"
	segmentID := insertTimeshiftSegment(t, idx, base, relPath)
	insertTimeshiftStorageObject(t, idx.DBPath(), segmentID, "remote-main", "bucket/stream/segment.ts", "active")

	order := make([]string, 0, 3)
	local := &timeshiftResolverBackend{
		name:      "local",
		callOrder: &order,
	}
	hinted := &timeshiftResolverBackend{
		name:      "remote-main",
		callOrder: &order,
		openFn: func(ref archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			if ref.BackendName != "remote-main" || ref.ObjectKey != "bucket/stream/segment.ts" {
				return nil, archivestorage.ErrNotFound
			}
			return timeshiftSegmentObject("hinted.ts", "hinted-bytes"), nil
		},
	}
	blind := &timeshiftResolverBackend{
		name:      "remote-blind",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return timeshiftSegmentObject("blind.ts", "blind-bytes"), nil
		},
	}

	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local, hinted, blind)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/timeshift/download.ts", nil)
	rec := httptest.NewRecorder()
	if err := serveSegmentDownload(rec, req, sc, relPath); err != nil {
		t.Fatalf("serveSegmentDownload() failed: %v", err)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "hinted-bytes" {
		t.Fatalf("body = %q, want %q", got, "hinted-bytes")
	}
	if got := rec.Header().Get("Content-Type"); got != "video/MP2T" {
		t.Fatalf("content-type = %q, want %q", got, "video/MP2T")
	}
	if got := rec.Header().Get("Content-Disposition"); got != "" {
		t.Fatalf("content-disposition = %q, want empty media response header", got)
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "remote-main" {
		t.Fatalf("resolver call order = %v, want [local remote-main]", order)
	}
	if len(blind.calls) != 0 {
		t.Fatalf("blind backend was probed despite index hints: %+v", blind.calls)
	}
	if len(hinted.calls) != 1 {
		t.Fatalf("hinted backend calls = %d, want 1", len(hinted.calls))
	}
	if hinted.calls[0].ObjectKey != "bucket/stream/segment.ts" {
		t.Fatalf("hinted object key = %q, want %q", hinted.calls[0].ObjectKey, "bucket/stream/segment.ts")
	}
}

func TestServeSegmentDownloadRangeIgnoresCacheRevalidation(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "timeshift_range_cache",
		OutputDir: t.TempDir(),
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 7, 15, 30, 0, 0, time.UTC)
	relPath := "2026/04/07/15/segment_2026-04-07_15-30-00.ts"
	segmentID := insertTimeshiftSegment(t, idx, base, relPath)
	updateTimeshiftSegmentStorageState(t, idx.DBPath(), segmentID, "remote")
	deleteTimeshiftStorageObjectForBackend(t, idx.DBPath(), segmentID, archiveindex.LocalBackendName)
	insertTimeshiftStorageObject(t, idx.DBPath(), segmentID, "remote-main", "bucket/stream/range.ts", "active")

	payload := "0123456789abcdef"
	local := &timeshiftResolverBackend{
		name: "local",
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return nil, archivestorage.ErrNotFound
		},
	}
	hinted := &timeshiftResolverBackend{
		name: "remote-main",
		openFn: func(ref archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			if ref.BackendName != "remote-main" || ref.ObjectKey != "bucket/stream/range.ts" {
				return nil, archivestorage.ErrNotFound
			}
			return timeshiftSegmentObject("range.ts", payload), nil
		},
	}

	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local, hinted)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/timeshift/range.ts", nil)
	req.Header.Set("Range", "bytes=4-7")
	req.Header.Set("If-Modified-Since", time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC).Format(http.TimeFormat))
	rec := httptest.NewRecorder()

	if err := serveSegmentDownload(rec, req, sc, relPath); err != nil {
		t.Fatalf("serveSegmentDownload() failed: %v", err)
	}

	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, want %d body=%q", rec.Code, http.StatusPartialContent, rec.Body.String())
	}
	if got := rec.Body.String(); got != "4567" {
		t.Fatalf("body = %q, want range payload", got)
	}
	if got := rec.Header().Get("Content-Range"); got != "bytes 4-7/16" {
		t.Fatalf("content-range = %q, want bytes 4-7/16", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache, no-store, must-revalidate" {
		t.Fatalf("cache-control = %q, want no-store media header", got)
	}
}

func TestServeSegmentDownloadFullGetIgnoresCacheRevalidation(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "timeshift_full_cache",
		OutputDir: t.TempDir(),
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 7, 15, 45, 0, 0, time.UTC)
	relPath := "2026/04/07/15/segment_2026-04-07_15-45-00.ts"
	segmentID := insertTimeshiftSegment(t, idx, base, relPath)
	updateTimeshiftSegmentStorageState(t, idx.DBPath(), segmentID, "remote")
	deleteTimeshiftStorageObjectForBackend(t, idx.DBPath(), segmentID, archiveindex.LocalBackendName)
	insertTimeshiftStorageObject(t, idx.DBPath(), segmentID, "remote-main", "bucket/stream/full.ts", "active")

	payload := "full-payload"
	local := &timeshiftResolverBackend{
		name: "local",
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return nil, archivestorage.ErrNotFound
		},
	}
	hinted := &timeshiftResolverBackend{
		name: "remote-main",
		openFn: func(ref archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			if ref.BackendName != "remote-main" || ref.ObjectKey != "bucket/stream/full.ts" {
				return nil, archivestorage.ErrNotFound
			}
			return timeshiftSegmentObject("full.ts", payload), nil
		},
	}

	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local, hinted)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/timeshift/full.ts", nil)
	req.Header.Set("If-Modified-Since", time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC).Format(http.TimeFormat))
	rec := httptest.NewRecorder()

	if err := serveSegmentDownload(rec, req, sc, relPath); err != nil {
		t.Fatalf("serveSegmentDownload() failed: %v", err)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d body=%q", rec.Code, http.StatusOK, rec.Body.String())
	}
	if got := rec.Body.String(); got != payload {
		t.Fatalf("body = %q, want full payload", got)
	}
	if got := rec.Header().Get("Pragma"); got != "no-cache" {
		t.Fatalf("pragma = %q, want no-cache", got)
	}
}

func TestServeM3u8SupportsHeadWithoutBody(t *testing.T) {
	req := httptest.NewRequest(http.MethodHead, "/stream/mono-1-600.m3u8", nil)
	rec := httptest.NewRecorder()

	serveM3u8(rec, req, "#EXTM3U\n")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "" {
		t.Fatalf("HEAD body = %q, want empty", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/vnd.apple.mpegurl" {
		t.Fatalf("content-type = %q, want mpegurl", got)
	}
}

func TestHandleTimeshiftRootOptionsReturnsCORSPreflight(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodOptions, "/stream_exists/mono-1-600.m3u8", nil)
	rec := httptest.NewRecorder()

	handleTimeshiftRoot(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d body=%q", rec.Code, http.StatusNoContent, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "OPTIONS") || !strings.Contains(got, "HEAD") {
		t.Fatalf("allow methods = %q, want HEAD and OPTIONS", got)
	}
}

func TestServeSegmentDownloadPreservesPrimaryRetryableErrorWhenHintedNotFound(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "timeshift_preserve_primary_retryable",
		OutputDir: t.TempDir(),
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 7, 19, 0, 0, 0, time.UTC)
	relPath := "2026/04/07/19/segment_2026-04-07_19-00-00.ts"
	segmentID := insertTimeshiftSegment(t, idx, base, relPath)
	insertTimeshiftStorageObject(t, idx.DBPath(), segmentID, "remote-main", "bucket/stream/missing.ts", "active")

	order := make([]string, 0, 2)
	local := &timeshiftResolverBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return nil, archivestorage.Retryable(errors.New("transient local io error"))
		},
	}
	hinted := &timeshiftResolverBackend{
		name:      "remote-main",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return nil, archivestorage.ErrNotFound
		},
	}

	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local, hinted)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/timeshift/download.ts", nil)
	rec := httptest.NewRecorder()
	err := serveSegmentDownload(rec, req, sc, relPath)
	if err == nil {
		t.Fatal("expected error from serveSegmentDownload")
	}
	if errors.Is(err, archivestorage.ErrNotFound) {
		t.Fatalf("error = %v, want preserved retryable primary error", err)
	}
	if !strings.Contains(err.Error(), "transient local io error") {
		t.Fatalf("error = %q, want preserved primary local io error", err.Error())
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "remote-main" {
		t.Fatalf("unexpected resolver call order: %v", order)
	}
}

func TestFindClosestSegmentUsesArchiveIndexSkipsUnreadableCandidates(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "timeshift_idx_readable_only",
		OutputDir: t.TempDir(),
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 7, 16, 0, 0, 0, time.UTC)
	unreadableRel := "2026/04/07/16/segment_unreadable.ts"
	unreadableID := insertTimeshiftSegment(t, idx, base, unreadableRel)
	updateTimeshiftSegmentStorageState(t, idx.DBPath(), unreadableID, "remote")
	deleteTimeshiftStorageObjectForBackend(t, idx.DBPath(), unreadableID, archiveindex.LocalBackendName)
	insertTimeshiftStorageObject(t, idx.DBPath(), unreadableID, "remote-main", "bucket/stream/unreadable.ts", "pending")

	readableRel := "2026/04/07/16/segment_readable.ts"
	readableStart := base.Add(2 * time.Second)
	readableID := insertTimeshiftSegment(t, idx, readableStart, readableRel)
	updateTimeshiftSegmentStorageState(t, idx.DBPath(), readableID, "remote")
	deleteTimeshiftStorageObjectForBackend(t, idx.DBPath(), readableID, archiveindex.LocalBackendName)
	insertTimeshiftStorageObject(t, idx.DBPath(), readableID, "remote-main", "bucket/stream/readable.ts", "active")

	gotPath, _, err := findClosestSegment(sc, base.Add(200*time.Millisecond), 5)
	if err != nil {
		t.Fatalf("findClosestSegment() failed: %v", err)
	}
	if gotPath != readableRel {
		t.Fatalf("path = %q, want %q (unreadable candidate must be ignored)", gotPath, readableRel)
	}
}

func TestHandleScreenshotCompatibilityScreenshotNotFound(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/stream_exists/2026/04/08/12/00/00.jpg", nil)
	rr := httptest.NewRecorder()
	handleTimeshiftRoot(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d body=%q", rr.Code, http.StatusNotFound, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "Screenshot not found") {
		t.Fatalf("body = %q, want screenshot compatibility message", rr.Body.String())
	}
}

func TestCopySegmentToTempFileStreamsReaderToDisk(t *testing.T) {
	payload := strings.Repeat("abcd", 512)

	tempPath, size, err := copySegmentToTempFile(strings.NewReader(payload))
	if err != nil {
		t.Fatalf("copySegmentToTempFile() failed: %v", err)
	}
	defer os.Remove(tempPath)

	if size != int64(len(payload)) {
		t.Fatalf("copied size = %d, want %d", size, len(payload))
	}

	data, err := os.ReadFile(tempPath)
	if err != nil {
		t.Fatalf("ReadFile() failed: %v", err)
	}
	if string(data) != payload {
		t.Fatalf("copied payload mismatch")
	}
}

func TestHandleScreenshotCompatibilityInvalidDateFormat(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/stream_exists/not-a-date.jpg", nil)
	rr := httptest.NewRecorder()
	handleTimeshiftRoot(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d body=%q", rr.Code, http.StatusBadRequest, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "Invalid date format") {
		t.Fatalf("body = %q, want invalid date format message", rr.Body.String())
	}
}

func TestHandleScreenshotCompatibilitySegmentDownloadNotFound(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/stream_exists/2026/04/08/12/segment.ts", nil)
	rr := httptest.NewRecorder()
	handleTimeshiftRoot(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d body=%q", rr.Code, http.StatusNotFound, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "404 page not found") {
		t.Fatalf("body = %q, want default not found response", rr.Body.String())
	}
}

func TestHandleArchiveDownloadCompatibilityInvalidRequestID(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/stream_exists/archive/download/invalid", nil)
	rr := httptest.NewRecorder()
	handleStreamHLS(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d body=%q", rr.Code, http.StatusBadRequest, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "Invalid request_id format") {
		t.Fatalf("body = %q, want invalid request_id error", rr.Body.String())
	}
}

func TestHandleArchiveDownloadCompatibilityMissingTask(t *testing.T) {
	cleanup := setupArchiveContractEnv(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/stream_exists/archive/download/stream_exists_1234567890", nil)
	rr := httptest.NewRecorder()
	handleStreamHLS(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d body=%q", rr.Code, http.StatusNotFound, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "task not found") {
		t.Fatalf("body = %q, want task-not-found error", rr.Body.String())
	}
}

func TestServeSegmentDownloadReturnsInvalidPathError(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "timeshift_invalid_path",
		OutputDir: t.TempDir(),
	}

	order := make([]string, 0, 2)
	local := &timeshiftResolverBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return nil, archivestorage.ErrInvalidPath
		},
	}
	hinted := &timeshiftResolverBackend{
		name:      "remote-main",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return timeshiftSegmentObject("hinted.ts", "hinted-bytes"), nil
		},
	}

	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local, hinted)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/timeshift/download.ts", nil)
	rec := httptest.NewRecorder()
	err := serveSegmentDownload(rec, req, sc, "../segment.ts")
	if !errors.Is(err, archivestorage.ErrInvalidPath) {
		t.Fatalf("serveSegmentDownload() error = %v, want ErrInvalidPath", err)
	}
	if len(order) != 1 || order[0] != "local" {
		t.Fatalf("unexpected resolver call order: %v", order)
	}
	if len(hinted.calls) != 0 {
		t.Fatalf("hinted backend must not be called on invalid path")
	}
}

func TestHandleTimeshiftRootSegmentReturnsInternalErrorOnHintsLookupFailure(t *testing.T) {
	prevCfgMgr := apihelper.GlobalConfigManager
	cfg := &config.Config{
		Streams: []config.StreamConfig{
			{
				StreamUID: "stream_exists",
				OutputDir: "",
			},
		},
	}
	if err := apihelper.InitConfigManager(filepath.Join(t.TempDir(), "config.toml"), cfg); err != nil {
		t.Fatalf("InitConfigManager() failed: %v", err)
	}
	restoreProvider := setConfigManagerProviderForTest(func() configManager { return apihelper.GlobalConfigManager })
	defer func() {
		restoreProvider()
		apihelper.GlobalConfigManager = prevCfgMgr
	}()

	local := &timeshiftResolverBackend{
		name: "local",
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return nil, archivestorage.ErrNotFound
		},
	}
	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/stream_exists/2026/04/08/12/segment.ts", nil)
	rr := httptest.NewRecorder()
	handleTimeshiftRoot(rr, req)

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d body=%q", rr.Code, http.StatusInternalServerError, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "internal server error") {
		t.Fatalf("body = %q, want internal server error message", rr.Body.String())
	}
}
