package archivestorage

import (
	"fmt"
	"strings"

	"videostream/internal/config"
)

func BuildWritableRemotesFromConfig(backends []config.StorageBackendConfig) ([]WritableBackend, error) {
	remotes := make([]WritableBackend, 0, len(backends))
	for i := range backends {
		backendCfg := backends[i]
		switch strings.ToLower(strings.TrimSpace(backendCfg.Type)) {
		case "s3":
			backend, err := NewS3BackendFromConfig(backendCfg)
			if err != nil {
				return nil, fmt.Errorf("storage_backends[%d] (%s): %w", i+1, strings.TrimSpace(backendCfg.Name), err)
			}
			remotes = append(remotes, backend)
		case "sftp":
			backend, err := NewSFTPBackendFromConfig(backendCfg)
			if err != nil {
				return nil, fmt.Errorf("storage_backends[%d] (%s): %w", i+1, strings.TrimSpace(backendCfg.Name), err)
			}
			remotes = append(remotes, backend)
		case "ftp":
			backend, err := NewFTPBackendFromConfig(backendCfg)
			if err != nil {
				return nil, fmt.Errorf("storage_backends[%d] (%s): %w", i+1, strings.TrimSpace(backendCfg.Name), err)
			}
			remotes = append(remotes, backend)
		default:
			continue
		}
	}
	return remotes, nil
}

func BuildDefaultResolverFromConfig(backends []config.StorageBackendConfig) (*Resolver, error) {
	remotes, err := BuildWritableRemotesFromConfig(backends)
	if err != nil {
		return nil, err
	}
	return NewWritableResolver(NewLocalBackend(), remotes...), nil
}
