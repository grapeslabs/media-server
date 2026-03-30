package cameradiscovery

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func captureScreenshot(ctx context.Context, streamURL string, dstPath string, timeout time.Duration) error {
	if strings.TrimSpace(streamURL) == "" {
		return fmt.Errorf("empty stream url")
	}
	if strings.TrimSpace(dstPath) == "" {
		return fmt.Errorf("empty destination path")
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := []string{
		"-hide_banner",
		"-loglevel", "error",
	}
	if strings.HasPrefix(strings.ToLower(streamURL), "rtsp://") {
		args = append(args, "-rtsp_transport", "tcp")
	}
	args = append(args,
		"-i", streamURL,
		"-frames:v", "1",
		"-q:v", "3",
		"-y",
		dstPath,
	)

	cmd := exec.CommandContext(cctx, "ffmpeg", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg screenshot failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	info, err := os.Stat(dstPath)
	if err != nil {
		return err
	}
	if info.Size() <= 0 {
		return fmt.Errorf("screenshot file is empty")
	}
	return nil
}

