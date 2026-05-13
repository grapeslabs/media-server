package api

import (
	"strings"
	"testing"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/config"
)

func insertTimeshiftManifestSegment(
	t *testing.T,
	idx *archiveindex.Store,
	start time.Time,
	end time.Time,
	durationMS int64,
	relPath string,
	discontinuity bool,
) {
	t.Helper()

	if durationMS <= 0 {
		durationMS = 1
	}
	if !end.After(start) {
		end = start.Add(time.Duration(durationMS) * time.Millisecond)
	}

	_, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     start,
		EndTime:       end,
		DurationMS:    durationMS,
		Discontinuity: discontinuity,
		RelativePath:  relPath,
		SizeBytes:     2048,
		StorageState:  "local",
	})
	if err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
}

func TestBuildFilteredManifestUsesIndexedWallClockRangesForGapDetection(t *testing.T) {
	restoreProvider := setConfigManagerProviderForTest(func() configManager { return nil })
	defer restoreProvider()

	sc := &config.StreamConfig{
		StreamUID:       "timeshift_manifest_wallclock",
		OutputDir:       t.TempDir(),
		SegmentDuration: 12,
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 15, 13, 0, 0, 0, time.UTC)
	segA := "2026/04/15/13/segment_a.ts"
	segB := "2026/04/15/13/segment_b.ts"

	// Intentional mismatch: media duration is 12s but wall-clock range is 20s.
	// Gap detection must use indexed wall-clock intervals, not Start+Duration.
	insertTimeshiftManifestSegment(t, idx, base, base.Add(20*time.Second), 12_000, segA, false)
	insertTimeshiftManifestSegment(t, idx, base.Add(20*time.Second), base.Add(32*time.Second), 12_000, segB, false)

	manifest := buildFilteredManifest(sc, base.Unix(), base.Add(32*time.Second).Unix(), 0, sc.SegmentDuration, false)
	if manifest == "" {
		t.Fatal("buildFilteredManifest() returned empty manifest")
	}
	if strings.Contains(manifest, "#EXT-X-GAP") {
		t.Fatalf("manifest must not contain synthetic gaps for contiguous indexed wall-clock ranges:\n%s", manifest)
	}
	if !strings.Contains(manifest, segA) || !strings.Contains(manifest, segB) {
		t.Fatalf("manifest must include both archived segments, got:\n%s", manifest)
	}
}

func TestBuildFilteredManifestUsesSegmentTargetDurationForVODWindow(t *testing.T) {
	restoreProvider := setConfigManagerProviderForTest(func() configManager { return nil })
	defer restoreProvider()

	sc := &config.StreamConfig{
		StreamUID:       "timeshift_manifest_vod_target_duration",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 15, 13, 0, 0, 0, time.UTC)
	insertTimeshiftManifestSegment(t, idx, base, base.Add(10*time.Second), 10_000, "2026/04/15/13/segment_a.ts", false)
	insertTimeshiftManifestSegment(t, idx, base.Add(10*time.Second), base.Add(22*time.Second), 12_000, "2026/04/15/13/segment_b.ts", false)

	manifest := buildFilteredManifest(sc, base.Unix(), base.Add(600*time.Second).Unix(), 0, sc.SegmentDuration, false)
	if manifest == "" {
		t.Fatal("buildFilteredManifest() returned empty manifest")
	}
	if !strings.Contains(manifest, "#EXT-X-TARGETDURATION:12") {
		t.Fatalf("VOD target duration must follow max segment duration, got:\n%s", manifest)
	}
	if strings.Contains(manifest, "#EXT-X-TARGETDURATION:600") {
		t.Fatalf("VOD target duration must not use requested window length, got:\n%s", manifest)
	}
}

func TestBuildFilteredManifestFiltersVODBySegmentFilenameTime(t *testing.T) {
	restoreProvider := setConfigManagerProviderForTest(func() configManager { return nil })
	defer restoreProvider()

	sc := &config.StreamConfig{
		StreamUID:       "timeshift_manifest_vod_filename_time",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 29, 14, 0, 0, 0, time.Local)
	insidePath := "2026/04/29/14/segment_2026-04-29_14-00-10.ts"
	outsidePath := "2026/04/29/14/segment_2026-04-29_14-10-00.ts"

	insertTimeshiftManifestSegment(t, idx, base.Add(30*time.Minute), base.Add(30*time.Minute+10*time.Second), 10_000, insidePath, false)
	insertTimeshiftManifestSegment(t, idx, base.Add(20*time.Second), base.Add(30*time.Second), 10_000, outsidePath, false)

	manifest := buildFilteredManifest(sc, base.Unix(), base.Add(60*time.Second).Unix(), 0, sc.SegmentDuration, false)
	if manifest == "" {
		t.Fatal("buildFilteredManifest() returned empty manifest")
	}
	if !strings.Contains(manifest, insidePath) {
		t.Fatalf("manifest must include segment whose filename time is inside range, got:\n%s", manifest)
	}
	if strings.Contains(manifest, outsidePath) {
		t.Fatalf("manifest must exclude segment whose filename time is outside range, got:\n%s", manifest)
	}
}

func TestBuildFilteredManifestSplitsGapByStreamSegmentDuration(t *testing.T) {
	restoreProvider := setConfigManagerProviderForTest(func() configManager { return nil })
	defer restoreProvider()

	sc := &config.StreamConfig{
		StreamUID:       "timeshift_manifest_gap_chunks",
		OutputDir:       t.TempDir(),
		SegmentDuration: 7,
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 15, 14, 0, 0, 0, time.UTC)
	segA := "2026/04/15/14/segment_a.ts"
	insertTimeshiftManifestSegment(t, idx, base, base.Add(12*time.Second), 12_000, segA, false)

	manifest := buildFilteredManifest(sc, base.Unix(), base.Add(30*time.Second).Unix(), 0, sc.SegmentDuration, false)
	if manifest == "" {
		t.Fatal("buildFilteredManifest() returned empty manifest")
	}
	if !strings.Contains(manifest, segA) {
		t.Fatalf("manifest must include archived segment, got:\n%s", manifest)
	}

	// Tail gap = 18s, chunked by segment_duration=7s => 7s + 7s + 4s.
	if got := strings.Count(manifest, "#EXT-X-GAP"); got != 3 {
		t.Fatalf("gap tag count = %d, want 3\nmanifest:\n%s", got, manifest)
	}
	if got := strings.Count(manifest, "#EXTINF:7.000,\ngap.ts"); got != 2 {
		t.Fatalf("7s gap chunk count = %d, want 2\nmanifest:\n%s", got, manifest)
	}
	if !strings.Contains(manifest, "#EXTINF:4.000,\ngap.ts") {
		t.Fatalf("manifest must include final 4s gap chunk, got:\n%s", manifest)
	}
}

func TestBuildFilteredManifestNormalizesLegacyShortEndTimeRows(t *testing.T) {
	restoreProvider := setConfigManagerProviderForTest(func() configManager { return nil })
	defer restoreProvider()

	sc := &config.StreamConfig{
		StreamUID:       "timeshift_manifest_legacy_short_end",
		OutputDir:       t.TempDir(),
		SegmentDuration: 12,
	}
	idx := openTimeshiftIndex(t, sc.OutputDir)

	base := time.Date(2026, 4, 15, 15, 0, 0, 0, time.UTC)
	segA := "2026/04/15/15/segment_a.ts"
	segB := "2026/04/15/15/segment_b.ts"

	// Legacy inconsistent row: end_time indicates 1s coverage while playable
	// segment duration is 12s. Manifest must not insert a fake internal gap.
	insertTimeshiftManifestSegment(t, idx, base, base.Add(1*time.Second), 12_000, segA, false)
	insertTimeshiftManifestSegment(t, idx, base.Add(4*time.Second), base.Add(16*time.Second), 12_000, segB, false)

	manifest := buildFilteredManifest(sc, base.Unix(), base.Add(16*time.Second).Unix(), 0, sc.SegmentDuration, false)
	if manifest == "" {
		t.Fatal("buildFilteredManifest() returned empty manifest")
	}
	if strings.Contains(manifest, "#EXT-X-GAP") {
		t.Fatalf("manifest must not contain synthetic gap created by short legacy end_time:\n%s", manifest)
	}
	if !strings.Contains(manifest, segA) || !strings.Contains(manifest, segB) {
		t.Fatalf("manifest must include both segments, got:\n%s", manifest)
	}
}
