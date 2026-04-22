package hlswriter

import (
	"strings"
	"testing"
	"time"
	"videostream/internal/archiveindex"
	"videostream/internal/config"
)

func TestLivePlaylistStoreRoundTrip(t *testing.T) {
	streamUID := "live_store_roundtrip"
	t.Cleanup(func() {
		DeleteLivePlaylistSnapshot(streamUID)
	})

	GlobalLivePlaylistStore.Store(streamUID, []string{
		"#EXTM3U",
		"#EXT-X-MEDIA-SEQUENCE:7",
		"#EXTINF:4.000,",
		"2026/04/09/10/segment.ts",
	}, 7)

	content, ok := GlobalLivePlaylistStore.Load(streamUID)
	if !ok {
		t.Fatalf("Load(%q) returned missing entry", streamUID)
	}
	if !strings.Contains(content, "#EXT-X-MEDIA-SEQUENCE:7") {
		t.Fatalf("stored content missing media sequence: %s", content)
	}

	playlist, mediaSequence, ok := GlobalLivePlaylistStore.LoadForRestore(streamUID)
	if !ok {
		t.Fatalf("LoadForRestore(%q) returned missing entry", streamUID)
	}
	if mediaSequence != 7 {
		t.Fatalf("media sequence = %d, want 7", mediaSequence)
	}
	if len(playlist) == 0 || playlist[0] != "#EXTM3U" {
		t.Fatalf("playlist snapshot mismatch: %v", playlist)
	}
}

func TestLoadLivePlaylistIfExistsBootstrapsFromIndex(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       "live_bootstrap_from_index",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
	}
	t.Cleanup(func() {
		DeleteLivePlaylistSnapshot(sc.StreamUID)
	})

	idx, err := archiveindex.Acquire(sc.OutputDir)
	if err != nil {
		t.Fatalf("archiveindex.Acquire() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = archiveindex.Release(sc.OutputDir)
	})

	start := time.Date(2026, 4, 9, 10, 0, 0, 0, time.UTC)
	relPath := "2026/04/09/10/segment_2026-04-09_10-00-00.ts"
	if _, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     start,
		EndTime:       start.Add(4 * time.Second),
		DurationMS:    4000,
		Discontinuity: false,
		RelativePath:  relPath,
		SizeBytes:     2048,
		StorageState:  "local",
	}); err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
	if err := idx.UpsertLiveMediaSequence(nil, 12); err != nil {
		t.Fatalf("UpsertLiveMediaSequence() failed: %v", err)
	}

	seg := &SegmentState{}
	loadLivePlaylistIfExists(seg, sc)

	if !seg.Resumed {
		t.Fatal("loadLivePlaylistIfExists() must restore from archive index bootstrap")
	}
	if seg.MediaSequence != 12 {
		t.Fatalf("MediaSequence = %d, want 12", seg.MediaSequence)
	}
	joined := strings.Join(seg.LivePlaylist, "\n")
	if !strings.Contains(joined, relPath) {
		t.Fatalf("restored playlist missing segment path %q:\n%s", relPath, joined)
	}
}

func TestLoadLivePlaylistIfExistsBootstrapsArchiveDisabledFromLiveState(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       "live_bootstrap_archive_disabled",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
		ArchiveDisabled: true,
	}
	t.Cleanup(func() {
		DeleteLivePlaylistSnapshot(sc.StreamUID)
	})

	idx, err := archiveindex.Acquire(sc.OutputDir)
	if err != nil {
		t.Fatalf("archiveindex.Acquire() failed: %v", err)
	}
	t.Cleanup(func() {
		_ = archiveindex.Release(sc.OutputDir)
	})

	snapshot := "#EXTM3U\n#EXT-X-VERSION:8\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:9\n#EXTINF:4.000,\n2026/04/09/10/segment_2026-04-09_10-00-00.ts\n"
	if err := idx.UpsertLiveState(nil, 9, snapshot); err != nil {
		t.Fatalf("UpsertLiveState() failed: %v", err)
	}

	seg := &SegmentState{}
	loadLivePlaylistIfExists(seg, sc)

	if !seg.Resumed {
		t.Fatal("archive-disabled bootstrap must restore from live_state snapshot")
	}
	if seg.MediaSequence != 9 {
		t.Fatalf("MediaSequence = %d, want 9", seg.MediaSequence)
	}
	joined := strings.Join(seg.LivePlaylist, "\n")
	if !strings.Contains(joined, "#EXT-X-MEDIA-SEQUENCE:9") {
		t.Fatalf("restored playlist missing media sequence:\n%s", joined)
	}
	if !strings.Contains(joined, "segment_2026-04-09_10-00-00.ts") {
		t.Fatalf("restored playlist missing segment path:\n%s", joined)
	}
}
