package apihelper

import (
	"fmt"
	"os"
	"path/filepath"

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
)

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

	if err := toml.NewEncoder(tempFile).Encode(cfg); err != nil {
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

	cleanupTemp = false
	return nil
}
