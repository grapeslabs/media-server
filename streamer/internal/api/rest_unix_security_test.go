package api

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestApplyUnixSocketPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket mode semantics are not applicable on windows")
	}

	tmpDir := t.TempDir()
	socketPath := filepath.Join(tmpDir, "videostream.sock")
	if err := os.WriteFile(socketPath, []byte("x"), 0o777); err != nil {
		t.Fatalf("write temp socket file: %v", err)
	}

	if err := applyUnixSocketPermissions(socketPath); err != nil {
		t.Fatalf("applyUnixSocketPermissions: %v", err)
	}

	info, err := os.Stat(socketPath)
	if err != nil {
		t.Fatalf("stat socket file: %v", err)
	}
	if got := info.Mode().Perm(); got != unixSocketFileMode {
		t.Fatalf("socket mode = %04o, want %04o", got, unixSocketFileMode)
	}
}
