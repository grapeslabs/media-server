package apihelper

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"videostream/internal/config"

	"github.com/BurntSushi/toml"
)

func newRepresentativeConfigManager(t *testing.T) *ConfigManager {
	t.Helper()

	cm := &ConfigManager{
		path: filepath.Join(t.TempDir(), "config.toml"),
		cfg: &config.Config{
			RTSPAddress:             ":9554",
			RTSPWriteQueueSize:      4096,
			OffloadWorkers:          7,
			OffloadSweepIntervalMin: 11,
			OffloadLeaseTimeoutMin:  13,
			StorageBackends: []config.StorageBackendConfig{
				{
					Name:            "s3-main",
					Type:            "s3",
					Endpoint:        "s3.example.com",
					Bucket:          "archive",
					AccessKeyID:     "key",
					SecretAccessKey: "secret",
					UseSSL:          false,
				},
			},
			Streams:                  []config.StreamConfig{},
			APIType:                  "tcp",
			LogLevel:                 "error",
			APIUnixSocket:            "/tmp/videostream.sock",
			APIListenAddr:            "127.0.0.1:18555",
			BaseArchiveDir:           "/srv/media",
			ArchiveDir:               "/srv/media/archive",
			StatusFileDir:            "/srv/media/status",
			ArchiveLifetime:          45,
			HLSGapTags:               false,
			CameraScanEnabled:        true,
			CameraScanMaxHosts:       128,
			CameraScanMaxConcurrent:  2,
			CameraScanHostWorkers:    32,
			CameraScanPortTimeoutMS:  750,
			CameraScanProbeTimeoutMS: 3000,
			CameraScanResultTTLMin:   60,
			CameraScanScreenshotDir:  "/srv/media/status/camera_scan/screenshots",
			CameraScanPrivateOnly:    true,
			CameraScanCommonPorts:    []int{554, 8554, 9000},
		},
	}

	stream := config.StreamConfig{
		StreamUID:                  "cam-primary",
		InputURL:                   "rtsp://example.com/live",
		OutputDir:                  "/srv/media/cam-primary",
		SegmentDuration:            12,
		MountPath:                  "/cam/live",
		TranscodeMountPath:         "/cam/live-hevc",
		EnableHLS:                  true,
		EnableRTSP:                 true,
		ArchiveDepthHours:          72,
		ArchiveDisabled:            true,
		ArchiveOffloadBackend:      "s3-main",
		ArchiveLocalRetentionHours: 48,
		TranscodeVideoCodec:        "h265",
		TranscodeAudioCodec:        "aac",
	}
	if _, _, err := cm.SaveStream(stream, StreamSaveModeAdd); err != nil {
		t.Fatalf("SaveStream(add) failed: %v", err)
	}
	cm.streamRevisions["cam-primary"] = 7

	return cm
}

func mustEncodeConfig(t *testing.T, cfg *config.Config) []byte {
	t.Helper()

	var buf bytes.Buffer
	if err := encodeConfigForPersist(&buf, cfg); err != nil {
		t.Fatalf("Encode() failed: %v", err)
	}
	return buf.Bytes()
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q) failed: %v", path, err)
	}
	return data
}

func mustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()

	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("WriteFile(%q) failed: %v", path, err)
	}
}

func assertOnlyConfigFileInDir(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q) failed: %v", dir, err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.toml" {
		t.Fatalf("unexpected directory entries: %+v", entries)
	}
}

func assertConfigStillLoads(t *testing.T, path string) {
	t.Helper()

	if _, err := config.Load(path); err != nil {
		t.Fatalf("config.Load(%q) failed: %v", path, err)
	}
}

func withPersistHooks(t *testing.T) {
	t.Helper()

	origCreateTempFile := persistCreateTempFile
	origRenameFile := persistRenameFile

	t.Cleanup(func() {
		persistCreateTempFile = origCreateTempFile
		persistRenameFile = origRenameFile
	})
}

type failingTempFile struct {
	*os.File
	writeErr error
	syncErr  error
}

func (f *failingTempFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return f.File.Write(p)
}

func (f *failingTempFile) Sync() error {
	if f.syncErr != nil {
		return f.syncErr
	}
	return f.File.Sync()
}

func TestSaveToDiskReplacesFileAtomically(t *testing.T) {
	cm := newRepresentativeConfigManager(t)
	dir := filepath.Dir(cm.path)
	original := []byte("legacy = true\n")
	mustWriteFile(t, cm.path, original)

	withPersistHooks(t)

	var tempPath string
	persistCreateTempFile = func(dir, pattern string) (persistFile, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return nil, err
		}
		tempPath = f.Name()
		return f, nil
	}

	if err := cm.SaveToDisk(); err != nil {
		t.Fatalf("SaveToDisk() failed: %v", err)
	}

	saved := mustReadFile(t, cm.path)
	if bytes.Equal(saved, original) {
		t.Fatal("expected saved config to replace previous file contents")
	}
	if tempPath == "" {
		t.Fatal("expected temp file path to be captured")
	}
	if filepath.Dir(tempPath) != dir {
		t.Fatalf("temp file dir = %q, want %q", filepath.Dir(tempPath), dir)
	}
	if _, err := os.Stat(tempPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp file %q still exists after save: %v", tempPath, err)
	}

	var decoded map[string]any
	if _, err := toml.Decode(string(saved), &decoded); err != nil {
		t.Fatalf("saved config is not parseable TOML: %v", err)
	}
	assertOnlyConfigFileInDir(t, dir)
}

func TestSaveToDiskRoundTripsThroughConfigLoad(t *testing.T) {
	cm := newRepresentativeConfigManager(t)
	if err := cm.SaveToDisk(); err != nil {
		t.Fatalf("SaveToDisk() failed: %v", err)
	}

	saved := mustReadFile(t, cm.path)
	for _, helperKey := range [][]byte{
		[]byte("playlist_path"),
		[]byte("PlaylistPath"),
		[]byte("stream_revisions"),
		[]byte("streamRevisions"),
	} {
		if bytes.Contains(saved, helperKey) {
			t.Fatalf("saved config leaked helper-only key %q", helperKey)
		}
	}

	loaded, err := config.Load(cm.path)
	if err != nil {
		t.Fatalf("config.Load() failed: %v", err)
	}

	if loaded.RTSPAddress != cm.cfg.RTSPAddress {
		t.Fatalf("RTSPAddress = %q, want %q", loaded.RTSPAddress, cm.cfg.RTSPAddress)
	}
	if loaded.RTSPWriteQueueSize != cm.cfg.RTSPWriteQueueSize {
		t.Fatalf("RTSPWriteQueueSize = %d, want %d", loaded.RTSPWriteQueueSize, cm.cfg.RTSPWriteQueueSize)
	}
	if loaded.OffloadWorkers != cm.cfg.OffloadWorkers {
		t.Fatalf("OffloadWorkers = %d, want %d", loaded.OffloadWorkers, cm.cfg.OffloadWorkers)
	}
	if loaded.OffloadSweepIntervalMin != cm.cfg.OffloadSweepIntervalMin {
		t.Fatalf("OffloadSweepIntervalMin = %d, want %d", loaded.OffloadSweepIntervalMin, cm.cfg.OffloadSweepIntervalMin)
	}
	if loaded.OffloadLeaseTimeoutMin != cm.cfg.OffloadLeaseTimeoutMin {
		t.Fatalf("OffloadLeaseTimeoutMin = %d, want %d", loaded.OffloadLeaseTimeoutMin, cm.cfg.OffloadLeaseTimeoutMin)
	}
	if loaded.APIType != cm.cfg.APIType {
		t.Fatalf("APIType = %q, want %q", loaded.APIType, cm.cfg.APIType)
	}
	if loaded.APIListenAddr != cm.cfg.APIListenAddr {
		t.Fatalf("APIListenAddr = %q, want %q", loaded.APIListenAddr, cm.cfg.APIListenAddr)
	}
	if loaded.LogLevel != cm.cfg.LogLevel {
		t.Fatalf("LogLevel = %q, want %q", loaded.LogLevel, cm.cfg.LogLevel)
	}
	if loaded.BaseArchiveDir != cm.cfg.BaseArchiveDir {
		t.Fatalf("BaseArchiveDir = %q, want %q", loaded.BaseArchiveDir, cm.cfg.BaseArchiveDir)
	}
	if loaded.ArchiveLifetime != cm.cfg.ArchiveLifetime {
		t.Fatalf("ArchiveLifetime = %d, want %d", loaded.ArchiveLifetime, cm.cfg.ArchiveLifetime)
	}
	if loaded.CameraScanScreenshotDir != cm.cfg.CameraScanScreenshotDir {
		t.Fatalf("CameraScanScreenshotDir = %q, want %q", loaded.CameraScanScreenshotDir, cm.cfg.CameraScanScreenshotDir)
	}
	if len(loaded.StorageBackends) != len(cm.cfg.StorageBackends) {
		t.Fatalf("StorageBackends count = %d, want %d", len(loaded.StorageBackends), len(cm.cfg.StorageBackends))
	}
	if len(loaded.StorageBackends) > 0 {
		gotBackend := loaded.StorageBackends[0]
		wantBackend := cm.cfg.StorageBackends[0]
		if gotBackend.Name != wantBackend.Name {
			t.Fatalf("StorageBackends[0].Name = %q, want %q", gotBackend.Name, wantBackend.Name)
		}
		if gotBackend.Type != wantBackend.Type {
			t.Fatalf("StorageBackends[0].Type = %q, want %q", gotBackend.Type, wantBackend.Type)
		}
		if gotBackend.Endpoint != wantBackend.Endpoint {
			t.Fatalf("StorageBackends[0].Endpoint = %q, want %q", gotBackend.Endpoint, wantBackend.Endpoint)
		}
		if gotBackend.Bucket != wantBackend.Bucket {
			t.Fatalf("StorageBackends[0].Bucket = %q, want %q", gotBackend.Bucket, wantBackend.Bucket)
		}
		if gotBackend.AccessKeyID != wantBackend.AccessKeyID {
			t.Fatalf("StorageBackends[0].AccessKeyID = %q, want %q", gotBackend.AccessKeyID, wantBackend.AccessKeyID)
		}
		if gotBackend.SecretAccessKey != wantBackend.SecretAccessKey {
			t.Fatalf("StorageBackends[0].SecretAccessKey = %q, want %q", gotBackend.SecretAccessKey, wantBackend.SecretAccessKey)
		}
		if gotBackend.UseSSL != wantBackend.UseSSL {
			t.Fatalf("StorageBackends[0].UseSSL = %t, want %t", gotBackend.UseSSL, wantBackend.UseSSL)
		}
	}
	if !reflect.DeepEqual(loaded.CameraScanCommonPorts, cm.cfg.CameraScanCommonPorts) {
		t.Fatalf("CameraScanCommonPorts = %#v, want %#v", loaded.CameraScanCommonPorts, cm.cfg.CameraScanCommonPorts)
	}
	if len(loaded.Streams) != 1 {
		t.Fatalf("loaded %d streams, want 1", len(loaded.Streams))
	}

	got := loaded.Streams[0]
	want := cm.cfg.Streams[0]
	if got.StreamUID != want.StreamUID {
		t.Fatalf("StreamUID = %q, want %q", got.StreamUID, want.StreamUID)
	}
	if got.InputURL != want.InputURL {
		t.Fatalf("InputURL = %q, want %q", got.InputURL, want.InputURL)
	}
	if got.OutputDir != want.OutputDir {
		t.Fatalf("OutputDir = %q, want %q", got.OutputDir, want.OutputDir)
	}
	if got.SegmentDuration != want.SegmentDuration {
		t.Fatalf("SegmentDuration = %d, want %d", got.SegmentDuration, want.SegmentDuration)
	}
	if got.MountPath != want.MountPath {
		t.Fatalf("MountPath = %q, want %q", got.MountPath, want.MountPath)
	}
	if got.TranscodeMountPath != want.TranscodeMountPath {
		t.Fatalf("TranscodeMountPath = %q, want %q", got.TranscodeMountPath, want.TranscodeMountPath)
	}
	if got.EnableHLS != want.EnableHLS {
		t.Fatalf("EnableHLS = %t, want %t", got.EnableHLS, want.EnableHLS)
	}
	if got.EnableRTSP != want.EnableRTSP {
		t.Fatalf("EnableRTSP = %t, want %t", got.EnableRTSP, want.EnableRTSP)
	}
	if got.ArchiveDepthHours != want.ArchiveDepthHours {
		t.Fatalf("ArchiveDepthHours = %d, want %d", got.ArchiveDepthHours, want.ArchiveDepthHours)
	}
	if got.ArchiveDisabled != want.ArchiveDisabled {
		t.Fatalf("ArchiveDisabled = %t, want %t", got.ArchiveDisabled, want.ArchiveDisabled)
	}
	if got.ArchiveOffloadBackend != want.ArchiveOffloadBackend {
		t.Fatalf("ArchiveOffloadBackend = %q, want %q", got.ArchiveOffloadBackend, want.ArchiveOffloadBackend)
	}
	if got.ArchiveLocalRetentionHours != want.ArchiveLocalRetentionHours {
		t.Fatalf("ArchiveLocalRetentionHours = %d, want %d", got.ArchiveLocalRetentionHours, want.ArchiveLocalRetentionHours)
	}
	if got.TranscodeVideoCodec != want.TranscodeVideoCodec {
		t.Fatalf("TranscodeVideoCodec = %q, want %q", got.TranscodeVideoCodec, want.TranscodeVideoCodec)
	}
	if got.TranscodeAudioCodec != want.TranscodeAudioCodec {
		t.Fatalf("TranscodeAudioCodec = %q, want %q", got.TranscodeAudioCodec, want.TranscodeAudioCodec)
	}
	if got.PlaylistPath == "" {
		t.Fatal("expected config.Load() to restore derived playlist path")
	}
}

func TestSaveToDiskKeepsExistingConfigOnWriteFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		writeErr error
		syncErr  error
	}{
		{
			name:     "encode failure",
			writeErr: errors.New("write failed"),
		},
		{
			name:    "sync failure",
			syncErr: errors.New("sync failed"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cm := newRepresentativeConfigManager(t)
			originalCM := newRepresentativeConfigManager(t)
			originalCM.cfg.RTSPAddress = ":8554"
			originalBytes := mustEncodeConfig(t, originalCM.cfg)
			mustWriteFile(t, cm.path, originalBytes)

			withPersistHooks(t)

			var tempPath string
			persistCreateTempFile = func(dir, pattern string) (persistFile, error) {
				f, err := os.CreateTemp(dir, pattern)
				if err != nil {
					return nil, err
				}
				tempPath = f.Name()
				return &failingTempFile{
					File:     f,
					writeErr: tc.writeErr,
					syncErr:  tc.syncErr,
				}, nil
			}

			err := cm.SaveToDisk()
			if err == nil {
				t.Fatal("SaveToDisk() succeeded, want error")
			}
			if tc.writeErr != nil && !errors.Is(err, tc.writeErr) {
				t.Fatalf("SaveToDisk() error = %v, want %v", err, tc.writeErr)
			}
			if tc.syncErr != nil && !errors.Is(err, tc.syncErr) {
				t.Fatalf("SaveToDisk() error = %v, want %v", err, tc.syncErr)
			}

			if got := mustReadFile(t, cm.path); !bytes.Equal(got, originalBytes) {
				t.Fatalf("config bytes changed after failure\n got: %q\nwant: %q", got, originalBytes)
			}
			if _, statErr := os.Stat(tempPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("temp file %q still exists after failure: %v", tempPath, statErr)
			}
			assertOnlyConfigFileInDir(t, filepath.Dir(cm.path))
			assertConfigStillLoads(t, cm.path)
		})
	}
}

func TestSaveToDiskCleansTempFileOnRenameFailure(t *testing.T) {
	cm := newRepresentativeConfigManager(t)
	originalCM := newRepresentativeConfigManager(t)
	originalCM.cfg.RTSPAddress = ":8554"
	originalBytes := mustEncodeConfig(t, originalCM.cfg)
	mustWriteFile(t, cm.path, originalBytes)

	withPersistHooks(t)

	renameErr := errors.New("rename failed")
	var tempPath string
	var renameOld string
	var renameNew string

	persistCreateTempFile = func(dir, pattern string) (persistFile, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return nil, err
		}
		tempPath = f.Name()
		return f, nil
	}
	persistRenameFile = func(oldPath, newPath string) error {
		renameOld = oldPath
		renameNew = newPath
		return renameErr
	}

	err := cm.SaveToDisk()
	if !errors.Is(err, renameErr) {
		t.Fatalf("SaveToDisk() error = %v, want %v", err, renameErr)
	}

	if renameNew != cm.path {
		t.Fatalf("rename target = %q, want %q", renameNew, cm.path)
	}
	if renameOld != tempPath {
		t.Fatalf("rename source = %q, want %q", renameOld, tempPath)
	}
	if filepath.Dir(tempPath) != filepath.Dir(cm.path) {
		t.Fatalf("temp file dir = %q, want %q", filepath.Dir(tempPath), filepath.Dir(cm.path))
	}
	if got := mustReadFile(t, cm.path); !bytes.Equal(got, originalBytes) {
		t.Fatalf("config bytes changed after rename failure\n got: %q\nwant: %q", got, originalBytes)
	}
	if _, statErr := os.Stat(tempPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("temp file %q still exists after rename failure: %v", tempPath, statErr)
	}
	assertOnlyConfigFileInDir(t, filepath.Dir(cm.path))
	assertConfigStillLoads(t, cm.path)
}
