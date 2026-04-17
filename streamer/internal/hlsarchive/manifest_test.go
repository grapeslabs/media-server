package hlsarchive

import (
	"path/filepath"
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

func insertManifestMarker(t *testing.T, idx *archiveindex.Store, start, end time.Time, reason string) {
	t.Helper()
	if _, err := idx.InsertArchiveMarker(nil, archiveindex.ArchiveMarkerInsert{
		StartTime: start,
		EndTime:   end,
		Reason:    reason,
	}); err != nil {
		t.Fatalf("InsertArchiveMarker(%q) failed: %v", reason, err)
	}
}

func TestGenerateArchiveManifestUsesIndexSegmentsAndMarkers(t *testing.T) {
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
	insertSegment(t, idx, base.Add(4*time.Second), 4*time.Second, secondRel, false)
	insertManifestMarker(t, idx, base.Add(3*time.Second+900*time.Millisecond), base.Add(4*time.Second+100*time.Millisecond), "gap.window")

	got, err := GenerateArchiveManifest(sc, base.Add(-time.Second), base.Add(9*time.Second))
	if err != nil {
		t.Fatalf("GenerateArchiveManifest() failed: %v", err)
	}
	if !strings.Contains(got, "#EXTINF:4.000,\n"+firstRel+"\n") {
		t.Fatalf("manifest missing first segment:\n%s", got)
	}
	if !strings.Contains(got, "#EXT-X-DISCONTINUITY\n#EXTINF:4.000,\n"+secondRel+"\n") {
		t.Fatalf("manifest missing marker-driven discontinuity before second segment:\n%s", got)
	}
	if !strings.HasSuffix(got, "#EXT-X-ENDLIST\n") {
		t.Fatalf("manifest must end with #EXT-X-ENDLIST, got:\n%s", got)
	}
}

func TestGenerateArchiveManifestPreservesRelativeSegmentPathFormat(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       "stream_manifest_path_format",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
	}
	idx := openTestIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 6, 12, 0, 0, 0, time.UTC)
	relativeWithBackslashes := filepath.Join("2026", "04", "06", "12", "segment_2026-04-06_12-00-00.ts")
	expected := "2026/04/06/12/segment_2026-04-06_12-00-00.ts"
	insertSegment(t, idx, base, 4*time.Second, relativeWithBackslashes, false)

	got, err := GenerateArchiveManifest(sc, base.Add(-time.Second), base.Add(5*time.Second))
	if err != nil {
		t.Fatalf("GenerateArchiveManifest() failed: %v", err)
	}

	if !strings.Contains(got, "\n"+expected+"\n") {
		t.Fatalf("manifest missing normalized relative path %q:\n%s", expected, got)
	}
	if strings.Contains(got, "\\") {
		t.Fatalf("manifest must not contain backslashes in segment uri:\n%s", got)
	}
	if strings.Contains(got, sc.OutputDir) {
		t.Fatalf("manifest must not expose output dir path:\n%s", got)
	}
}

func TestGenerateArchiveManifestDeterministicMarkerBoundaryHandling(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       "stream_manifest_marker_boundaries",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
	}
	idx := openTestIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 6, 13, 0, 0, 0, time.UTC)
	firstRel := "2026/04/06/13/segment_2026-04-06_13-00-00.ts"
	secondRel := "2026/04/06/13/segment_2026-04-06_13-00-04.ts"
	thirdRel := "2026/04/06/13/segment_2026-04-06_13-00-08.ts"
	insertSegment(t, idx, base, 4*time.Second, firstRel, false)
	insertSegment(t, idx, base.Add(4*time.Second), 4*time.Second, secondRel, false)
	insertSegment(t, idx, base.Add(8*time.Second), 4*time.Second, thirdRel, false)

	insertManifestMarker(t, idx, base.Add(3*time.Second+600*time.Millisecond), base.Add(4*time.Second+100*time.Millisecond), "gap.a")
	insertManifestMarker(t, idx, base.Add(3*time.Second+800*time.Millisecond), base.Add(4*time.Second+200*time.Millisecond), "gap.b")
	insertManifestMarker(t, idx, base.Add(7*time.Second+700*time.Millisecond), base.Add(8*time.Second+50*time.Millisecond), "gap.c")

	firstManifest, err := GenerateArchiveManifest(sc, base, base.Add(13*time.Second))
	if err != nil {
		t.Fatalf("GenerateArchiveManifest(first) failed: %v", err)
	}
	secondManifest, err := GenerateArchiveManifest(sc, base, base.Add(13*time.Second))
	if err != nil {
		t.Fatalf("GenerateArchiveManifest(second) failed: %v", err)
	}

	if firstManifest != secondManifest {
		t.Fatalf("manifest output must be deterministic:\nfirst:\n%s\nsecond:\n%s", firstManifest, secondManifest)
	}

	if strings.Count(firstManifest, "#EXT-X-DISCONTINUITY") != 2 {
		t.Fatalf("expected exactly 2 discontinuity tags from marker boundaries:\n%s", firstManifest)
	}
	if strings.Count(firstManifest, "#EXT-X-DISCONTINUITY\n#EXTINF:4.000,\n"+secondRel+"\n") != 1 {
		t.Fatalf("expected one discontinuity before second segment:\n%s", firstManifest)
	}
	if strings.Count(firstManifest, "#EXT-X-DISCONTINUITY\n#EXTINF:4.000,\n"+thirdRel+"\n") != 1 {
		t.Fatalf("expected one discontinuity before third segment:\n%s", firstManifest)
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
