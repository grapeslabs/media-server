package hlsarchive

import (
	"strings"
	"testing"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/config"
)

func openTestIndex(t *testing.T, outputDir string) *archiveindex.Store {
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

func insertSegment(t *testing.T, idx *archiveindex.Store, start time.Time, dur time.Duration, relPath string, discontinuity bool) {
	t.Helper()
	durationMS := dur.Milliseconds()
	if durationMS <= 0 {
		durationMS = 1
	}
	_, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     start,
		EndTime:       start.Add(dur),
		DurationMS:    durationMS,
		Discontinuity: discontinuity,
		RelativePath:  relPath,
		SizeBytes:     2048,
		StorageState:  "local",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal(%q) failed: %v", relPath, err)
	}
}

func TestGenerateArchiveManifestFromIndex(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       "stream_manifest_idx",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
	}
	idx := openTestIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 6, 10, 0, 0, 0, time.UTC)
	firstRel := "2026/04/06/10/segment_2026-04-06_10-00-00.ts"
	secondRel := "2026/04/06/10/segment_2026-04-06_10-00-04.ts"
	insertSegment(t, idx, base, 4*time.Second, firstRel, false)
	insertSegment(t, idx, base.Add(4*time.Second), 4*time.Second, secondRel, true)

	got, err := GenerateArchiveManifest(sc, base.Add(-time.Second), base.Add(9*time.Second))
	if err != nil {
		t.Fatalf("GenerateArchiveManifest() failed: %v", err)
	}
	if !strings.Contains(got, "#EXTINF:4.000,\n"+firstRel+"\n") {
		t.Fatalf("manifest missing first segment:\n%s", got)
	}
	if !strings.Contains(got, "#EXT-X-DISCONTINUITY\n#EXTINF:4.000,\n"+secondRel+"\n") {
		t.Fatalf("manifest missing discontinuity before second segment:\n%s", got)
	}
	if !strings.HasSuffix(got, "#EXT-X-ENDLIST\n") {
		t.Fatalf("manifest must end with #EXT-X-ENDLIST, got:\n%s", got)
	}
}

func TestFindClosestSegmentFromIndex(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       "stream_closest_idx",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
	}
	idx := openTestIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 6, 11, 0, 0, 0, time.UTC)
	firstRel := "2026/04/06/11/segment_2026-04-06_11-00-00.ts"
	secondRel := "2026/04/06/11/segment_2026-04-06_11-00-30.ts"
	insertSegment(t, idx, base, 4*time.Second, firstRel, false)
	insertSegment(t, idx, base.Add(30*time.Second), 4*time.Second, secondRel, false)

	rec, err := FindClosestSegment(sc, base.Add(2*time.Second), 10*time.Second)
	if err != nil {
		t.Fatalf("FindClosestSegment() failed: %v", err)
	}
	if rec == nil {
		t.Fatal("FindClosestSegment() returned nil record")
	}
	if rec.RelativePath != firstRel {
		t.Fatalf("closest relative path = %q, want %q", rec.RelativePath, firstRel)
	}

	rec, err = FindClosestSegment(sc, base.Add(20*time.Second), 5*time.Second)
	if err != nil {
		t.Fatalf("FindClosestSegment() with no match failed: %v", err)
	}
	if rec != nil {
		t.Fatalf("expected no closest segment, got %+v", rec)
	}
}
