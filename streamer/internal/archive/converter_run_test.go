package archive

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"videostream/internal/archiveindex"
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
