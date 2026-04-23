package hlshttp

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
	"videostream/internal/hlswriter"
)

func openManifestIndex(t *testing.T, outputDir string) *archiveindex.Store {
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

func insertManifestSegment(t *testing.T, idx *archiveindex.Store, start time.Time, relPath string) int64 {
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

func insertManifestStorageObject(t *testing.T, dbPath string, segmentID int64, backendName string, objectKey string, state string) {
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

type manifestReadSeekCloser struct {
	*bytes.Reader
}

func (r manifestReadSeekCloser) Close() error {
	return nil
}

type manifestResolverBackend struct {
	name      string
	openFn    func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error)
	callOrder *[]string
	calls     []archivestorage.ObjectRef
}

func (b *manifestResolverBackend) Name() string {
	return b.name
}

func (b *manifestResolverBackend) Open(_ *config.StreamConfig, ref archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
	b.calls = append(b.calls, ref)
	if b.callOrder != nil {
		*b.callOrder = append(*b.callOrder, b.name)
	}
	if b.openFn == nil {
		return nil, archivestorage.ErrNotFound
	}
	return b.openFn(ref)
}

func (b *manifestResolverBackend) Put(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, nil
}

func (b *manifestResolverBackend) Stat(*config.StreamConfig, archivestorage.ObjectRef) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, archivestorage.ErrNotFound
}

func (b *manifestResolverBackend) Delete(*config.StreamConfig, archivestorage.ObjectRef) error {
	return nil
}

func manifestSegmentObject(name string, payload string) *archivestorage.SegmentObject {
	return &archivestorage.SegmentObject{
		Name:        name,
		Size:        int64(len(payload)),
		ContentType: "video/MP2T",
		ModTime:     time.Date(2026, 4, 7, 12, 0, 0, 0, time.UTC),
		Reader:      manifestReadSeekCloser{Reader: bytes.NewReader([]byte(payload))},
	}
}

func TestServeSegmentUsesHintedResolverLocalFirst(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "manifest_hints_local_first",
		OutputDir: t.TempDir(),
	}
	idx := openManifestIndex(t, sc.OutputDir)

	relPath := "2026/04/07/16/segment_2026-04-07_16-00-00.ts"
	segmentID := insertManifestSegment(t, idx, time.Date(2026, 4, 7, 16, 0, 0, 0, time.UTC), relPath)
	insertManifestStorageObject(t, idx.DBPath(), segmentID, "remote-main", "bucket/manifest/segment.ts", "active")

	order := make([]string, 0, 3)
	local := &manifestResolverBackend{
		name:      "local",
		callOrder: &order,
	}
	hinted := &manifestResolverBackend{
		name:      "remote-main",
		callOrder: &order,
		openFn: func(ref archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			if ref.BackendName != "remote-main" || ref.ObjectKey != "bucket/manifest/segment.ts" {
				return nil, archivestorage.ErrNotFound
			}
			return manifestSegmentObject("segment.ts", "manifest-hinted-bytes"), nil
		},
	}
	blind := &manifestResolverBackend{
		name:      "remote-blind",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return manifestSegmentObject("blind.ts", "blind-bytes"), nil
		},
	}

	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local, hinted, blind)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/hls/"+relPath, nil)
	rec := httptest.NewRecorder()
	ServeSegment(rec, req, sc, relPath)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "manifest-hinted-bytes" {
		t.Fatalf("body = %q, want %q", got, "manifest-hinted-bytes")
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "remote-main" {
		t.Fatalf("resolver call order = %v, want [local remote-main]", order)
	}
	if len(blind.calls) != 0 {
		t.Fatalf("blind backend was probed despite hints: %+v", blind.calls)
	}
	if len(hinted.calls) != 1 {
		t.Fatalf("hinted backend calls = %d, want 1", len(hinted.calls))
	}
	if hinted.calls[0].ObjectKey != "bucket/manifest/segment.ts" {
		t.Fatalf("hinted object key = %q, want %q", hinted.calls[0].ObjectKey, "bucket/manifest/segment.ts")
	}
}

func TestServeLiveManifestUsesInMemoryStore(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "manifest_live_memory_store",
		OutputDir: t.TempDir(),
	}
	hlswriter.GlobalLivePlaylistStore.Store(sc.StreamUID, []string{
		"#EXTM3U",
		"#EXT-X-VERSION:8",
		"#EXT-X-TARGETDURATION:4",
		"#EXT-X-MEDIA-SEQUENCE:10",
		"#EXTINF:4.000,",
		"2026/04/07/16/segment.ts",
	}, 10)
	t.Cleanup(func() {
		hlswriter.DeleteLivePlaylistSnapshot(sc.StreamUID)
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/"+sc.StreamUID+"/live/index.m3u8", nil)
	rec := httptest.NewRecorder()
	ServeLiveManifest(rec, req, sc)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "#EXT-X-MEDIA-SEQUENCE:10") {
		t.Fatalf("live manifest missing media sequence, body=\n%s", body)
	}
	if !strings.Contains(body, "2026/04/07/16/segment.ts") {
		t.Fatalf("live manifest missing segment path, body=\n%s", body)
	}
}

func TestServeLiveManifestBootstrapsFromArchiveIndex(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       "manifest_live_bootstrap",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
	}
	hlswriter.DeleteLivePlaylistSnapshot(sc.StreamUID)
	t.Cleanup(func() {
		hlswriter.DeleteLivePlaylistSnapshot(sc.StreamUID)
	})

	idx := openManifestIndex(t, sc.OutputDir)
	start := time.Date(2026, 4, 7, 16, 0, 0, 0, time.UTC)
	relPath := "2026/04/07/16/segment_2026-04-07_16-00-00.ts"
	insertManifestSegment(t, idx, start, relPath)
	if err := idx.UpsertLiveMediaSequence(nil, 33); err != nil {
		t.Fatalf("UpsertLiveMediaSequence() failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/"+sc.StreamUID+"/live/index.m3u8", nil)
	rec := httptest.NewRecorder()
	ServeLiveManifest(rec, req, sc)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "#EXT-X-MEDIA-SEQUENCE:33") {
		t.Fatalf("live bootstrap manifest missing persisted media sequence, body=\n%s", body)
	}
	if !strings.Contains(body, relPath) {
		t.Fatalf("live bootstrap manifest missing segment path %q, body=\n%s", relPath, body)
	}
}

func TestServeSegmentSkipsBlindProbeWhenHintsExist(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "manifest_hints_no_blind_probe",
		OutputDir: t.TempDir(),
	}
	idx := openManifestIndex(t, sc.OutputDir)

	relPath := "2026/04/07/17/segment_2026-04-07_17-00-00.ts"
	segmentID := insertManifestSegment(t, idx, time.Date(2026, 4, 7, 17, 0, 0, 0, time.UTC), relPath)
	insertManifestStorageObject(t, idx.DBPath(), segmentID, "remote-hinted", "bucket/missing.ts", "active")

	order := make([]string, 0, 3)
	local := &manifestResolverBackend{
		name:      "local",
		callOrder: &order,
	}
	hinted := &manifestResolverBackend{
		name:      "remote-hinted",
		callOrder: &order,
	}
	blind := &manifestResolverBackend{
		name:      "remote-blind",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return manifestSegmentObject("blind.ts", "blind-bytes"), nil
		},
	}

	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local, hinted, blind)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/hls/"+relPath, nil)
	rec := httptest.NewRecorder()
	ServeSegment(rec, req, sc, relPath)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if !strings.Contains(rec.Body.String(), "segment not found") {
		t.Fatalf("response body = %q, want segment not found message", rec.Body.String())
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "remote-hinted" {
		t.Fatalf("resolver call order = %v, want [local remote-hinted]", order)
	}
	if len(blind.calls) != 0 {
		t.Fatalf("blind backend was probed despite available hints")
	}
}

func TestServeArchiveManifestSupportsTimeQueryAliases(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       "manifest_archive_aliases",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
	}
	idx := openManifestIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 8, 10, 0, 0, 0, time.UTC)
	relPath := "2026/04/08/10/segment_2026-04-08_10-00-00.ts"
	insertManifestSegment(t, idx, base, relPath)

	reqCamel := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/stream/"+sc.StreamUID+"/archive/index.m3u8?startTime=2026-04-08T10:00:00Z&endTime=2026-04-08T10:00:08Z",
		nil,
	)
	rrCamel := httptest.NewRecorder()
	ServeArchiveManifest(rrCamel, reqCamel, sc)

	reqSnake := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/stream/"+sc.StreamUID+"/archive/index.m3u8?start_time=2026-04-08T10:00:00Z&end_time=2026-04-08T10:00:08Z",
		nil,
	)
	rrSnake := httptest.NewRecorder()
	ServeArchiveManifest(rrSnake, reqSnake, sc)

	if rrCamel.Code != http.StatusOK {
		t.Fatalf("camelCase query status = %d, want %d, body=%s", rrCamel.Code, http.StatusOK, rrCamel.Body.String())
	}
	if rrSnake.Code != http.StatusOK {
		t.Fatalf("snake_case query status = %d, want %d, body=%s", rrSnake.Code, http.StatusOK, rrSnake.Body.String())
	}
	if rrCamel.Body.String() != rrSnake.Body.String() {
		t.Fatalf("alias manifest mismatch:\ncamel:\n%s\nsnake:\n%s", rrCamel.Body.String(), rrSnake.Body.String())
	}
	if got := rrCamel.Header().Get("Content-Type"); got != "application/vnd.apple.mpegurl" {
		t.Fatalf("content-type = %q, want %q", got, "application/vnd.apple.mpegurl")
	}
}

func TestServeArchiveManifestReturnsRelativeSegmentPathsOnly(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       "manifest_archive_relative_paths",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
	}
	idx := openManifestIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 8, 11, 0, 0, 0, time.UTC)
	relPath := "2026/04/08/11/segment_2026-04-08_11-00-00.ts"
	insertManifestSegment(t, idx, base, relPath)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/stream/"+sc.StreamUID+"/archive/index.m3u8?startTime=2026-04-08T11:00:00Z&endTime=2026-04-08T11:00:08Z",
		nil,
	)
	rr := httptest.NewRecorder()
	ServeArchiveManifest(rr, req, sc)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body=%s", rr.Code, http.StatusOK, rr.Body.String())
	}

	body := rr.Body.String()
	if !strings.Contains(body, "\n"+relPath+"\n") {
		t.Fatalf("manifest missing expected relative path %q:\n%s", relPath, body)
	}
	if strings.Contains(body, sc.OutputDir) {
		t.Fatalf("manifest must not expose output dir %q:\n%s", sc.OutputDir, body)
	}
	if strings.Contains(body, "\\") {
		t.Fatalf("manifest must not use backslashes in segment paths:\n%s", body)
	}
}

func TestServeSegmentReturnsBadRequestForInvalidPathWithoutHintFallback(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "manifest_invalid_path",
		OutputDir: t.TempDir(),
	}

	order := make([]string, 0, 2)
	local := &manifestResolverBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return nil, archivestorage.ErrInvalidPath
		},
	}
	hinted := &manifestResolverBackend{
		name:      "remote-main",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return manifestSegmentObject("hinted.ts", "hinted-bytes"), nil
		},
	}

	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local, hinted)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/hls/../segment.ts", nil)
	rec := httptest.NewRecorder()
	ServeSegment(rec, req, sc, "../segment.ts")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid path") {
		t.Fatalf("body = %q, want invalid path message", rec.Body.String())
	}
	if len(order) != 1 || order[0] != "local" {
		t.Fatalf("unexpected resolver call order: %v", order)
	}
	if len(hinted.calls) != 0 {
		t.Fatalf("hinted backend must not be called on invalid path")
	}
}

func TestServeSegmentReturnsInternalErrorWhenHintsLookupFails(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "manifest_hints_lookup_error",
		OutputDir: "",
	}

	order := make([]string, 0, 2)
	local := &manifestResolverBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return nil, archivestorage.ErrNotFound
		},
	}
	hinted := &manifestResolverBackend{
		name:      "remote-main",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return manifestSegmentObject("hinted.ts", "hinted-bytes"), nil
		},
	}

	prevResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(local, hinted)
	t.Cleanup(func() {
		archivestorage.DefaultResolver = prevResolver
	})

	req := httptest.NewRequest(http.MethodGet, "/hls/segment.ts", nil)
	rec := httptest.NewRecorder()
	ServeSegment(rec, req, sc, "2026/04/07/segment.ts")

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d body=%s", rec.Code, http.StatusInternalServerError, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "internal server error") {
		t.Fatalf("body = %q, want internal error message", rec.Body.String())
	}
	if len(order) != 1 || order[0] != "local" {
		t.Fatalf("unexpected resolver call order: %v", order)
	}
	if len(hinted.calls) != 0 {
		t.Fatalf("hinted backend must not be called when hints lookup fails")
	}
}

func TestServeSegmentPreservesPrimaryRetryableErrorWhenHintedNotFound(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "manifest_preserve_primary_retryable",
		OutputDir: t.TempDir(),
	}
	idx := openManifestIndex(t, sc.OutputDir)

	relPath := "2026/04/07/18/segment_2026-04-07_18-00-00.ts"
	segmentID := insertManifestSegment(t, idx, time.Date(2026, 4, 7, 18, 0, 0, 0, time.UTC), relPath)
	insertManifestStorageObject(t, idx.DBPath(), segmentID, "remote-main", "bucket/missing.ts", "active")

	order := make([]string, 0, 2)
	local := &manifestResolverBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
			return nil, archivestorage.Retryable(errors.New("transient local io error"))
		},
	}
	hinted := &manifestResolverBackend{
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

	req := httptest.NewRequest(http.MethodGet, "/hls/"+relPath, nil)
	rec := httptest.NewRecorder()
	ServeSegment(rec, req, sc, relPath)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d body=%s", rec.Code, http.StatusInternalServerError, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "internal server error") {
		t.Fatalf("body = %q, want internal server error", rec.Body.String())
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "remote-main" {
		t.Fatalf("unexpected resolver call order: %v", order)
	}
}
