package logging

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

const (
	EnvLogStdoutPath = "MEDIA_LOG_STDOUT_PATH"
	EnvLogStderrPath = "MEDIA_LOG_STDERR_PATH"
)

func RegisterReloadSignal(ch chan<- os.Signal) {
	signal.Notify(ch, syscall.SIGHUP)
}

func IsReloadSignal(sig os.Signal) bool {
	return sig == syscall.SIGHUP
}

func ReopenStandardLogFiles() error {
	stdoutPath := strings.TrimSpace(os.Getenv(EnvLogStdoutPath))
	stderrPath := strings.TrimSpace(os.Getenv(EnvLogStderrPath))

	var errs []error
	if stdoutPath != "" {
		if err := reopenFD(syscall.Stdout, stdoutPath); err != nil {
			errs = append(errs, fmt.Errorf("stdout reopen failed: %w", err))
		}
	}
	if stderrPath != "" {
		if err := reopenFD(syscall.Stderr, stderrPath); err != nil {
			errs = append(errs, fmt.Errorf("stderr reopen failed: %w", err))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func reopenFD(fd int, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	defer f.Close()

	if err := syscall.Dup2(int(f.Fd()), fd); err != nil {
		return err
	}
	return nil
}
