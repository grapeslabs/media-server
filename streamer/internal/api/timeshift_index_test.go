package api

import (
	"testing"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/config"
)

func insertTimeshiftSegment(t *testing.T, sc *config.StreamConfig, start time.Time, relPath string) {
	t.Helper()
	idx, err := archiveindex.Acquire(sc.OutputDir)
	if err != nil {
		t.Fatalf("archiveindex.Acquire() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = archiveindex.Release(sc.OutputDir)
	})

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
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
}

func TestFindClosestSegmentUsesArchiveIndex(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "timeshift_idx_stream",
		OutputDir: t.TempDir(),
	}

	base := time.Date(2026, 4, 6, 12, 0, 0, 0, time.UTC)
	rel := "2026/04/06/12/segment_2026-04-06_12-00-00.ts"
	insertTimeshiftSegment(t, sc, base, rel)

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

	base := time.Date(2026, 4, 6, 13, 0, 0, 0, time.UTC)
	insertTimeshiftSegment(t, sc, base, "2026/04/06/13/segment_2026-04-06_13-00-00.ts")

	_, _, err := findClosestSegment(sc, base.Add(30*time.Second), 3)
	if err == nil {
		t.Fatal("expected error when no segment is within radius")
	}
}
