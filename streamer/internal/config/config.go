package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"videostream/internal/logging"
	"videostream/internal/validation"

	"github.com/BurntSushi/toml"
)

// configuration for a single media stream.
type StreamConfig struct {
	StreamUID                  string `toml:"stream_uid"`
	InputURL                   string `toml:"input_url"`
	OutputDir                  string `toml:"output_dir"`
	SegmentDuration            int    `toml:"segment_duration"`
	MountPath                  string `toml:"mount_path"`
	TranscodeMountPath         string `toml:"transcode_mount_path"`
	EnableHLS                  bool   `toml:"enable_hls"`
	EnableRTSP                 bool   `toml:"enable_rtsp"`
	ArchiveDepthHours          int    `toml:"archive_depth_hours"`
	ArchiveDisabled            bool   `toml:"archive_disabled"`
	ArchiveOffloadBackend      string `toml:"archive_offload_backend"`
	ArchiveLocalRetentionHours int    `toml:"archive_local_retention_hours"`
	TranscodeVideoCodec        string `toml:"transcode_video_codec"`
	TranscodeAudioCodec        string `toml:"transcode_audio_codec"`

	PlaylistPath          string `toml:"-"`
	HLSDurabilitySyncMode string `toml:"-"`
}

// overall application configuration.
type Config struct {
	RTSPAddress                string                 `toml:"rtsp_address"`
	RTSPWriteQueueSize         int                    `toml:"rtsp_write_queue_size"`
	RTSPReadTimeoutMS          int                    `toml:"rtsp_read_timeout_ms"`
	StorageBackends            []StorageBackendConfig `toml:"storage_backends"`
	OffloadWorkers             int                    `toml:"offload_workers"`
	OffloadSweepIntervalMin    int                    `toml:"offload_sweep_interval_min"`
	OffloadLeaseTimeoutMin     int                    `toml:"offload_lease_timeout_min"`
	Streams                    []StreamConfig         `toml:"streams"`
	APIType                    string                 `toml:"api_type"`
	LogLevel                   string                 `toml:"log_level"`
	SentryDSN                  string                 `toml:"sentry_dsn"`
	SentryEnv                  string                 `toml:"sentry_environment"`
	SentryRelease              string                 `toml:"sentry_release"`
	SentryServerName           string                 `toml:"sentry_server_name"`
	SentryMinLevel             string                 `toml:"sentry_min_level"`
	SentryEnableTracing        bool                   `toml:"sentry_enable_tracing"`
	SentryTracesSampleRate     float64                `toml:"sentry_traces_sample_rate"`
	SentryProfilesSampleRate   float64                `toml:"sentry_profiles_sample_rate"`
	APIUnixSocket              string                 `toml:"api_unix_socket"`
	APIListenAddr              string                 `toml:"api_listen_addr"`
	BaseArchiveDir             string                 `toml:"base_archive_dir"`
	ArchiveDir                 string                 `toml:"archive_dir"`
	StatusFileDir              string                 `toml:"status_file_dir"`
	ArchiveLifetime            int                    `toml:"archive_lifetime"` // Minutes
	HLSGapTags                 bool                   `toml:"hls_gap_tags"`
	HLSDurabilitySyncMode      string                 `toml:"hls_durability_sync_mode"`
	CameraScanEnabled          bool                   `toml:"camera_scan_enabled"`
	CameraScanMaxHosts         int                    `toml:"camera_scan_max_hosts"`
	CameraScanMaxConcurrent    int                    `toml:"camera_scan_max_concurrent"`
	CameraScanHostWorkers      int                    `toml:"camera_scan_host_workers"`
	CameraScanPortTimeoutMS    int                    `toml:"camera_scan_port_timeout_ms"`
	CameraScanProbeTimeoutMS   int                    `toml:"camera_scan_probe_timeout_ms"`
	CameraScanResultTTLMin     int                    `toml:"camera_scan_result_ttl_minutes"`
	CameraScanScreenshotDir    string                 `toml:"camera_scan_screenshot_dir"`
	CameraScanPrivateOnly      bool                   `toml:"camera_scan_private_only"`
	CameraScanCommonPorts      []int                  `toml:"camera_scan_common_ports"`
	CameraScanCommonPortRanges []string               `toml:"camera_scan_common_port_ranges"`
}

type StorageBackendConfig struct {
	Name                 string `toml:"name"`
	Type                 string `toml:"type"`
	Endpoint             string `toml:"endpoint,omitempty"`
	Bucket               string `toml:"bucket,omitempty"`
	AccessKeyID          string `toml:"access_key_id,omitempty"`
	SecretAccessKey      string `toml:"secret_access_key,omitempty"`
	Region               string `toml:"region,omitempty"`
	Prefix               string `toml:"prefix,omitempty"`
	UseSSL               bool   `toml:"use_ssl,omitempty"`
	Host                 string `toml:"host,omitempty"`
	Username             string `toml:"username,omitempty"`
	Password             string `toml:"password,omitempty"`
	KeyPath              string `toml:"key_path,omitempty"`
	KnownHostsPath       string `toml:"known_hosts_path,omitempty"`
	HostKeySHA256        string `toml:"host_key_sha256,omitempty"`
	Port                 int    `toml:"port,omitempty"`
	BasePath             string `toml:"base_path,omitempty"`
	UseTLS               bool   `toml:"use_tls,omitempty"`
	MaxConcurrentUploads int    `toml:"max_concurrent_uploads,omitempty"`
}

type rawConfig struct {
	RTSPAddress                string           `toml:"rtsp_address"`
	RTSPWriteQueueSize         *int             `toml:"rtsp_write_queue_size"`
	RTSPReadTimeoutMS          *int             `toml:"rtsp_read_timeout_ms"`
	StorageBackends            []toml.Primitive `toml:"storage_backends"`
	OffloadWorkers             *int             `toml:"offload_workers"`
	OffloadSweepIntervalMin    *int             `toml:"offload_sweep_interval_min"`
	OffloadLeaseTimeoutMin     *int             `toml:"offload_lease_timeout_min"`
	Streams                    []toml.Primitive `toml:"streams"`
	APIType                    string           `toml:"api_type"`
	LogLevel                   string           `toml:"log_level"`
	SentryDSN                  string           `toml:"sentry_dsn"`
	SentryEnv                  string           `toml:"sentry_environment"`
	SentryRelease              string           `toml:"sentry_release"`
	SentryServerName           string           `toml:"sentry_server_name"`
	SentryMinLevel             string           `toml:"sentry_min_level"`
	SentryEnableTracing        *bool            `toml:"sentry_enable_tracing"`
	SentryTracesSampleRate     *float64         `toml:"sentry_traces_sample_rate"`
	SentryProfilesSampleRate   *float64         `toml:"sentry_profiles_sample_rate"`
	APIUnixSocket              string           `toml:"api_unix_socket"`
	APIListenAddr              string           `toml:"api_listen_addr"`
	BaseArchiveDir             string           `toml:"base_archive_dir"`
	ArchiveDir                 string           `toml:"archive_dir"`
	StatusFileDir              string           `toml:"status_file_dir"`
	ArchiveLifetime            int              `toml:"archive_lifetime"`
	HLSGapTags                 *bool            `toml:"hls_gap_tags"`
	HLSDurabilitySyncMode      string           `toml:"hls_durability_sync_mode"`
	CameraScanEnabled          *bool            `toml:"camera_scan_enabled"`
	CameraScanMaxHosts         *int             `toml:"camera_scan_max_hosts"`
	CameraScanMaxConcurrent    *int             `toml:"camera_scan_max_concurrent"`
	CameraScanHostWorkers      *int             `toml:"camera_scan_host_workers"`
	CameraScanPortTimeoutMS    *int             `toml:"camera_scan_port_timeout_ms"`
	CameraScanProbeTimeoutMS   *int             `toml:"camera_scan_probe_timeout_ms"`
	CameraScanResultTTLMin     *int             `toml:"camera_scan_result_ttl_minutes"`
	CameraScanScreenshotDir    string           `toml:"camera_scan_screenshot_dir"`
	CameraScanPrivateOnly      *bool            `toml:"camera_scan_private_only"`
	CameraScanCommonPorts      []int            `toml:"camera_scan_common_ports"`
	CameraScanCommonPortRanges []string         `toml:"camera_scan_common_port_ranges"`
}

type rawStreamConfig struct {
	StreamUID                  string `toml:"stream_uid"`
	InputURL                   string `toml:"input_url"`
	OutputDir                  string `toml:"output_dir"`
	SegmentDuration            *int   `toml:"segment_duration"`
	MountPath                  string `toml:"mount_path"`
	TranscodeMountPath         string `toml:"transcode_mount_path"`
	EnableHLS                  bool   `toml:"enable_hls"`
	EnableRTSP                 bool   `toml:"enable_rtsp"`
	ArchiveDepthHours          int    `toml:"archive_depth_hours"`
	ArchiveDisabled            bool   `toml:"archive_disabled"`
	ArchiveOffloadBackend      string `toml:"archive_offload_backend"`
	ArchiveLocalRetentionHours *int   `toml:"archive_local_retention_hours"`
	TranscodeVideoCodec        string `toml:"transcode_video_codec"`
	TranscodeAudioCodec        string `toml:"transcode_audio_codec"`
}

type indexedRawStream struct {
	HumanIdx int
	Raw      rawStreamConfig
}

type rawStorageBackendConfig struct {
	Name                 string `toml:"name"`
	Type                 string `toml:"type"`
	Endpoint             string `toml:"endpoint"`
	Bucket               string `toml:"bucket"`
	AccessKeyID          string `toml:"access_key_id"`
	SecretAccessKey      string `toml:"secret_access_key"`
	Region               string `toml:"region"`
	Prefix               string `toml:"prefix"`
	UseSSL               *bool  `toml:"use_ssl"`
	Host                 string `toml:"host"`
	Username             string `toml:"username"`
	Password             string `toml:"password"`
	KeyPath              string `toml:"key_path"`
	KnownHostsPath       string `toml:"known_hosts_path"`
	HostKeySHA256        string `toml:"host_key_sha256"`
	Port                 *int   `toml:"port"`
	BasePath             string `toml:"base_path"`
	UseTLS               *bool  `toml:"use_tls"`
	MaxConcurrentUploads *int   `toml:"max_concurrent_uploads"`
}

type decodedStorageBackend struct {
	HumanIdx int
	Raw      rawStorageBackendConfig
	Keys     map[string]struct{}
}

var storageBackendKnownKeys = map[string]struct{}{
	"name":                   {},
	"type":                   {},
	"endpoint":               {},
	"bucket":                 {},
	"access_key_id":          {},
	"secret_access_key":      {},
	"region":                 {},
	"prefix":                 {},
	"use_ssl":                {},
	"host":                   {},
	"username":               {},
	"password":               {},
	"key_path":               {},
	"known_hosts_path":       {},
	"host_key_sha256":        {},
	"port":                   {},
	"base_path":              {},
	"use_tls":                {},
	"max_concurrent_uploads": {},
}

const reservedLocalBackendName = "_local"

const (
	HLSDurabilitySyncModeAlways = "always"
	HLSDurabilitySyncModeBatch  = "batch"
)

var storageBackendAllowedKeys = map[string]map[string]struct{}{
	"s3": {
		"name":                   {},
		"type":                   {},
		"endpoint":               {},
		"bucket":                 {},
		"access_key_id":          {},
		"secret_access_key":      {},
		"region":                 {},
		"prefix":                 {},
		"use_ssl":                {},
		"max_concurrent_uploads": {},
	},
	"sftp": {
		"name":                   {},
		"type":                   {},
		"host":                   {},
		"username":               {},
		"password":               {},
		"key_path":               {},
		"known_hosts_path":       {},
		"host_key_sha256":        {},
		"port":                   {},
		"base_path":              {},
		"max_concurrent_uploads": {},
	},
	"ftp": {
		"name":                   {},
		"type":                   {},
		"host":                   {},
		"username":               {},
		"password":               {},
		"port":                   {},
		"base_path":              {},
		"use_tls":                {},
		"max_concurrent_uploads": {},
	},
}

// Load reads and validates configuration.
// Server-level and storage backend errors fail startup. Invalid stream blocks are skipped.
func Load(path string) (*Config, error) {
	if err := ensureConfigFile(path); err != nil {
		return nil, err
	}

	rawData, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config %s: %w", path, err)
	}
	if strings.TrimSpace(string(rawData)) == "" {
		cfg := defaultConfig()
		if err := writeConfigFile(path, cfg); err != nil {
			return nil, err
		}
		_ = logging.SetLevelFromString(cfg.LogLevel)
		logging.Warnf("config file %s is empty, wrote defaults", path)
		return cfg, nil
	}

	var decoded rawConfig
	md, err := toml.Decode(string(rawData), &decoded)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config %s: %w", path, err)
	}
	cfg := defaultConfig()
	mergeServerConfig(cfg, decoded)
	if err := logging.SetLevelFromString(cfg.LogLevel); err != nil {
		return nil, fmt.Errorf("invalid log_level '%s': %w", cfg.LogLevel, err)
	}

	decodedBackends, err := decodeRawStorageBackends(decoded.StorageBackends, md)
	if err != nil {
		return nil, err
	}
	decodedStreams := decodeRawStreams(decoded.Streams, md)
	for _, key := range md.Undecoded() {
		keyText := key.String()
		if isQuietLegacyUnknownConfigKey(keyText) {
			logging.Debugf("config warning: unknown legacy key '%s' ignored", keyText)
		} else {
			logging.Warnf("config warning: unknown key '%s' ignored", keyText)
		}
	}

	if err := validateServerConfig(cfg); err != nil {
		return nil, err
	}

	backends, err := validateStorageBackends(decodedBackends)
	if err != nil {
		return nil, err
	}
	cfg.StorageBackends = backends
	cfg.Streams = normalizeStreams(decodedStreams, cfg.BaseArchiveDir, cfg.HLSDurabilitySyncMode)
	if err := validateStreamOffloadConfig(cfg.Streams, cfg.StorageBackends); err != nil {
		return nil, err
	}
	return cfg, nil
}

func ensureConfigFile(path string) error {
	info, err := os.Stat(path)
	if err == nil {
		if info.IsDir() {
			return fmt.Errorf("config path %s is a directory", path)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to stat config %s: %w", path, err)
	}

	cfg := defaultConfig()
	if err := writeConfigFile(path, cfg); err != nil {
		return err
	}
	_ = logging.SetLevelFromString(cfg.LogLevel)
	logging.Warnf("config file %s does not exist, created defaults", path)
	return nil
}

func writeConfigFile(path string, cfg *Config) error {
	dir := filepath.Dir(path)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("failed to create config directory %s: %w", dir, err)
		}
	}

	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("failed to create config %s: %w", path, err)
	}
	defer f.Close()
	if err := toml.NewEncoder(f).Encode(cfg); err != nil {
		return fmt.Errorf("failed to write defaults to config %s: %w", path, err)
	}
	return nil
}

func defaultConfig() *Config {
	return &Config{
		RTSPAddress:                ":8554",
		RTSPWriteQueueSize:         16384,
		RTSPReadTimeoutMS:          15000,
		StorageBackends:            []StorageBackendConfig{},
		OffloadWorkers:             4,
		OffloadSweepIntervalMin:    5,
		OffloadLeaseTimeoutMin:     10,
		Streams:                    []StreamConfig{},
		APIType:                    "unix",
		LogLevel:                   "info",
		SentryDSN:                  "",
		SentryEnv:                  "",
		SentryRelease:              "",
		SentryServerName:           "",
		SentryMinLevel:             "error",
		SentryEnableTracing:        false,
		SentryTracesSampleRate:     0,
		SentryProfilesSampleRate:   0,
		APIUnixSocket:              "/tmp/videostream.sock",
		APIListenAddr:              ":8555",
		BaseArchiveDir:             "/var/www",
		ArchiveDir:                 "/var/www/archive",
		StatusFileDir:              "/var/www/status",
		ArchiveLifetime:            30,
		HLSGapTags:                 true,
		HLSDurabilitySyncMode:      HLSDurabilitySyncModeAlways,
		CameraScanEnabled:          true,
		CameraScanMaxHosts:         256,
		CameraScanMaxConcurrent:    1,
		CameraScanHostWorkers:      64,
		CameraScanPortTimeoutMS:    600,
		CameraScanProbeTimeoutMS:   2500,
		CameraScanResultTTLMin:     1440,
		CameraScanScreenshotDir:    "/var/www/status/camera_scan/screenshots",
		CameraScanPrivateOnly:      false,
		CameraScanCommonPorts:      []int{80, 443, 554, 8000, 8080, 34567, 37777, 8554},
		CameraScanCommonPortRanges: []string{},
	}
}

func mergeServerConfig(dst *Config, src rawConfig) {
	if strings.TrimSpace(src.RTSPAddress) != "" {
		dst.RTSPAddress = strings.TrimSpace(src.RTSPAddress)
	}
	if src.RTSPWriteQueueSize != nil {
		dst.RTSPWriteQueueSize = *src.RTSPWriteQueueSize
	}
	if src.RTSPReadTimeoutMS != nil {
		dst.RTSPReadTimeoutMS = *src.RTSPReadTimeoutMS
	}
	if src.OffloadWorkers != nil {
		dst.OffloadWorkers = *src.OffloadWorkers
	}
	if src.OffloadSweepIntervalMin != nil {
		dst.OffloadSweepIntervalMin = *src.OffloadSweepIntervalMin
	}
	if src.OffloadLeaseTimeoutMin != nil {
		dst.OffloadLeaseTimeoutMin = *src.OffloadLeaseTimeoutMin
	}
	if strings.TrimSpace(src.APIType) != "" {
		dst.APIType = strings.ToLower(strings.TrimSpace(src.APIType))
	}
	if strings.TrimSpace(src.LogLevel) != "" {
		dst.LogLevel = strings.ToLower(strings.TrimSpace(src.LogLevel))
	}
	if strings.TrimSpace(src.SentryDSN) != "" {
		dst.SentryDSN = strings.TrimSpace(src.SentryDSN)
	}
	if strings.TrimSpace(src.SentryEnv) != "" {
		dst.SentryEnv = strings.TrimSpace(src.SentryEnv)
	}
	if strings.TrimSpace(src.SentryRelease) != "" {
		dst.SentryRelease = strings.TrimSpace(src.SentryRelease)
	}
	if strings.TrimSpace(src.SentryServerName) != "" {
		dst.SentryServerName = strings.TrimSpace(src.SentryServerName)
	}
	if strings.TrimSpace(src.SentryMinLevel) != "" {
		dst.SentryMinLevel = strings.ToLower(strings.TrimSpace(src.SentryMinLevel))
	}
	if src.SentryEnableTracing != nil {
		dst.SentryEnableTracing = *src.SentryEnableTracing
	}
	if src.SentryTracesSampleRate != nil {
		dst.SentryTracesSampleRate = *src.SentryTracesSampleRate
	}
	if src.SentryProfilesSampleRate != nil {
		dst.SentryProfilesSampleRate = *src.SentryProfilesSampleRate
	}
	if strings.TrimSpace(src.APIUnixSocket) != "" {
		dst.APIUnixSocket = strings.TrimSpace(src.APIUnixSocket)
	}
	if strings.TrimSpace(src.APIListenAddr) != "" {
		dst.APIListenAddr = strings.TrimSpace(src.APIListenAddr)
	}
	if strings.TrimSpace(src.BaseArchiveDir) != "" {
		dst.BaseArchiveDir = strings.TrimSpace(src.BaseArchiveDir)
	}
	if strings.TrimSpace(src.ArchiveDir) != "" {
		dst.ArchiveDir = strings.TrimSpace(src.ArchiveDir)
	}
	if strings.TrimSpace(src.StatusFileDir) != "" {
		dst.StatusFileDir = strings.TrimSpace(src.StatusFileDir)
	}
	if src.ArchiveLifetime > 0 {
		dst.ArchiveLifetime = src.ArchiveLifetime
	}
	if src.HLSGapTags != nil {
		dst.HLSGapTags = *src.HLSGapTags
	}
	if strings.TrimSpace(src.HLSDurabilitySyncMode) != "" {
		dst.HLSDurabilitySyncMode = strings.ToLower(strings.TrimSpace(src.HLSDurabilitySyncMode))
	}
	if src.CameraScanEnabled != nil {
		dst.CameraScanEnabled = *src.CameraScanEnabled
	}
	if src.CameraScanMaxHosts != nil {
		dst.CameraScanMaxHosts = *src.CameraScanMaxHosts
	}
	if src.CameraScanMaxConcurrent != nil {
		dst.CameraScanMaxConcurrent = *src.CameraScanMaxConcurrent
	}
	if src.CameraScanHostWorkers != nil {
		dst.CameraScanHostWorkers = *src.CameraScanHostWorkers
	}
	if src.CameraScanPortTimeoutMS != nil {
		dst.CameraScanPortTimeoutMS = *src.CameraScanPortTimeoutMS
	}
	if src.CameraScanProbeTimeoutMS != nil {
		dst.CameraScanProbeTimeoutMS = *src.CameraScanProbeTimeoutMS
	}
	if src.CameraScanResultTTLMin != nil {
		dst.CameraScanResultTTLMin = *src.CameraScanResultTTLMin
	}
	if strings.TrimSpace(src.CameraScanScreenshotDir) != "" {
		dst.CameraScanScreenshotDir = strings.TrimSpace(src.CameraScanScreenshotDir)
	}
	if src.CameraScanPrivateOnly != nil {
		dst.CameraScanPrivateOnly = *src.CameraScanPrivateOnly
	}
	if len(src.CameraScanCommonPorts) > 0 {
		dst.CameraScanCommonPorts = append([]int(nil), src.CameraScanCommonPorts...)
	}
	if len(src.CameraScanCommonPortRanges) > 0 {
		dst.CameraScanCommonPortRanges = append([]string(nil), src.CameraScanCommonPortRanges...)
	}
}

func validateServerConfig(cfg *Config) error {
	cfg.APIType = strings.ToLower(strings.TrimSpace(cfg.APIType))
	lvlName, err := logging.NormalizedLevelName(cfg.LogLevel)
	if err != nil {
		return fmt.Errorf("invalid log_level '%s': %w", cfg.LogLevel, err)
	}
	cfg.LogLevel = lvlName
	if strings.TrimSpace(cfg.SentryMinLevel) == "" {
		cfg.SentryMinLevel = "error"
	}
	sentryLvlName, err := logging.NormalizedLevelName(cfg.SentryMinLevel)
	if err != nil {
		return fmt.Errorf("invalid sentry_min_level '%s': %w", cfg.SentryMinLevel, err)
	}
	cfg.SentryMinLevel = sentryLvlName
	if cfg.SentryTracesSampleRate < 0 || cfg.SentryTracesSampleRate > 1 {
		return fmt.Errorf("sentry_traces_sample_rate must be in range [0..1]")
	}
	if cfg.SentryProfilesSampleRate < 0 || cfg.SentryProfilesSampleRate > 1 {
		return fmt.Errorf("sentry_profiles_sample_rate must be in range [0..1]")
	}
	if cfg.APIType != "unix" && cfg.APIType != "tcp" {
		return fmt.Errorf("invalid api_type '%s' in config (must be 'unix' or 'tcp')", cfg.APIType)
	}
	if cfg.APIType == "unix" && strings.TrimSpace(cfg.APIUnixSocket) == "" {
		return fmt.Errorf("api_unix_socket is required when api_type='unix'")
	}
	if cfg.APIType == "tcp" && strings.TrimSpace(cfg.APIListenAddr) == "" {
		return fmt.Errorf("api_listen_addr is required when api_type='tcp'")
	}
	if strings.TrimSpace(cfg.RTSPAddress) == "" {
		return fmt.Errorf("rtsp_address is required")
	}
	if cfg.RTSPWriteQueueSize <= 0 {
		return fmt.Errorf("rtsp_write_queue_size must be > 0")
	}
	if (cfg.RTSPWriteQueueSize & (cfg.RTSPWriteQueueSize - 1)) != 0 {
		return fmt.Errorf("rtsp_write_queue_size must be a power of two")
	}
	if cfg.RTSPReadTimeoutMS <= 0 {
		cfg.RTSPReadTimeoutMS = 15000
	}
	if cfg.OffloadWorkers <= 0 {
		return fmt.Errorf("offload_workers must be > 0")
	}
	if cfg.OffloadSweepIntervalMin <= 0 {
		return fmt.Errorf("offload_sweep_interval_min must be > 0")
	}
	if cfg.OffloadLeaseTimeoutMin <= 0 {
		return fmt.Errorf("offload_lease_timeout_min must be > 0")
	}
	cfg.HLSDurabilitySyncMode = strings.ToLower(strings.TrimSpace(cfg.HLSDurabilitySyncMode))
	if cfg.HLSDurabilitySyncMode == "" {
		cfg.HLSDurabilitySyncMode = HLSDurabilitySyncModeAlways
	}
	if cfg.HLSDurabilitySyncMode != HLSDurabilitySyncModeAlways && cfg.HLSDurabilitySyncMode != HLSDurabilitySyncModeBatch {
		return fmt.Errorf("hls_durability_sync_mode must be '%s' or '%s'", HLSDurabilitySyncModeAlways, HLSDurabilitySyncModeBatch)
	}
	baseArchiveDir, err := validation.ValidateOutputDir(cfg.BaseArchiveDir)
	if err != nil {
		return fmt.Errorf("invalid base_archive_dir: %w", err)
	}
	cfg.BaseArchiveDir = baseArchiveDir
	if cfg.ArchiveLifetime <= 0 {
		return fmt.Errorf("archive_lifetime must be > 0")
	}
	if cfg.CameraScanMaxHosts <= 0 {
		cfg.CameraScanMaxHosts = 256
	}
	if cfg.CameraScanMaxConcurrent <= 0 {
		cfg.CameraScanMaxConcurrent = 1
	}
	if cfg.CameraScanHostWorkers <= 0 {
		cfg.CameraScanHostWorkers = 64
	}
	if cfg.CameraScanPortTimeoutMS <= 0 {
		cfg.CameraScanPortTimeoutMS = 600
	}
	if cfg.CameraScanProbeTimeoutMS <= 0 {
		cfg.CameraScanProbeTimeoutMS = 2500
	}
	if cfg.CameraScanResultTTLMin <= 0 {
		cfg.CameraScanResultTTLMin = 1440
	}
	if strings.TrimSpace(cfg.CameraScanScreenshotDir) == "" {
		cfg.CameraScanScreenshotDir = path.Join(cfg.StatusFileDir, "camera_scan", "screenshots")
	}
	if len(cfg.CameraScanCommonPorts) == 0 {
		cfg.CameraScanCommonPorts = []int{80, 443, 554, 8000, 8080, 34567, 37777, 8554}
	}
	validPorts := make([]int, 0, len(cfg.CameraScanCommonPorts))
	seenPorts := make(map[int]struct{}, len(cfg.CameraScanCommonPorts))
	for _, p := range cfg.CameraScanCommonPorts {
		if p <= 0 || p > 65535 {
			continue
		}
		if _, ok := seenPorts[p]; ok {
			continue
		}
		seenPorts[p] = struct{}{}
		validPorts = append(validPorts, p)
	}
	for _, token := range cfg.CameraScanCommonPortRanges {
		ports, err := parsePortRangeToken(token)
		if err != nil {
			return fmt.Errorf("invalid camera_scan_common_port_ranges value %q: %w", token, err)
		}
		for _, p := range ports {
			if _, ok := seenPorts[p]; ok {
				continue
			}
			seenPorts[p] = struct{}{}
			validPorts = append(validPorts, p)
		}
	}
	if len(validPorts) == 0 {
		validPorts = []int{554, 8554, 80, 443, 8080, 8000}
	}
	cfg.CameraScanCommonPorts = validPorts
	scDir, err := validation.ValidateOutputDir(cfg.CameraScanScreenshotDir)
	if err != nil {
		return fmt.Errorf("invalid camera_scan_screenshot_dir: %w", err)
	}
	cfg.CameraScanScreenshotDir = scDir
	logging.Debugf("config: archive_lifetime=%d minutes", cfg.ArchiveLifetime)
	return nil
}

func decodeRawStreams(primitives []toml.Primitive, md toml.MetaData) []indexedRawStream {
	out := make([]indexedRawStream, 0, len(primitives))

	known := map[string]struct{}{
		"stream_uid":                    {},
		"input_url":                     {},
		"output_dir":                    {},
		"segment_duration":              {},
		"mount_path":                    {},
		"transcode_mount_path":          {},
		"enable_hls":                    {},
		"enable_rtsp":                   {},
		"archive_depth_hours":           {},
		"archive_disabled":              {},
		"archive_offload_backend":       {},
		"archive_local_retention_hours": {},
		"transcode_video_codec":         {},
		"transcode_audio_codec":         {},
	}

	for i := range primitives {
		humanIdx := i + 1

		var anyMap map[string]interface{}
		if err := md.PrimitiveDecode(primitives[i], &anyMap); err == nil {
			for k := range anyMap {
				if _, ok := known[k]; !ok {
					if isQuietLegacyUnknownStreamKey(k) {
						logging.Debugf("stream %d warning: unknown legacy key '%s' ignored", humanIdx, k)
					} else {
						logging.Warnf("stream %d warning: unknown key '%s' ignored", humanIdx, k)
					}
				}
			}
		}

		var rs rawStreamConfig
		if err := md.PrimitiveDecode(primitives[i], &rs); err != nil {
			logging.Errorf("stream %d skipped: invalid TOML types: %v", humanIdx, err)
			continue
		}
		out = append(out, indexedRawStream{
			HumanIdx: humanIdx,
			Raw:      rs,
		})
	}
	return out
}

func isQuietLegacyUnknownConfigKey(key string) bool {
	key = strings.TrimSpace(key)
	return key == "streams.additional_streams" || strings.HasPrefix(key, "streams.additional_streams.")
}

func isQuietLegacyUnknownStreamKey(key string) bool {
	switch strings.TrimSpace(key) {
	case "enable_http_ts", "http_ts_buffer_ms", "http_ts_client_queue_size", "transports", "additional_streams":
		return true
	default:
		return false
	}
}

func normalizeStreams(rawStreams []indexedRawStream, baseArchiveDir string, hlsDurabilitySyncMode string) []StreamConfig {
	uidSeen := make(map[string]struct{})
	usedMounts := make(map[string]string)
	valid := make([]StreamConfig, 0, len(rawStreams))

	for i := range rawStreams {
		humanIdx := rawStreams[i].HumanIdx
		rs := rawStreams[i].Raw

		sc, ok := normalizeOneStream(humanIdx, rs, baseArchiveDir)
		if !ok {
			continue
		}
		sc.HLSDurabilitySyncMode = hlsDurabilitySyncMode

		if _, exists := uidSeen[sc.StreamUID]; exists {
			logging.Errorf("stream %d skipped: duplicate stream_uid '%s'", humanIdx, sc.StreamUID)
			continue
		}
		uidSeen[sc.StreamUID] = struct{}{}

		if sc.EnableRTSP {
			if sc.MountPath != "" {
				if owner, exists := usedMounts[sc.MountPath]; exists {
					logging.Warnf("stream %d (uid:%s): mount_path '/%s' conflicts with stream uid:%s - ignored", humanIdx, sc.StreamUID, sc.MountPath, owner)
					sc.MountPath = ""
				} else {
					usedMounts[sc.MountPath] = sc.StreamUID
				}
			}
			if sc.TranscodeMountPath != "" {
				if owner, exists := usedMounts[sc.TranscodeMountPath]; exists {
					logging.Warnf("stream %d (uid:%s): transcode_mount_path '/%s' conflicts with stream uid:%s - ignored", humanIdx, sc.StreamUID, sc.TranscodeMountPath, owner)
					sc.TranscodeMountPath = ""
				} else {
					usedMounts[sc.TranscodeMountPath] = sc.StreamUID
				}
			}
			if sc.MountPath == "" && sc.TranscodeMountPath == "" {
				logging.Warnf("stream %d (uid:%s): no valid RTSP mount paths left - RTSP disabled", humanIdx, sc.StreamUID)
				sc.EnableRTSP = false
			}
		}

		if !sc.EnableHLS && !sc.EnableRTSP {
			logging.Errorf("stream %d (uid:%s) skipped: both outputs disabled", humanIdx, sc.StreamUID)
			continue
		}

		sc.Init(len(valid) + 1)
		valid = append(valid, sc)
	}

	return valid
}

func normalizeOneStream(humanIdx int, raw rawStreamConfig, baseArchiveDir string) (StreamConfig, bool) {
	retentionHours := 0
	if raw.ArchiveLocalRetentionHours != nil {
		retentionHours = *raw.ArchiveLocalRetentionHours
	}

	sc := StreamConfig{
		StreamUID:                  strings.TrimSpace(raw.StreamUID),
		InputURL:                   strings.TrimSpace(raw.InputURL),
		OutputDir:                  strings.TrimSpace(raw.OutputDir),
		EnableHLS:                  raw.EnableHLS,
		EnableRTSP:                 raw.EnableRTSP,
		ArchiveDepthHours:          raw.ArchiveDepthHours,
		ArchiveDisabled:            raw.ArchiveDisabled,
		ArchiveOffloadBackend:      strings.TrimSpace(raw.ArchiveOffloadBackend),
		ArchiveLocalRetentionHours: retentionHours,
		TranscodeVideoCodec:        strings.TrimSpace(raw.TranscodeVideoCodec),
		TranscodeAudioCodec:        strings.TrimSpace(raw.TranscodeAudioCodec),
	}

	if sc.StreamUID == "" {
		logging.Errorf("stream %d skipped: stream_uid is required", humanIdx)
		return StreamConfig{}, false
	}
	if !validation.ValidateStreamUID(sc.StreamUID) {
		logging.Errorf("stream %d skipped: invalid stream_uid '%s'", humanIdx, sc.StreamUID)
		return StreamConfig{}, false
	}
	if sc.InputURL == "" {
		logging.Errorf("stream %d (uid:%s) skipped: input_url is required", humanIdx, sc.StreamUID)
		return StreamConfig{}, false
	}
	if !validation.ValidateInputURL(sc.InputURL) {
		logging.Errorf("stream %d (uid:%s) skipped: invalid input URL '%s'", humanIdx, sc.StreamUID, logging.RedactURLCredentials(sc.InputURL))
		return StreamConfig{}, false
	}

	segDur := validation.DefaultSegmentDuration
	if raw.SegmentDuration != nil {
		switch {
		case *raw.SegmentDuration <= 0:
			segDur = validation.DefaultSegmentDuration
		case validation.ValidateSegmentDuration(*raw.SegmentDuration):
			segDur = *raw.SegmentDuration
		default:
			logging.Errorf("stream %d (uid:%s) skipped: segment_duration must be integer in range [%d..%d]", humanIdx, sc.StreamUID, validation.MinSegmentDuration, validation.MaxSegmentDuration)
			return StreamConfig{}, false
		}
	}
	sc.SegmentDuration = segDur

	videoCodec, err := validation.NormalizeVideoCodec(sc.TranscodeVideoCodec)
	if err != nil {
		logging.Errorf("stream %d (uid:%s) skipped: %v", humanIdx, sc.StreamUID, err)
		return StreamConfig{}, false
	}
	sc.TranscodeVideoCodec = videoCodec

	audioCodec, err := validation.NormalizeAudioCodec(sc.TranscodeAudioCodec)
	if err != nil {
		logging.Errorf("stream %d (uid:%s) skipped: %v", humanIdx, sc.StreamUID, err)
		return StreamConfig{}, false
	}
	sc.TranscodeAudioCodec = audioCodec

	if sc.EnableHLS {
		if sc.OutputDir == "" {
			sc.OutputDir = path.Join(baseArchiveDir, sc.StreamUID)
		}
		out, err := validation.ValidateOutputDir(sc.OutputDir)
		if err != nil {
			logging.Errorf("stream %d (uid:%s) skipped: %v", humanIdx, sc.StreamUID, err)
			return StreamConfig{}, false
		}
		sc.OutputDir = out
	} else {
		sc.OutputDir = ""
	}

	mount, err := validation.NormalizeMountPath(raw.MountPath)
	if err != nil {
		logging.Warnf("stream %d (uid:%s): invalid mount_path ignored: %v", humanIdx, sc.StreamUID, err)
	}
	sc.MountPath = mount

	transMount, err := validation.NormalizeMountPath(raw.TranscodeMountPath)
	if err != nil {
		logging.Warnf("stream %d (uid:%s): invalid transcode_mount_path ignored: %v", humanIdx, sc.StreamUID, err)
	}
	sc.TranscodeMountPath = transMount

	if sc.EnableRTSP {
		if sc.MountPath == "" && sc.TranscodeMountPath == "" {
			logging.Warnf("stream %d (uid:%s): RTSP enabled but no valid mount path - RTSP disabled", humanIdx, sc.StreamUID)
			sc.EnableRTSP = false
		}
		if sc.MountPath != "" && sc.MountPath == sc.TranscodeMountPath {
			logging.Warnf("stream %d (uid:%s): mount_path equals transcode_mount_path - transcode mount ignored", humanIdx, sc.StreamUID)
			sc.TranscodeMountPath = ""
		}
	}
	if !sc.EnableRTSP {
		sc.MountPath = ""
		sc.TranscodeMountPath = ""
	}

	return sc, true
}

func decodeRawStorageBackends(primitives []toml.Primitive, md toml.MetaData) ([]decodedStorageBackend, error) {
	out := make([]decodedStorageBackend, 0, len(primitives))
	for i := range primitives {
		humanIdx := i + 1

		var anyMap map[string]interface{}
		if err := md.PrimitiveDecode(primitives[i], &anyMap); err != nil {
			return nil, fmt.Errorf("storage_backends[%d]: invalid TOML types: %w", humanIdx, err)
		}
		keys := make(map[string]struct{}, len(anyMap))
		for key := range anyMap {
			if _, ok := storageBackendKnownKeys[key]; !ok {
				return nil, fmt.Errorf("storage_backends[%d]: unknown key '%s'", humanIdx, key)
			}
			keys[key] = struct{}{}
		}

		var raw rawStorageBackendConfig
		if err := md.PrimitiveDecode(primitives[i], &raw); err != nil {
			return nil, fmt.Errorf("storage_backends[%d]: invalid TOML types: %w", humanIdx, err)
		}

		out = append(out, decodedStorageBackend{
			HumanIdx: humanIdx,
			Raw:      raw,
			Keys:     keys,
		})
	}
	return out, nil
}

func validateStorageBackends(decoded []decodedStorageBackend) ([]StorageBackendConfig, error) {
	seenNames := make(map[string]struct{}, len(decoded))
	valid := make([]StorageBackendConfig, 0, len(decoded))
	for _, backend := range decoded {
		cfg, err := normalizeStorageBackend(backend)
		if err != nil {
			return nil, err
		}

		if _, exists := seenNames[cfg.Name]; exists {
			return nil, fmt.Errorf("storage_backends[%d]: duplicate backend name '%s'", backend.HumanIdx, cfg.Name)
		}
		seenNames[cfg.Name] = struct{}{}
		valid = append(valid, cfg)
	}
	return valid, nil
}

func normalizeStorageBackend(entry decodedStorageBackend) (StorageBackendConfig, error) {
	raw := entry.Raw
	backendType := strings.ToLower(strings.TrimSpace(raw.Type))
	if backendType == "" {
		return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: type is required", entry.HumanIdx)
	}
	allowedKeys, ok := storageBackendAllowedKeys[backendType]
	if !ok {
		return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: unsupported type '%s'", entry.HumanIdx, backendType)
	}
	for key := range entry.Keys {
		if _, allowed := allowedKeys[key]; !allowed {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: key '%s' is not allowed for type '%s'", entry.HumanIdx, key, backendType)
		}
	}

	port := 0
	if raw.Port != nil {
		port = *raw.Port
	}
	maxConcurrentUploads := 0
	if raw.MaxConcurrentUploads != nil {
		maxConcurrentUploads = *raw.MaxConcurrentUploads
	}
	useSSL := true
	if raw.UseSSL != nil {
		useSSL = *raw.UseSSL
	}
	useTLS := false
	if raw.UseTLS != nil {
		useTLS = *raw.UseTLS
	}

	cfg := StorageBackendConfig{
		Name:                 strings.TrimSpace(raw.Name),
		Type:                 backendType,
		Endpoint:             strings.TrimSpace(raw.Endpoint),
		Bucket:               strings.TrimSpace(raw.Bucket),
		AccessKeyID:          strings.TrimSpace(raw.AccessKeyID),
		SecretAccessKey:      strings.TrimSpace(raw.SecretAccessKey),
		Region:               strings.TrimSpace(raw.Region),
		Prefix:               strings.TrimSpace(raw.Prefix),
		UseSSL:               useSSL,
		Host:                 strings.TrimSpace(raw.Host),
		Username:             strings.TrimSpace(raw.Username),
		Password:             strings.TrimSpace(raw.Password),
		KeyPath:              strings.TrimSpace(raw.KeyPath),
		KnownHostsPath:       strings.TrimSpace(raw.KnownHostsPath),
		HostKeySHA256:        strings.TrimSpace(raw.HostKeySHA256),
		Port:                 port,
		BasePath:             strings.TrimSpace(raw.BasePath),
		UseTLS:               useTLS,
		MaxConcurrentUploads: maxConcurrentUploads,
	}

	if cfg.Name == "" {
		return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: name is required", entry.HumanIdx)
	}
	if cfg.Name == reservedLocalBackendName {
		return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: backend name '%s' is reserved", entry.HumanIdx, reservedLocalBackendName)
	}
	if raw.MaxConcurrentUploads != nil && cfg.MaxConcurrentUploads <= 0 {
		return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: max_concurrent_uploads must be > 0", entry.HumanIdx)
	}
	if raw.Port != nil && (cfg.Port <= 0 || cfg.Port > 65535) {
		return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: port must be in range [1..65535]", entry.HumanIdx)
	}

	switch cfg.Type {
	case "s3":
		if cfg.Endpoint == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: endpoint is required for type 's3'", entry.HumanIdx)
		}
		if cfg.Bucket == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: bucket is required for type 's3'", entry.HumanIdx)
		}
		if cfg.AccessKeyID == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: access_key_id is required for type 's3'", entry.HumanIdx)
		}
		if cfg.SecretAccessKey == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: secret_access_key is required for type 's3'", entry.HumanIdx)
		}
	case "sftp":
		if cfg.Host == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: host is required for type 'sftp'", entry.HumanIdx)
		}
		if cfg.Username == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: username is required for type 'sftp'", entry.HumanIdx)
		}
		if cfg.BasePath == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: base_path is required for type 'sftp'", entry.HumanIdx)
		}
		if cfg.Password == "" && cfg.KeyPath == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: exactly one of password/key_path is required for type 'sftp'", entry.HumanIdx)
		}
		if cfg.Password != "" && cfg.KeyPath != "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: exactly one of password/key_path is required for type 'sftp'", entry.HumanIdx)
		}
		if cfg.KnownHostsPath != "" && cfg.HostKeySHA256 != "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: exactly one of known_hosts_path/host_key_sha256 may be set for type 'sftp'", entry.HumanIdx)
		}
		if cfg.HostKeySHA256 != "" && !isValidSFTPHostKeySHA256(cfg.HostKeySHA256) {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: host_key_sha256 must be in format 'SHA256:<base64>' for type 'sftp'", entry.HumanIdx)
		}
	case "ftp":
		if cfg.Host == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: host is required for type 'ftp'", entry.HumanIdx)
		}
		if cfg.Username == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: username is required for type 'ftp'", entry.HumanIdx)
		}
		if cfg.Password == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: password is required for type 'ftp'", entry.HumanIdx)
		}
		if cfg.BasePath == "" {
			return StorageBackendConfig{}, fmt.Errorf("storage_backends[%d]: base_path is required for type 'ftp'", entry.HumanIdx)
		}
	}

	return cfg, nil
}

func isValidSFTPHostKeySHA256(value string) bool {
	const prefix = "SHA256:"
	if !strings.HasPrefix(value, prefix) {
		return false
	}
	encoded := strings.TrimSpace(strings.TrimPrefix(value, prefix))
	if encoded == "" {
		return false
	}

	sum, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		sum, err = base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return false
		}
	}
	return len(sum) == 32
}

func validateStreamOffloadConfig(streams []StreamConfig, backends []StorageBackendConfig) error {
	knownBackends := make(map[string]struct{}, len(backends))
	for _, backend := range backends {
		knownBackends[backend.Name] = struct{}{}
	}
	usedOutputDirs := make(map[string]string, len(streams))

	for i := range streams {
		stream := &streams[i]
		stream.ArchiveOffloadBackend = strings.TrimSpace(stream.ArchiveOffloadBackend)
		if stream.ArchiveLocalRetentionHours < 0 {
			return fmt.Errorf("streams[%d] (uid:%s): archive_local_retention_hours must be >= 0", i+1, stream.StreamUID)
		}
		if stream.ArchiveOffloadBackend != "" {
			if _, ok := knownBackends[stream.ArchiveOffloadBackend]; !ok {
				return fmt.Errorf("streams[%d] (uid:%s): archive_offload_backend '%s' is not defined in storage_backends", i+1, stream.StreamUID, stream.ArchiveOffloadBackend)
			}
		}
		if !stream.EnableHLS {
			continue
		}
		outputDir := filepath.Clean(strings.TrimSpace(stream.OutputDir))
		if outputDir == "" {
			continue
		}
		if existingUID, exists := usedOutputDirs[outputDir]; exists && existingUID != stream.StreamUID {
			return fmt.Errorf("streams[%d] (uid:%s): output_dir '%s' duplicates stream uid:%s", i+1, stream.StreamUID, outputDir, existingUID)
		}
		usedOutputDirs[outputDir] = stream.StreamUID
	}
	return nil
}

// Init sets derived fields for stream configuration.
func (sc *StreamConfig) Init(humanIdx int) {
	NormalizeRuntimeStreamConfig(sc)

	if sc.EnableHLS && sc.OutputDir != "" {
		sc.PlaylistPath = filepath.Join(sc.OutputDir, "index.m3u8")
	}
	videoCodec := sc.TranscodeVideoCodec
	audioCodec := sc.TranscodeAudioCodec
	if videoCodec == "" {
		videoCodec = "none"
	}
	if audioCodec == "" {
		audioCodec = "none"
	}
	logging.Debugf("stream %d -> uid:%s mount:/%s transcode_mount:/%s hls:%t rtsp:%t depthHours:%d transcode_codecs:v=%s a=%s",
		humanIdx, sc.StreamUID, sc.MountPath, sc.TranscodeMountPath, sc.EnableHLS, sc.EnableRTSP, sc.ArchiveDepthHours, videoCodec, audioCodec)
}

// NormalizeRuntimeStreamConfig normalizes hot runtime fields without changing semantics.
func NormalizeRuntimeStreamConfig(sc *StreamConfig) {
	if sc == nil {
		return
	}
	sc.StreamUID = strings.TrimSpace(sc.StreamUID)
	sc.InputURL = strings.TrimSpace(sc.InputURL)
	sc.OutputDir = strings.TrimSpace(sc.OutputDir)
	sc.MountPath = strings.TrimPrefix(strings.TrimSpace(sc.MountPath), "/")
	sc.TranscodeMountPath = strings.TrimPrefix(strings.TrimSpace(sc.TranscodeMountPath), "/")
	sc.ArchiveOffloadBackend = strings.TrimSpace(sc.ArchiveOffloadBackend)
	sc.TranscodeVideoCodec = strings.TrimSpace(sc.TranscodeVideoCodec)
	sc.TranscodeAudioCodec = strings.TrimSpace(sc.TranscodeAudioCodec)
	sc.HLSDurabilitySyncMode = strings.ToLower(strings.TrimSpace(sc.HLSDurabilitySyncMode))
	if sc.HLSDurabilitySyncMode == "" {
		sc.HLSDurabilitySyncMode = HLSDurabilitySyncModeAlways
	}
}

// NormalizedRuntimeStreamConfig returns a normalized copy for runtime wiring paths.
func NormalizedRuntimeStreamConfig(sc StreamConfig) StreamConfig {
	NormalizeRuntimeStreamConfig(&sc)
	return sc
}

func (cfg *Config) CameraScanPortTimeout() time.Duration {
	if cfg == nil || cfg.CameraScanPortTimeoutMS <= 0 {
		return 600 * time.Millisecond
	}
	return time.Duration(cfg.CameraScanPortTimeoutMS) * time.Millisecond
}

func (cfg *Config) RTSPReadTimeout() time.Duration {
	if cfg == nil || cfg.RTSPReadTimeoutMS <= 0 {
		return 15 * time.Second
	}
	return time.Duration(cfg.RTSPReadTimeoutMS) * time.Millisecond
}

func (cfg *Config) CameraScanProbeTimeout() time.Duration {
	if cfg == nil || cfg.CameraScanProbeTimeoutMS <= 0 {
		return 2500 * time.Millisecond
	}
	return time.Duration(cfg.CameraScanProbeTimeoutMS) * time.Millisecond
}

func (cfg *Config) CameraScanResultTTL() time.Duration {
	if cfg == nil || cfg.CameraScanResultTTLMin <= 0 {
		return 24 * time.Hour
	}
	return time.Duration(cfg.CameraScanResultTTLMin) * time.Minute
}

func (cfg *Config) CameraScanCleanupEvery() time.Duration {
	return 30 * time.Minute
}

func parsePortRangeToken(token string) ([]int, error) {
	v := strings.TrimSpace(token)
	if v == "" {
		return nil, fmt.Errorf("empty token")
	}
	if !strings.Contains(v, "-") {
		p, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("invalid port")
		}
		if p <= 0 || p > 65535 {
			return nil, fmt.Errorf("port out of range")
		}
		return []int{p}, nil
	}
	parts := strings.Split(v, "-")
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid range syntax")
	}
	start, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return nil, fmt.Errorf("invalid range start")
	}
	end, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return nil, fmt.Errorf("invalid range end")
	}
	if start <= 0 || start > 65535 || end <= 0 || end > 65535 {
		return nil, fmt.Errorf("port out of range")
	}
	if end < start {
		return nil, fmt.Errorf("range end must be >= start")
	}
	out := make([]int, 0, end-start+1)
	for p := start; p <= end; p++ {
		out = append(out, p)
	}
	return out, nil
}
