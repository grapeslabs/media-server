package apihelper

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"

	"videostream/internal/config"
	"videostream/internal/validation"
)

type StreamSaveMode int

const (
	StreamSaveModeAdd StreamSaveMode = iota
	StreamSaveModeUpdateReplace
)

type ConfigManager struct {
	path            string
	mu              sync.RWMutex
	cfg             *config.Config
	streamRevisions map[string]uint64
}

var GlobalConfigManager *ConfigManager

// InitConfigManager initializes the global configuration manager.
func InitConfigManager(configPath string, cfg *config.Config) error {
	GlobalConfigManager = &ConfigManager{
		path: configPath,
		cfg:  cfg,
	}
	return nil
}

// GetConfig returns a copy of the current configuration.
func (cm *ConfigManager) GetConfig() *config.Config {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	cpy := *cm.cfg
	cpy.StorageBackends = append([]config.StorageBackendConfig(nil), cm.cfg.StorageBackends...)
	cpy.Streams = append([]config.StreamConfig(nil), cm.cfg.Streams...)
	cpy.CameraScanCommonPorts = append([]int(nil), cm.cfg.CameraScanCommonPorts...)
	cpy.CameraScanCommonPortRanges = append([]string(nil), cm.cfg.CameraScanCommonPortRanges...)
	return &cpy
}

// SaveToDisk writes the current configuration to the config file.
func (cm *ConfigManager) SaveToDisk() error {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	return writeConfigAtomically(cm.path, cm.cfg)
}

// SaveStream validates and stores a stream config in add/update-replace mode.
// Returns a copy of the stored config, safe to use outside the lock.
func (cm *ConfigManager) SaveStream(sc config.StreamConfig, mode StreamSaveMode) (bool, config.StreamConfig, error) {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	baseArchiveDir := cm.cfg.BaseArchiveDir
	knownBackends := make(map[string]struct{}, len(cm.cfg.StorageBackends))
	for i := range cm.cfg.StorageBackends {
		name := strings.TrimSpace(cm.cfg.StorageBackends[i].Name)
		if name == "" {
			continue
		}
		knownBackends[name] = struct{}{}
	}

	normalized, err := normalizeForAPI(sc, baseArchiveDir, knownBackends, cm.cfg.HLSDurabilitySyncMode)
	if err != nil {
		return false, config.StreamConfig{}, err
	}
	sc = normalized

	idx := -1
	for i := range cm.cfg.Streams {
		if cm.cfg.Streams[i].StreamUID == sc.StreamUID {
			idx = i
			break
		}
	}

	switch mode {
	case StreamSaveModeAdd:
		if idx >= 0 {
			return false, config.StreamConfig{}, errors.New("stream_uid already exists")
		}
	case StreamSaveModeUpdateReplace:
		if idx < 0 {
			return false, config.StreamConfig{}, errors.New("stream not found")
		}
	default:
		return false, config.StreamConfig{}, errors.New("unsupported save mode")
	}

	usedMounts := make(map[string]string)
	for i := range cm.cfg.Streams {
		s := cm.cfg.Streams[i]
		if mode == StreamSaveModeUpdateReplace && s.StreamUID == sc.StreamUID {
			continue
		}
		if s.MountPath != "" {
			usedMounts[s.MountPath] = s.StreamUID
		}
		if s.TranscodeMountPath != "" {
			usedMounts[s.TranscodeMountPath] = s.StreamUID
		}
	}
	if err := validation.ValidateMountUniqueness(sc.StreamUID, sc.MountPath, sc.TranscodeMountPath, usedMounts); err != nil {
		return false, config.StreamConfig{}, err
	}
	if sc.EnableHLS {
		newOutput := path.Clean(strings.TrimSpace(sc.OutputDir))
		for i := range cm.cfg.Streams {
			existing := cm.cfg.Streams[i]
			if mode == StreamSaveModeUpdateReplace && existing.StreamUID == sc.StreamUID {
				continue
			}
			if !existing.EnableHLS {
				continue
			}
			existingOutput := path.Clean(strings.TrimSpace(existing.OutputDir))
			if existingOutput == "" {
				continue
			}
			if existingOutput == newOutput {
				return false, config.StreamConfig{}, fmt.Errorf("output_dir '%s' is already used by stream_uid '%s'", sc.OutputDir, existing.StreamUID)
			}
		}
	}

	if idx >= 0 {
		sc.Init(idx + 1)
		cm.cfg.Streams[idx] = sc
		cm.bumpStreamRevisionLocked(sc.StreamUID)
		return false, cm.cfg.Streams[idx], nil
	}

	sc.Init(len(cm.cfg.Streams) + 1)
	cm.cfg.Streams = append(cm.cfg.Streams, sc)
	cm.bumpStreamRevisionLocked(sc.StreamUID)
	return true, cm.cfg.Streams[len(cm.cfg.Streams)-1], nil
}

func normalizeForAPI(sc config.StreamConfig, baseArchiveDir string, knownBackends map[string]struct{}, globalHLSDurabilityMode string) (config.StreamConfig, error) {
	mode := strings.ToLower(strings.TrimSpace(globalHLSDurabilityMode))
	if mode == "" {
		mode = config.HLSDurabilitySyncModeAlways
	}
	// Runtime durability mode is server-level and must be applied uniformly
	// to all API-created/updated streams.
	sc.HLSDurabilitySyncMode = mode
	config.NormalizeRuntimeStreamConfig(&sc)

	baseArchiveDir = strings.TrimSpace(baseArchiveDir)
	if baseArchiveDir == "" {
		baseArchiveDir = "/var/www"
	}
	baseArchiveDir = path.Clean(baseArchiveDir)

	if sc.StreamUID == "" {
		return config.StreamConfig{}, errors.New("stream_uid is required")
	}
	if !validation.ValidateStreamUID(sc.StreamUID) {
		return config.StreamConfig{}, errors.New("invalid stream_uid format")
	}

	if sc.InputURL == "" {
		return config.StreamConfig{}, errors.New("input_url is required")
	}
	if !validation.ValidateInputURL(sc.InputURL) {
		return config.StreamConfig{}, errors.New("invalid input_url format")
	}

	if sc.ArchiveLocalRetentionHours < 0 {
		return config.StreamConfig{}, errors.New("archive_local_retention_hours must be >= 0")
	}
	if sc.ArchiveOffloadBackend != "" {
		if _, ok := knownBackends[sc.ArchiveOffloadBackend]; !ok {
			return config.StreamConfig{}, fmt.Errorf("archive_offload_backend '%s' is not defined in storage_backends", sc.ArchiveOffloadBackend)
		}
	}

	if sc.SegmentDuration == 0 {
		sc.SegmentDuration = validation.DefaultSegmentDuration
	}
	if !validation.ValidateSegmentDuration(sc.SegmentDuration) {
		return config.StreamConfig{}, fmt.Errorf("segment_duration must be integer in range [%d..%d]", validation.MinSegmentDuration, validation.MaxSegmentDuration)
	}

	videoCodec, err := validation.NormalizeVideoCodec(sc.TranscodeVideoCodec)
	if err != nil {
		return config.StreamConfig{}, err
	}
	sc.TranscodeVideoCodec = videoCodec

	audioCodec, err := validation.NormalizeAudioCodec(sc.TranscodeAudioCodec)
	if err != nil {
		return config.StreamConfig{}, err
	}
	sc.TranscodeAudioCodec = audioCodec

	if !sc.EnableHLS && !sc.EnableRTSP {
		return config.StreamConfig{}, errors.New("at least one of enable_hls or enable_rtsp must be true")
	}

	if sc.EnableHLS {
		if strings.TrimSpace(sc.OutputDir) == "" {
			sc.OutputDir = path.Join(baseArchiveDir, sc.StreamUID)
		}
		out, err := validation.ValidateOutputDir(sc.OutputDir)
		if err != nil {
			return config.StreamConfig{}, err
		}
		sc.OutputDir = out
	} else {
		sc.OutputDir = ""
	}

	if !sc.EnableRTSP {
		sc.MountPath = ""
		sc.TranscodeMountPath = ""
	} else {
		mount, err := validation.NormalizeMountPath(sc.MountPath)
		if err != nil {
			return config.StreamConfig{}, fmt.Errorf("invalid mount_path: %w", err)
		}
		sc.MountPath = mount

		transMount, err := validation.NormalizeMountPath(sc.TranscodeMountPath)
		if err != nil {
			return config.StreamConfig{}, fmt.Errorf("invalid transcode_mount_path: %w", err)
		}
		sc.TranscodeMountPath = transMount

		if sc.MountPath == "" && sc.TranscodeMountPath == "" {
			return config.StreamConfig{}, errors.New("mount_path or transcode_mount_path required when enable_rtsp=true")
		}
		if sc.MountPath != "" && sc.MountPath == sc.TranscodeMountPath {
			sc.TranscodeMountPath = ""
		}
	}

	return sc, nil
}

// RemoveStream removes a stream from the configuration by UID.
func (cm *ConfigManager) RemoveStream(uid string) bool {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	for i := range cm.cfg.Streams {
		if cm.cfg.Streams[i].StreamUID == uid {
			cm.cfg.Streams = append(cm.cfg.Streams[:i], cm.cfg.Streams[i+1:]...)
			cm.bumpStreamRevisionLocked(uid)
			return true
		}
	}
	return false
}

func (cm *ConfigManager) CurrentStreamRevision(uid string) uint64 {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	if cm.streamRevisions == nil {
		return 0
	}
	return cm.streamRevisions[uid]
}

// IsStreamExists checks if a stream with the given UID exists.
func (cm *ConfigManager) IsStreamExists(uid string) bool {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	for _, s := range cm.cfg.Streams {
		if s.StreamUID == uid {
			return true
		}
	}
	return false
}

// FindStreamByUID returns a copy of the stream configuration for a given UID.
// Returns the config and true if found, zero value and false otherwise.
func (cm *ConfigManager) FindStreamByUID(uid string) (config.StreamConfig, bool) {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	for i := range cm.cfg.Streams {
		if cm.cfg.Streams[i].StreamUID == uid {
			return cm.cfg.Streams[i], true
		}
	}
	return config.StreamConfig{}, false
}

// FindIndexByUID returns the index of a stream for a given UID.
func (cm *ConfigManager) FindIndexByUID(uid string) int {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	for i := range cm.cfg.Streams {
		if cm.cfg.Streams[i].StreamUID == uid {
			return i
		}
	}
	return -1
}

func (cm *ConfigManager) bumpStreamRevisionLocked(uid string) uint64 {
	if uid == "" {
		return 0
	}
	if cm.streamRevisions == nil {
		cm.streamRevisions = make(map[string]uint64)
	}
	cm.streamRevisions[uid]++
	return cm.streamRevisions[uid]
}
