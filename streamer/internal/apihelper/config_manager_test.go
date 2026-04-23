package apihelper

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"videostream/internal/config"
)

func newTestConfigManager(t *testing.T) *ConfigManager {
	t.Helper()
	return &ConfigManager{
		path: filepath.Join(t.TempDir(), "config.toml"),
		cfg: &config.Config{
			BaseArchiveDir:          "/var/www/media",
			OffloadWorkers:          4,
			OffloadSweepIntervalMin: 5,
			OffloadLeaseTimeoutMin:  10,
			StorageBackends: []config.StorageBackendConfig{
				{Name: "s3-main", Type: "s3"},
				{Name: "sftp-backup", Type: "sftp"},
			},
			Streams: []config.StreamConfig{},
		},
	}
}

func TestSaveStreamAddAndUpdateReplace(t *testing.T) {
	cm := newTestConfigManager(t)
	cm.cfg.HLSDurabilitySyncMode = config.HLSDurabilitySyncModeBatch

	add := config.StreamConfig{
		StreamUID:                  "stream1",
		InputURL:                   "rtsp://example.com/stream1",
		EnableRTSP:                 true,
		MountPath:                  "/cam/one",
		SegmentDuration:            10,
		ArchiveOffloadBackend:      "s3-main",
		ArchiveLocalRetentionHours: 24,
	}

	isNew, stored, err := cm.SaveStream(add, StreamSaveModeAdd)
	if err != nil {
		t.Fatalf("SaveStream(add) failed: %v", err)
	}
	if !isNew {
		t.Fatalf("expected new stream, got isNew=%v", isNew)
	}
	if stored.MountPath != "cam/one" {
		t.Fatalf("expected normalized mount path cam/one, got %s", stored.MountPath)
	}
	if stored.ArchiveOffloadBackend != "s3-main" {
		t.Fatalf("expected offload backend s3-main, got %s", stored.ArchiveOffloadBackend)
	}
	if stored.ArchiveLocalRetentionHours != 24 {
		t.Fatalf("expected local retention 24, got %d", stored.ArchiveLocalRetentionHours)
	}
	if stored.HLSDurabilitySyncMode != config.HLSDurabilitySyncModeBatch {
		t.Fatalf("expected stream mode %q, got %q", config.HLSDurabilitySyncModeBatch, stored.HLSDurabilitySyncMode)
	}

	update := config.StreamConfig{
		StreamUID:                  "stream1",
		InputURL:                   "rtsp://example.com/stream1-upd",
		EnableRTSP:                 true,
		MountPath:                  "/cam/one-upd",
		SegmentDuration:            12,
		ArchiveOffloadBackend:      "",
		ArchiveLocalRetentionHours: 0,
	}
	isNew, stored, err = cm.SaveStream(update, StreamSaveModeUpdateReplace)
	if err != nil {
		t.Fatalf("SaveStream(update) failed: %v", err)
	}
	if isNew {
		t.Fatalf("expected replace existing stream, got isNew=%v", isNew)
	}
	if stored.MountPath != "cam/one-upd" {
		t.Fatalf("expected updated mount path cam/one-upd, got %s", stored.MountPath)
	}
	if stored.ArchiveOffloadBackend != "" {
		t.Fatalf("expected offload backend to be cleared, got %s", stored.ArchiveOffloadBackend)
	}
	if stored.ArchiveLocalRetentionHours != 0 {
		t.Fatalf("expected local retention 0, got %d", stored.ArchiveLocalRetentionHours)
	}
	if stored.HLSDurabilitySyncMode != config.HLSDurabilitySyncModeBatch {
		t.Fatalf("expected stream mode %q after update, got %q", config.HLSDurabilitySyncModeBatch, stored.HLSDurabilitySyncMode)
	}

	if err := cm.SaveToDisk(); err != nil {
		t.Fatalf("SaveToDisk() failed: %v", err)
	}
}

func TestSaveStreamAppliesGlobalHLSDurabilityMode(t *testing.T) {
	cm := newTestConfigManager(t)
	cm.cfg.HLSDurabilitySyncMode = config.HLSDurabilitySyncModeBatch

	add := config.StreamConfig{
		StreamUID:       "stream_mode",
		InputURL:        "rtsp://example.com/stream_mode",
		EnableHLS:       true,
		EnableRTSP:      false,
		SegmentDuration: 10,
	}

	_, stored, err := cm.SaveStream(add, StreamSaveModeAdd)
	if err != nil {
		t.Fatalf("SaveStream(add) failed: %v", err)
	}
	if stored.HLSDurabilitySyncMode != config.HLSDurabilitySyncModeBatch {
		t.Fatalf("HLSDurabilitySyncMode = %q, want %q", stored.HLSDurabilitySyncMode, config.HLSDurabilitySyncModeBatch)
	}
}

func TestSaveStreamRejectsDuplicateAndMissingUpdate(t *testing.T) {
	cm := newTestConfigManager(t)

	sc := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/one",
		SegmentDuration: 10,
	}

	if _, _, err := cm.SaveStream(sc, StreamSaveModeAdd); err != nil {
		t.Fatalf("initial add failed: %v", err)
	}

	if _, _, err := cm.SaveStream(sc, StreamSaveModeAdd); err == nil {
		t.Fatal("expected duplicate add error")
	}

	missing := config.StreamConfig{
		StreamUID:       "stream_missing",
		InputURL:        "rtsp://example.com/missing",
		EnableRTSP:      true,
		MountPath:       "/cam/missing",
		SegmentDuration: 10,
	}
	if _, _, err := cm.SaveStream(missing, StreamSaveModeUpdateReplace); err == nil {
		t.Fatal("expected update-replace error for missing stream")
	}
}

func TestSaveStreamRejectsMountConflicts(t *testing.T) {
	cm := newTestConfigManager(t)

	s1 := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/shared",
		SegmentDuration: 10,
	}
	if _, _, err := cm.SaveStream(s1, StreamSaveModeAdd); err != nil {
		t.Fatalf("initial add failed: %v", err)
	}

	s2 := config.StreamConfig{
		StreamUID:       "stream2",
		InputURL:        "rtsp://example.com/stream2",
		EnableRTSP:      true,
		MountPath:       "/cam/shared",
		SegmentDuration: 10,
	}
	if _, _, err := cm.SaveStream(s2, StreamSaveModeAdd); err == nil {
		t.Fatal("expected mount_path conflict error")
	}
}

func TestSaveStreamRejectsDuplicateOutputDir(t *testing.T) {
	cm := newTestConfigManager(t)

	first := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableHLS:       true,
		EnableRTSP:      false,
		OutputDir:       "/var/www/media/shared",
		SegmentDuration: 10,
	}
	if _, _, err := cm.SaveStream(first, StreamSaveModeAdd); err != nil {
		t.Fatalf("SaveStream(first) failed: %v", err)
	}

	second := config.StreamConfig{
		StreamUID:       "stream2",
		InputURL:        "rtsp://example.com/stream2",
		EnableHLS:       true,
		EnableRTSP:      false,
		OutputDir:       "/var/www/media/shared",
		SegmentDuration: 10,
	}
	if _, _, err := cm.SaveStream(second, StreamSaveModeAdd); err == nil {
		t.Fatal("expected duplicate output_dir error")
	}
}

func TestNormalizeForAPIDefaultsAndValidation(t *testing.T) {
	sc := config.StreamConfig{
		StreamUID:                  "stream1",
		InputURL:                   "rtsp://example.com/stream1",
		EnableHLS:                  true,
		EnableRTSP:                 false,
		SegmentDuration:            10,
		ArchiveOffloadBackend:      "s3-main",
		ArchiveLocalRetentionHours: 6,
	}
	norm, err := normalizeForAPI(sc, "/var/www/media", map[string]struct{}{
		"s3-main": {},
	}, config.HLSDurabilitySyncModeBatch)
	if err != nil {
		t.Fatalf("normalizeForAPI() failed: %v", err)
	}
	if norm.OutputDir != "/var/www/media/stream1" {
		t.Fatalf("expected default output dir /var/www/media/stream1, got %s", norm.OutputDir)
	}
	if norm.ArchiveOffloadBackend != "s3-main" {
		t.Fatalf("expected offload backend s3-main, got %s", norm.ArchiveOffloadBackend)
	}
	if norm.ArchiveLocalRetentionHours != 6 {
		t.Fatalf("expected local retention 6, got %d", norm.ArchiveLocalRetentionHours)
	}

	invalidNoOutputs := config.StreamConfig{
		StreamUID:       "stream2",
		InputURL:        "rtsp://example.com/stream2",
		EnableHLS:       false,
		EnableRTSP:      false,
		SegmentDuration: 10,
	}
	if _, err := normalizeForAPI(invalidNoOutputs, "/var/www/media", nil, config.HLSDurabilitySyncModeBatch); err == nil {
		t.Fatal("expected error when both enable_hls and enable_rtsp are false")
	}

	invalidRTSP := config.StreamConfig{
		StreamUID:       "stream3",
		InputURL:        "rtsp://example.com/stream3",
		EnableHLS:       false,
		EnableRTSP:      true,
		SegmentDuration: 10,
	}
	if _, err := normalizeForAPI(invalidRTSP, "/var/www/media", nil, config.HLSDurabilitySyncModeBatch); err == nil {
		t.Fatal("expected error when rtsp enabled without mounts")
	}

	invalidCodec := config.StreamConfig{
		StreamUID:           "stream4",
		InputURL:            "rtsp://example.com/stream4",
		EnableRTSP:          true,
		MountPath:           "/cam/codec",
		SegmentDuration:     10,
		TranscodeVideoCodec: "vp9",
	}
	if _, err := normalizeForAPI(invalidCodec, "/var/www/media", nil, config.HLSDurabilitySyncModeBatch); err == nil {
		t.Fatal("expected error for unsupported video codec")
	}

	invalidBackend := config.StreamConfig{
		StreamUID:             "stream5",
		InputURL:              "rtsp://example.com/stream5",
		EnableHLS:             true,
		SegmentDuration:       10,
		ArchiveOffloadBackend: "unknown-backend",
	}
	if _, err := normalizeForAPI(invalidBackend, "/var/www/media", map[string]struct{}{
		"s3-main": {},
	}, config.HLSDurabilitySyncModeBatch); err == nil {
		t.Fatal("expected error for unknown archive_offload_backend")
	}

	invalidRetention := config.StreamConfig{
		StreamUID:                  "stream6",
		InputURL:                   "rtsp://example.com/stream6",
		EnableHLS:                  true,
		SegmentDuration:            10,
		ArchiveOffloadBackend:      "",
		ArchiveLocalRetentionHours: -1,
	}
	if _, err := normalizeForAPI(invalidRetention, "/var/www/media", map[string]struct{}{
		"s3-main": {},
	}, config.HLSDurabilitySyncModeBatch); err == nil {
		t.Fatal("expected error for negative archive_local_retention_hours")
	}

	localOnly := config.StreamConfig{
		StreamUID:                  "stream7",
		InputURL:                   "rtsp://example.com/stream7",
		EnableHLS:                  true,
		SegmentDuration:            10,
		ArchiveOffloadBackend:      "",
		ArchiveLocalRetentionHours: 12,
	}
	normLocalOnly, err := normalizeForAPI(localOnly, "/var/www/media", map[string]struct{}{
		"s3-main": {},
	}, config.HLSDurabilitySyncModeBatch)
	if err != nil {
		t.Fatalf("local-only normalizeForAPI() failed: %v", err)
	}
	if normLocalOnly.ArchiveOffloadBackend != "" {
		t.Fatalf("expected empty offload backend for local-only mode, got %s", normLocalOnly.ArchiveOffloadBackend)
	}
	if normLocalOnly.ArchiveLocalRetentionHours != 12 {
		t.Fatalf("expected local retention 12, got %d", normLocalOnly.ArchiveLocalRetentionHours)
	}
}

func TestGetConfigReturnsCopy(t *testing.T) {
	cm := newTestConfigManager(t)
	sc := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/one",
		SegmentDuration: 10,
	}
	if _, _, err := cm.SaveStream(sc, StreamSaveModeAdd); err != nil {
		t.Fatalf("SaveStream() failed: %v", err)
	}

	got := cm.GetConfig()
	got.Streams[0].StreamUID = "mutated"
	got.StorageBackends[0].Name = "mutated-backend"

	gotAgain := cm.GetConfig()
	if gotAgain.Streams[0].StreamUID != "stream1" {
		t.Fatalf("expected internal config to stay immutable, got %s", gotAgain.Streams[0].StreamUID)
	}
	if gotAgain.StorageBackends[0].Name != "s3-main" {
		t.Fatalf("expected storage_backends copy to stay immutable, got %s", gotAgain.StorageBackends[0].Name)
	}
}

func TestRemoveFindHelpers(t *testing.T) {
	cm := newTestConfigManager(t)
	add := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/one",
		SegmentDuration: 10,
	}
	if _, _, err := cm.SaveStream(add, StreamSaveModeAdd); err != nil {
		t.Fatalf("SaveStream(add) failed: %v", err)
	}

	if idx := cm.FindIndexByUID("stream1"); idx != 0 {
		t.Fatalf("expected index 0, got %d", idx)
	}
	found, ok := cm.FindStreamByUID("stream1")
	if !ok || !strings.EqualFold(found.StreamUID, "stream1") {
		t.Fatalf("expected FindStreamByUID to return stream1, got %#v", found)
	}
	if !cm.IsStreamExists("stream1") {
		t.Fatal("expected stream1 to exist")
	}

	if ok := cm.RemoveStream("stream1"); !ok {
		t.Fatal("expected remove existing stream to return true")
	}
	if cm.IsStreamExists("stream1") {
		t.Fatal("expected stream1 to be removed")
	}
	if ok := cm.RemoveStream("stream_missing"); ok {
		t.Fatal("expected remove missing stream to return false")
	}
}

func TestConfigManagerConcurrentSaveAndRemove(t *testing.T) {
	cm := newTestConfigManager(t)
	uid := "stream-race"

	makeStream := func(seq int) config.StreamConfig {
		return config.StreamConfig{
			StreamUID:       uid,
			InputURL:        fmt.Sprintf("rtsp://example.com/%d", seq),
			EnableRTSP:      true,
			MountPath:       "/cam/race",
			SegmentDuration: 10,
		}
	}

	if _, _, err := cm.SaveStream(makeStream(0), StreamSaveModeAdd); err != nil {
		t.Fatalf("initial SaveStream(add) failed: %v", err)
	}

	isExpected := func(err error) bool {
		if err == nil {
			return true
		}
		msg := err.Error()
		return strings.Contains(msg, "stream not found") || strings.Contains(msg, "stream_uid already exists")
	}

	var wg sync.WaitGroup
	const workers = 6
	const iterations = 250

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				sc := makeStream(worker*iterations + i + 1)
				if _, _, err := cm.SaveStream(sc, StreamSaveModeUpdateReplace); err != nil {
					if !isExpected(err) {
						t.Errorf("SaveStream(update) unexpected error: %v", err)
					}
					if _, _, addErr := cm.SaveStream(sc, StreamSaveModeAdd); addErr != nil && !isExpected(addErr) {
						t.Errorf("SaveStream(add) unexpected error: %v", addErr)
					}
				}

				if i%5 == 0 {
					_ = cm.RemoveStream(uid)
					if _, _, addErr := cm.SaveStream(sc, StreamSaveModeAdd); addErr != nil && !isExpected(addErr) {
						t.Errorf("SaveStream(add after remove) unexpected error: %v", addErr)
					}
				}
			}
		}(w)
	}

	wg.Wait()

	if !cm.IsStreamExists(uid) {
		if _, _, err := cm.SaveStream(makeStream(999999), StreamSaveModeAdd); err != nil {
			t.Fatalf("final SaveStream(add) failed: %v", err)
		}
	}
}
