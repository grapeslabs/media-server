package apihelper

import (
	"path/filepath"
	"strings"
	"testing"
	"videostream/internal/config"
)

func newTestConfigManager(t *testing.T) *ConfigManager {
	t.Helper()
	return &ConfigManager{
		path: filepath.Join(t.TempDir(), "config.toml"),
		cfg: &config.Config{
			BaseArchiveDir: "/var/www/media",
			Streams:        []config.StreamConfig{},
		},
	}
}

func TestSaveStreamAddAndUpdateReplace(t *testing.T) {
	cm := newTestConfigManager(t)

	add := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableRTSP:      true,
		MountPath:       "/cam/one",
		SegmentDuration: 10,
	}

	isNew, stored, err := cm.SaveStream(add, StreamSaveModeAdd)
	if err != nil {
		t.Fatalf("SaveStream(add) failed: %v", err)
	}
	if !isNew || stored == nil {
		t.Fatalf("expected new stream, got isNew=%v stored=%v", isNew, stored)
	}
	if stored.MountPath != "cam/one" {
		t.Fatalf("expected normalized mount path cam/one, got %s", stored.MountPath)
	}

	update := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1-upd",
		EnableRTSP:      true,
		MountPath:       "/cam/one-upd",
		SegmentDuration: 12,
	}
	isNew, stored, err = cm.SaveStream(update, StreamSaveModeUpdateReplace)
	if err != nil {
		t.Fatalf("SaveStream(update) failed: %v", err)
	}
	if isNew || stored == nil {
		t.Fatalf("expected replace existing stream, got isNew=%v stored=%v", isNew, stored)
	}
	if stored.MountPath != "cam/one-upd" {
		t.Fatalf("expected updated mount path cam/one-upd, got %s", stored.MountPath)
	}

	if err := cm.SaveToDisk(); err != nil {
		t.Fatalf("SaveToDisk() failed: %v", err)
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

func TestNormalizeForAPIDefaultsAndValidation(t *testing.T) {
	sc := config.StreamConfig{
		StreamUID:       "stream1",
		InputURL:        "rtsp://example.com/stream1",
		EnableHLS:       true,
		EnableRTSP:      false,
		SegmentDuration: 10,
	}
	norm, err := normalizeForAPI(sc, "/var/www/media")
	if err != nil {
		t.Fatalf("normalizeForAPI() failed: %v", err)
	}
	if norm.OutputDir != "/var/www/media/stream1" {
		t.Fatalf("expected default output dir /var/www/media/stream1, got %s", norm.OutputDir)
	}

	invalidNoOutputs := config.StreamConfig{
		StreamUID:       "stream2",
		InputURL:        "rtsp://example.com/stream2",
		EnableHLS:       false,
		EnableRTSP:      false,
		SegmentDuration: 10,
	}
	if _, err := normalizeForAPI(invalidNoOutputs, "/var/www/media"); err == nil {
		t.Fatal("expected error when both enable_hls and enable_rtsp are false")
	}

	invalidRTSP := config.StreamConfig{
		StreamUID:       "stream3",
		InputURL:        "rtsp://example.com/stream3",
		EnableHLS:       false,
		EnableRTSP:      true,
		SegmentDuration: 10,
	}
	if _, err := normalizeForAPI(invalidRTSP, "/var/www/media"); err == nil {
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
	if _, err := normalizeForAPI(invalidCodec, "/var/www/media"); err == nil {
		t.Fatal("expected error for unsupported video codec")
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

	gotAgain := cm.GetConfig()
	if gotAgain.Streams[0].StreamUID != "stream1" {
		t.Fatalf("expected internal config to stay immutable, got %s", gotAgain.Streams[0].StreamUID)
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
	found := cm.FindStreamByUID("stream1")
	if found == nil || !strings.EqualFold(found.StreamUID, "stream1") {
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
