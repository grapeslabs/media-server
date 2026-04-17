package archive

import (
	"bytes"
	"database/sql"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
)

func TestArchiveFFmpegHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ARCHIVE_FFMPEG_HELPER") != "1" {
		return
	}

	args := os.Args
	sep := -1
	for i := range args {
		if args[i] == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+2 >= len(args) {
		os.Exit(2)
	}

	mode := args[sep+1]
	outputPath := args[sep+2]

	switch mode {
	case "success":
		if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
			os.Exit(3)
		}
		if err := os.WriteFile(outputPath, []byte("ok"), 0o644); err != nil {
			os.Exit(4)
		}
		os.Exit(0)
	case "fail":
		os.Exit(1)
	default:
		os.Exit(5)
	}
}

func testFFmpegCommandFactory(t *testing.T, mode string) func(string, ...string) *exec.Cmd {
	t.Helper()
	return func(name string, args ...string) *exec.Cmd {
		if name != "ffmpeg" {
			t.Fatalf("unexpected binary requested: %s", name)
		}
		if len(args) == 0 {
			t.Fatalf("expected ffmpeg args, got none")
		}
		outputPath := args[len(args)-1]
		cmd := exec.Command(os.Args[0], "-test.run=TestArchiveFFmpegHelperProcess", "--", mode, outputPath)
		cmd.Env = append(os.Environ(), "GO_WANT_ARCHIVE_FFMPEG_HELPER=1")
		return cmd
	}
}

type readSeekNopCloser struct {
	*bytes.Reader
}

func (r readSeekNopCloser) Close() error {
	return nil
}

type resolverFixtureBackend struct {
	name         string
	payloadByKey map[string][]byte
	callOrder    *[]string
	calls        []archivestorage.ObjectRef
}

func (b *resolverFixtureBackend) Name() string {
	if strings.TrimSpace(b.name) == "" {
		return "fixture"
	}
	return b.name
}

func (b *resolverFixtureBackend) Open(_ *config.StreamConfig, ref archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
	b.calls = append(b.calls, ref)
	if b.callOrder != nil {
		*b.callOrder = append(*b.callOrder, b.Name())
	}
	keys := []string{
		filepath.ToSlash(strings.TrimSpace(ref.ObjectKey)),
		filepath.ToSlash(strings.TrimSpace(ref.RelativePath)),
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		payload, ok := b.payloadByKey[key]
		if !ok {
			continue
		}
		name := filepath.Base(filepath.FromSlash(strings.TrimSpace(ref.RelativePath)))
		if name == "." || name == string(os.PathSeparator) || strings.TrimSpace(name) == "" {
			name = filepath.Base(filepath.FromSlash(key))
		}
		return &archivestorage.SegmentObject{
			Name:        name,
			Size:        int64(len(payload)),
			ModTime:     time.Now(),
			ContentType: "video/MP2T",
			Reader:      readSeekNopCloser{Reader: bytes.NewReader(payload)},
		}, nil
	}
	return nil, archivestorage.ErrNotFound
}

func (b *resolverFixtureBackend) OpenSegment(_ *config.StreamConfig, relPath string) (*archivestorage.SegmentObject, error) {
	return b.Open(nil, archivestorage.ObjectRef{
		RelativePath: relPath,
		ObjectKey:    relPath,
	})
}

func (b *resolverFixtureBackend) CallCount() int {
	return len(b.calls)
}

func (b *resolverFixtureBackend) Put(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, nil
}

func (b *resolverFixtureBackend) Stat(*config.StreamConfig, archivestorage.ObjectRef) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, archivestorage.ErrNotFound
}

func (b *resolverFixtureBackend) Delete(*config.StreamConfig, archivestorage.ObjectRef) error {
	return nil
}

func createArchiveSegmentFixture(t *testing.T, sc *config.StreamConfig, ts time.Time) string {
	t.Helper()
	ts = ts.In(time.Local).Truncate(time.Second)
	hourRel := ts.Format("2006/01/02/15")
	hourDir := filepath.Join(sc.OutputDir, filepath.FromSlash(hourRel))
	if err := os.MkdirAll(hourDir, 0o755); err != nil {
		t.Fatalf("mkdir hour dir failed: %v", err)
	}

	filename := ts.Format("segment_2006-01-02_15-04-05") + ".ts"
	if err := os.WriteFile(filepath.Join(hourDir, filename), []byte("ts-segment"), 0o644); err != nil {
		t.Fatalf("write segment failed: %v", err)
	}

	idx, err := archiveindex.Acquire(sc.OutputDir)
	if err != nil {
		t.Fatalf("archiveindex acquire failed: %v", err)
	}
	t.Cleanup(func() {
		_ = archiveindex.Release(sc.OutputDir)
	})

	_, err = idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     ts,
		EndTime:       ts.Add(10 * time.Second),
		DurationMS:    10_000,
		Discontinuity: false,
		RelativePath:  filepath.ToSlash(filepath.Join(hourRel, filename)),
		SizeBytes:     int64(len("ts-segment")),
		StorageState:  "local",
	})
	if err != nil {
		t.Fatalf("insert segment into archive index failed: %v", err)
	}

	return filename
}

func createArchiveIndexOnlySegmentFixture(t *testing.T, sc *config.StreamConfig, ts time.Time) (string, int64, string) {
	t.Helper()
	ts = ts.In(time.Local).Truncate(time.Second)
	hourRel := ts.Format("2006/01/02/15")
	filename := ts.Format("segment_2006-01-02_15-04-05") + ".ts"
	relPath := filepath.ToSlash(filepath.Join(hourRel, filename))

	idx, err := archiveindex.Acquire(sc.OutputDir)
	if err != nil {
		t.Fatalf("archiveindex acquire failed: %v", err)
	}
	t.Cleanup(func() {
		_ = archiveindex.Release(sc.OutputDir)
	})

	segmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     ts,
		EndTime:       ts.Add(10 * time.Second),
		DurationMS:    10_000,
		Discontinuity: false,
		RelativePath:  relPath,
		SizeBytes:     int64(len("remote-segment")),
		StorageState:  "local",
	})
	if err != nil {
		t.Fatalf("insert segment into archive index failed: %v", err)
	}
	return relPath, segmentID, idx.DBPath()
}

func insertStorageObjectForConverterTest(t *testing.T, dbPath string, segmentID int64, backendName string, objectKey string, state string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(
		`INSERT INTO storage_objects(segment_id, backend_name, object_key, state, size_bytes) VALUES (?, ?, ?, ?, ?)`,
		segmentID,
		backendName,
		objectKey,
		state,
		int64(1024),
	); err != nil {
		t.Fatalf("insert storage object failed: %v", err)
	}
}

func updateSegmentStorageStateForConverterTest(t *testing.T, dbPath string, segmentID int64, state string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`UPDATE segments SET storage_state = ? WHERE id = ?`, state, segmentID); err != nil {
		t.Fatalf("update segment storage state failed: %v", err)
	}
}

func deleteStorageObjectForBackendForConverterTest(t *testing.T, dbPath string, segmentID int64, backendName string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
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

func createConversionTaskFixture(t *testing.T) (*Manager, *config.StreamConfig, *DownloadTask, time.Time) {
	t.Helper()
	m := newTestArchiveManager(t)
	sc := &config.StreamConfig{
		StreamUID:       "stream_conv",
		OutputDir:       filepath.Join(t.TempDir(), "hls"),
		SegmentDuration: 10,
		EnableHLS:       true,
	}

	ts := time.Now().Add(-2 * time.Minute).In(time.Local).Truncate(time.Second)
	createArchiveSegmentFixture(t, sc, ts)

	task, err := m.CreateTask("stream_conv", ts.Add(-time.Second), ts.Add(time.Second))
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}
	return m, sc, task, ts
}

func TestRunConversionFailsWhenNoSegments(t *testing.T) {
	m := newTestArchiveManager(t)
	sc := &config.StreamConfig{
		StreamUID:       "stream_conv_empty",
		OutputDir:       filepath.Join(t.TempDir(), "hls-empty"),
		SegmentDuration: 10,
		EnableHLS:       true,
	}

	start := time.Now().Add(-time.Minute)
	end := time.Now()
	task, err := m.CreateTask("stream_conv_empty", start, end)
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	origExec := execCommand
	defer func() { execCommand = origExec }()
	called := false
	execCommand = func(name string, args ...string) *exec.Cmd {
		called = true
		return exec.Command(name, args...)
	}

	m.runConversion(task, sc)

	if called {
		t.Fatal("ffmpeg must not be invoked when no segments are found")
	}
	updated, err := m.GetTask(task.RequestID)
	if err != nil {
		t.Fatalf("GetTask() failed: %v", err)
	}
	if updated.Status != StatusFailed {
		t.Fatalf("expected failed status, got %s", updated.Status)
	}
	if updated.Error == nil || !strings.Contains(*updated.Error, "No chunks found") {
		t.Fatalf("expected no chunks error, got %#v", updated.Error)
	}
}

func TestRunConversionMarksCompletedOnFFmpegSuccess(t *testing.T) {
	m, sc, task, _ := createConversionTaskFixture(t)

	origExec := execCommand
	defer func() { execCommand = origExec }()
	execCommand = testFFmpegCommandFactory(t, "success")

	m.runConversion(task, sc)

	updated, err := m.GetTask(task.RequestID)
	if err != nil {
		t.Fatalf("GetTask() failed: %v", err)
	}
	if updated.Status != StatusCompleted {
		t.Fatalf("expected completed status, got %s", updated.Status)
	}
	if _, err := os.Stat(task.Path); err != nil {
		t.Fatalf("expected output file to exist, stat err=%v", err)
	}
}

func TestRunConversionMarksFailedOnFFmpegFailure(t *testing.T) {
	m, sc, task, _ := createConversionTaskFixture(t)

	origExec := execCommand
	defer func() { execCommand = origExec }()
	execCommand = testFFmpegCommandFactory(t, "fail")

	m.runConversion(task, sc)

	updated, err := m.GetTask(task.RequestID)
	if err != nil {
		t.Fatalf("GetTask() failed: %v", err)
	}
	if updated.Status != StatusFailed {
		t.Fatalf("expected failed status, got %s", updated.Status)
	}
	if updated.Error == nil || !strings.Contains(*updated.Error, "FFmpeg failed") {
		t.Fatalf("expected ffmpeg failure error, got %#v", updated.Error)
	}
}

func TestRunConversionUsesResolverWhenLocalSegmentMissing(t *testing.T) {
	m := newTestArchiveManager(t)
	sc := &config.StreamConfig{
		StreamUID:       "stream_conv_resolver",
		OutputDir:       filepath.Join(t.TempDir(), "hls-index-only"),
		SegmentDuration: 10,
		EnableHLS:       true,
	}

	ts := time.Now().Add(-2 * time.Minute).In(time.Local).Truncate(time.Second)
	relPath, segmentID, dbPath := createArchiveIndexOnlySegmentFixture(t, sc, ts)
	const hintedObjectKey = "remote/archive/segment.ts"
	insertStorageObjectForConverterTest(t, dbPath, segmentID, "remote-hinted", "remote\\archive\\segment.ts", "active")

	task, err := m.CreateTask(sc.StreamUID, ts.Add(-time.Second), ts.Add(time.Second))
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	callOrder := make([]string, 0, 3)
	localBackend := &resolverFixtureBackend{
		name:      "local",
		callOrder: &callOrder,
	}
	hintedBackend := &resolverFixtureBackend{
		name:      "remote-hinted",
		callOrder: &callOrder,
		payloadByKey: map[string][]byte{
			hintedObjectKey: []byte("segment-from-hinted-resolver"),
		},
	}
	blindBackend := &resolverFixtureBackend{
		name:      "remote-blind",
		callOrder: &callOrder,
		payloadByKey: map[string][]byte{
			relPath: []byte("segment-from-blind-resolver"),
		},
	}
	origResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(localBackend, hintedBackend, blindBackend)
	defer func() {
		archivestorage.DefaultResolver = origResolver
	}()

	origExec := execCommand
	defer func() { execCommand = origExec }()
	execCommand = testFFmpegCommandFactory(t, "success")

	m.runConversion(task, sc)

	updated, err := m.GetTask(task.RequestID)
	if err != nil {
		t.Fatalf("GetTask() failed: %v", err)
	}
	if updated.Status != StatusCompleted {
		t.Fatalf("expected completed status, got %s", updated.Status)
	}
	if localBackend.CallCount() == 0 {
		t.Fatal("expected local resolver attempt before remote fallback")
	}
	if hintedBackend.CallCount() == 0 {
		t.Fatal("expected hinted resolver backend to be used when local payload is missing")
	}
	if blindBackend.CallCount() != 0 {
		t.Fatalf("unexpected blind backend probe with hints: calls=%d", blindBackend.CallCount())
	}
	if len(callOrder) < 2 || callOrder[0] != "local" || callOrder[1] != "remote-hinted" {
		t.Fatalf("resolver call order = %v, want [local remote-hinted ...]", callOrder)
	}

	localRef := localBackend.calls[0]
	if filepath.ToSlash(localRef.RelativePath) != relPath || filepath.ToSlash(localRef.ObjectKey) != relPath {
		t.Fatalf("local resolver ref = %+v, want relative/object path %q", localRef, relPath)
	}
	hintedRef := hintedBackend.calls[0]
	if hintedRef.BackendName != "remote-hinted" || filepath.ToSlash(hintedRef.ObjectKey) != hintedObjectKey {
		t.Fatalf("hinted resolver ref = %+v, want backend=remote-hinted object=%q", hintedRef, hintedObjectKey)
	}
}

func TestRunConversionUsesIndexStorageStateCandidates(t *testing.T) {
	m := newTestArchiveManager(t)
	sc := &config.StreamConfig{
		StreamUID:       "stream_conv_candidates",
		OutputDir:       filepath.Join(t.TempDir(), "hls-index-candidates"),
		SegmentDuration: 10,
		EnableHLS:       true,
	}

	idx, err := archiveindex.Acquire(sc.OutputDir)
	if err != nil {
		t.Fatalf("archiveindex acquire failed: %v", err)
	}
	t.Cleanup(func() {
		_ = archiveindex.Release(sc.OutputDir)
	})

	base := time.Now().Add(-3 * time.Minute).In(time.Local).Truncate(time.Second)
	unreadableRelPath := filepath.ToSlash(filepath.Join(base.Format("2006/01/02/15"), "segment_unreadable.ts"))
	unreadableSegmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    base,
		EndTime:      base.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: unreadableRelPath,
		SizeBytes:    int64(len("unreadable")),
		StorageState: "remote",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal(unreadable) failed: %v", err)
	}
	updateSegmentStorageStateForConverterTest(t, idx.DBPath(), unreadableSegmentID, "remote")
	deleteStorageObjectForBackendForConverterTest(t, idx.DBPath(), unreadableSegmentID, archiveindex.LocalBackendName)
	insertStorageObjectForConverterTest(t, idx.DBPath(), unreadableSegmentID, "remote-hinted", "remote/unreadable.ts", "pending")

	readableStart := base.Add(3 * time.Second)
	readableRelPath := filepath.ToSlash(filepath.Join(readableStart.Format("2006/01/02/15"), "segment_readable.ts"))
	readableSegmentID, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:    readableStart,
		EndTime:      readableStart.Add(2 * time.Second),
		DurationMS:   2000,
		RelativePath: readableRelPath,
		SizeBytes:    int64(len("readable")),
		StorageState: "remote",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal(readable) failed: %v", err)
	}
	updateSegmentStorageStateForConverterTest(t, idx.DBPath(), readableSegmentID, "remote")
	deleteStorageObjectForBackendForConverterTest(t, idx.DBPath(), readableSegmentID, archiveindex.LocalBackendName)
	const readableObjectKey = "remote/readable.ts"
	insertStorageObjectForConverterTest(t, idx.DBPath(), readableSegmentID, "remote-hinted", readableObjectKey, "active")

	task, err := m.CreateTask(sc.StreamUID, base.Add(-time.Second), readableStart.Add(3*time.Second))
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	callOrder := make([]string, 0, 4)
	localBackend := &resolverFixtureBackend{
		name:      "local",
		callOrder: &callOrder,
	}
	hintedBackend := &resolverFixtureBackend{
		name:      "remote-hinted",
		callOrder: &callOrder,
		payloadByKey: map[string][]byte{
			readableObjectKey: []byte("segment-from-readable-candidate"),
		},
	}
	blindBackend := &resolverFixtureBackend{
		name:      "remote-blind",
		callOrder: &callOrder,
		payloadByKey: map[string][]byte{
			unreadableRelPath: []byte("unexpected-blind-read"),
			readableRelPath:   []byte("unexpected-blind-read"),
		},
	}
	origResolver := archivestorage.DefaultResolver
	archivestorage.DefaultResolver = archivestorage.NewWritableResolver(localBackend, hintedBackend, blindBackend)
	defer func() {
		archivestorage.DefaultResolver = origResolver
	}()

	origExec := execCommand
	defer func() { execCommand = origExec }()
	execCommand = testFFmpegCommandFactory(t, "success")

	m.runConversion(task, sc)

	updated, err := m.GetTask(task.RequestID)
	if err != nil {
		t.Fatalf("GetTask() failed: %v", err)
	}
	if updated.Status != StatusCompleted {
		t.Fatalf("expected completed status, got %s", updated.Status)
	}
	if localBackend.CallCount() != 1 {
		t.Fatalf("local backend call count = %d, want 1", localBackend.CallCount())
	}
	if hintedBackend.CallCount() != 1 {
		t.Fatalf("hinted backend call count = %d, want 1", hintedBackend.CallCount())
	}
	if blindBackend.CallCount() != 0 {
		t.Fatalf("blind backend should not be probed, calls=%d refs=%+v", blindBackend.CallCount(), blindBackend.calls)
	}
}
