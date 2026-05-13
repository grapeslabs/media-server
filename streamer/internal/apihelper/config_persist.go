package apihelper

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"videostream/internal/config"

	"github.com/BurntSushi/toml"
)

type persistFile interface {
	Write([]byte) (int, error)
	Sync() error
	Close() error
	Name() string
}

var (
	persistCreateTempFile = func(dir, pattern string) (persistFile, error) {
		return os.CreateTemp(dir, pattern)
	}
	persistRenameFile = os.Rename
	persistSyncDir    = syncConfigDir
)

func syncConfigDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

type persistedStorageBackend struct {
	Name                 string  `toml:"name"`
	Type                 string  `toml:"type"`
	Endpoint             *string `toml:"endpoint,omitempty"`
	Bucket               *string `toml:"bucket,omitempty"`
	AccessKeyID          *string `toml:"access_key_id,omitempty"`
	SecretAccessKey      *string `toml:"secret_access_key,omitempty"`
	Region               *string `toml:"region,omitempty"`
	Prefix               *string `toml:"prefix,omitempty"`
	UseSSL               *bool   `toml:"use_ssl,omitempty"`
	Host                 *string `toml:"host,omitempty"`
	Username             *string `toml:"username,omitempty"`
	Password             *string `toml:"password,omitempty"`
	KeyPath              *string `toml:"key_path,omitempty"`
	KnownHostsPath       *string `toml:"known_hosts_path,omitempty"`
	HostKeySHA256        *string `toml:"host_key_sha256,omitempty"`
	Port                 *int    `toml:"port,omitempty"`
	BasePath             *string `toml:"base_path,omitempty"`
	UseTLS               *bool   `toml:"use_tls,omitempty"`
	MaxConcurrentUploads *int    `toml:"max_concurrent_uploads,omitempty"`
}

type persistedConfig struct {
	RTSPAddress                string                    `toml:"rtsp_address"`
	RTSPWriteQueueSize         int                       `toml:"rtsp_write_queue_size"`
	RTSPReadTimeoutMS          int                       `toml:"rtsp_read_timeout_ms"`
	StorageBackends            []persistedStorageBackend `toml:"storage_backends"`
	OffloadWorkers             int                       `toml:"offload_workers"`
	OffloadSweepIntervalMin    int                       `toml:"offload_sweep_interval_min"`
	OffloadLeaseTimeoutMin     int                       `toml:"offload_lease_timeout_min"`
	Streams                    []config.StreamConfig     `toml:"streams"`
	APIType                    string                    `toml:"api_type"`
	LogLevel                   string                    `toml:"log_level"`
	SentryDSN                  string                    `toml:"sentry_dsn"`
	SentryEnv                  string                    `toml:"sentry_environment"`
	SentryRelease              string                    `toml:"sentry_release"`
	SentryServerName           string                    `toml:"sentry_server_name"`
	SentryMinLevel             string                    `toml:"sentry_min_level"`
	SentryEnableTracing        bool                      `toml:"sentry_enable_tracing"`
	SentryTracesSampleRate     float64                   `toml:"sentry_traces_sample_rate"`
	SentryProfilesSampleRate   float64                   `toml:"sentry_profiles_sample_rate"`
	APIUnixSocket              string                    `toml:"api_unix_socket"`
	APIListenAddr              string                    `toml:"api_listen_addr"`
	BaseArchiveDir             string                    `toml:"base_archive_dir"`
	ArchiveDir                 string                    `toml:"archive_dir"`
	StatusFileDir              string                    `toml:"status_file_dir"`
	ArchiveLifetime            int                       `toml:"archive_lifetime"`
	HLSGapTags                 bool                      `toml:"hls_gap_tags"`
	HLSDurabilitySyncMode      string                    `toml:"hls_durability_sync_mode"`
	CameraScanEnabled          bool                      `toml:"camera_scan_enabled"`
	CameraScanMaxHosts         int                       `toml:"camera_scan_max_hosts"`
	CameraScanMaxConcurrent    int                       `toml:"camera_scan_max_concurrent"`
	CameraScanHostWorkers      int                       `toml:"camera_scan_host_workers"`
	CameraScanPortTimeoutMS    int                       `toml:"camera_scan_port_timeout_ms"`
	CameraScanProbeTimeoutMS   int                       `toml:"camera_scan_probe_timeout_ms"`
	CameraScanResultTTLMin     int                       `toml:"camera_scan_result_ttl_minutes"`
	CameraScanScreenshotDir    string                    `toml:"camera_scan_screenshot_dir"`
	CameraScanPrivateOnly      bool                      `toml:"camera_scan_private_only"`
	CameraScanCommonPorts      []int                     `toml:"camera_scan_common_ports"`
	CameraScanCommonPortRanges []string                  `toml:"camera_scan_common_port_ranges"`
}

func stringPtr(v string) *string { return &v }
func intPtr(v int) *int          { return &v }
func boolPtr(v bool) *bool       { return &v }

func buildPersistedStorageBackends(backends []config.StorageBackendConfig) []persistedStorageBackend {
	out := make([]persistedStorageBackend, 0, len(backends))
	for _, backend := range backends {
		persisted := persistedStorageBackend{
			Name: backend.Name,
			Type: backend.Type,
		}
		switch strings.ToLower(strings.TrimSpace(backend.Type)) {
		case "s3":
			persisted.Endpoint = stringPtr(backend.Endpoint)
			persisted.Bucket = stringPtr(backend.Bucket)
			persisted.AccessKeyID = stringPtr(backend.AccessKeyID)
			persisted.SecretAccessKey = stringPtr(backend.SecretAccessKey)
			if backend.Region != "" {
				persisted.Region = stringPtr(backend.Region)
			}
			if backend.Prefix != "" {
				persisted.Prefix = stringPtr(backend.Prefix)
			}
			persisted.UseSSL = boolPtr(backend.UseSSL)
			if backend.MaxConcurrentUploads > 0 {
				persisted.MaxConcurrentUploads = intPtr(backend.MaxConcurrentUploads)
			}
		case "sftp":
			persisted.Host = stringPtr(backend.Host)
			persisted.Username = stringPtr(backend.Username)
			persisted.Password = stringPtr(backend.Password)
			persisted.KeyPath = stringPtr(backend.KeyPath)
			if backend.KnownHostsPath != "" {
				persisted.KnownHostsPath = stringPtr(backend.KnownHostsPath)
			}
			if backend.HostKeySHA256 != "" {
				persisted.HostKeySHA256 = stringPtr(backend.HostKeySHA256)
			}
			if backend.Port > 0 {
				persisted.Port = intPtr(backend.Port)
			}
			if backend.BasePath != "" {
				persisted.BasePath = stringPtr(backend.BasePath)
			}
			if backend.MaxConcurrentUploads > 0 {
				persisted.MaxConcurrentUploads = intPtr(backend.MaxConcurrentUploads)
			}
		case "ftp":
			persisted.Host = stringPtr(backend.Host)
			persisted.Username = stringPtr(backend.Username)
			persisted.Password = stringPtr(backend.Password)
			if backend.Port > 0 {
				persisted.Port = intPtr(backend.Port)
			}
			if backend.BasePath != "" {
				persisted.BasePath = stringPtr(backend.BasePath)
			}
			persisted.UseTLS = boolPtr(backend.UseTLS)
			if backend.MaxConcurrentUploads > 0 {
				persisted.MaxConcurrentUploads = intPtr(backend.MaxConcurrentUploads)
			}
		}
		out = append(out, persisted)
	}
	return out
}

func buildPersistedConfig(cfg *config.Config) persistedConfig {
	return persistedConfig{
		RTSPAddress:                cfg.RTSPAddress,
		RTSPWriteQueueSize:         cfg.RTSPWriteQueueSize,
		RTSPReadTimeoutMS:          cfg.RTSPReadTimeoutMS,
		StorageBackends:            buildPersistedStorageBackends(cfg.StorageBackends),
		OffloadWorkers:             cfg.OffloadWorkers,
		OffloadSweepIntervalMin:    cfg.OffloadSweepIntervalMin,
		OffloadLeaseTimeoutMin:     cfg.OffloadLeaseTimeoutMin,
		Streams:                    append([]config.StreamConfig(nil), cfg.Streams...),
		APIType:                    cfg.APIType,
		LogLevel:                   cfg.LogLevel,
		SentryDSN:                  cfg.SentryDSN,
		SentryEnv:                  cfg.SentryEnv,
		SentryRelease:              cfg.SentryRelease,
		SentryServerName:           cfg.SentryServerName,
		SentryMinLevel:             cfg.SentryMinLevel,
		SentryEnableTracing:        cfg.SentryEnableTracing,
		SentryTracesSampleRate:     cfg.SentryTracesSampleRate,
		SentryProfilesSampleRate:   cfg.SentryProfilesSampleRate,
		APIUnixSocket:              cfg.APIUnixSocket,
		APIListenAddr:              cfg.APIListenAddr,
		BaseArchiveDir:             cfg.BaseArchiveDir,
		ArchiveDir:                 cfg.ArchiveDir,
		StatusFileDir:              cfg.StatusFileDir,
		ArchiveLifetime:            cfg.ArchiveLifetime,
		HLSGapTags:                 cfg.HLSGapTags,
		HLSDurabilitySyncMode:      cfg.HLSDurabilitySyncMode,
		CameraScanEnabled:          cfg.CameraScanEnabled,
		CameraScanMaxHosts:         cfg.CameraScanMaxHosts,
		CameraScanMaxConcurrent:    cfg.CameraScanMaxConcurrent,
		CameraScanHostWorkers:      cfg.CameraScanHostWorkers,
		CameraScanPortTimeoutMS:    cfg.CameraScanPortTimeoutMS,
		CameraScanProbeTimeoutMS:   cfg.CameraScanProbeTimeoutMS,
		CameraScanResultTTLMin:     cfg.CameraScanResultTTLMin,
		CameraScanScreenshotDir:    cfg.CameraScanScreenshotDir,
		CameraScanPrivateOnly:      cfg.CameraScanPrivateOnly,
		CameraScanCommonPorts:      append([]int(nil), cfg.CameraScanCommonPorts...),
		CameraScanCommonPortRanges: append([]string(nil), cfg.CameraScanCommonPortRanges...),
	}
}

func encodeConfigForPersist(w io.Writer, cfg *config.Config) error {
	persisted := buildPersistedConfig(cfg)
	return toml.NewEncoder(w).Encode(persisted)
}

func writeConfigAtomically(path string, cfg *config.Config) error {
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	if dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("failed to create config directory %s: %w", dir, err)
		}
	}

	tempFile, err := persistCreateTempFile(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("failed to create temp config for %s: %w", path, err)
	}

	tempPath := tempFile.Name()
	closed := false
	cleanupTemp := true
	defer func() {
		if !closed {
			_ = tempFile.Close()
		}
		if cleanupTemp {
			_ = os.Remove(tempPath)
		}
	}()

	if err := encodeConfigForPersist(tempFile, cfg); err != nil {
		return fmt.Errorf("failed to encode config %s: %w", path, err)
	}
	if err := tempFile.Sync(); err != nil {
		return fmt.Errorf("failed to sync temp config %s: %w", tempPath, err)
	}
	if err := tempFile.Close(); err != nil {
		return fmt.Errorf("failed to close temp config %s: %w", tempPath, err)
	}
	closed = true

	if err := persistRenameFile(tempPath, path); err != nil {
		return fmt.Errorf("failed to replace config %s: %w", path, err)
	}
	if err := persistSyncDir(dir); err != nil {
		return fmt.Errorf("failed to sync config directory %s: %w", dir, err)
	}

	cleanupTemp = false
	return nil
}
