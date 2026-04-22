package logging

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/getsentry/sentry-go"
)

func TestParseLevelAndNormalizedName(t *testing.T) {
	tests := []struct {
		in      string
		want    Level
		wantErr bool
	}{
		{in: "debug", want: LevelDebug},
		{in: "info", want: LevelInfo},
		{in: "", want: LevelInfo},
		{in: "warning", want: LevelWarn},
		{in: "err", want: LevelError},
		{in: "crit", want: LevelCritical},
		{in: "bad", wantErr: true},
	}

	for _, tc := range tests {
		got, err := ParseLevel(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("expected error for %q", tc.in)
			}
			continue
		}
		if err != nil {
			t.Fatalf("unexpected error for %q: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("expected %v, got %v for %q", tc.want, got, tc.in)
		}
		name, err := NormalizedLevelName(tc.in)
		if err != nil {
			t.Fatalf("NormalizedLevelName(%q) failed: %v", tc.in, err)
		}
		if name != tc.want.String() {
			t.Fatalf("expected normalized name %q, got %q", tc.want.String(), name)
		}
	}
}

func TestSetLevelAndEnabled(t *testing.T) {
	prev := GetLevel()
	defer SetLevel(prev)

	SetLevel(LevelWarn)
	if Enabled(LevelInfo) {
		t.Fatal("info must be disabled at warn level")
	}
	if !Enabled(LevelWarn) || !Enabled(LevelError) {
		t.Fatal("warn/error must be enabled at warn level")
	}

	if err := SetLevelFromString("debug"); err != nil {
		t.Fatalf("SetLevelFromString(debug) failed: %v", err)
	}
	if GetLevel() != LevelDebug {
		t.Fatalf("expected debug level, got %v", GetLevel())
	}
	if err := SetLevelFromString("unsupported"); err == nil {
		t.Fatal("expected error for unsupported level")
	}
}

func TestReopenHelpers(t *testing.T) {
	if !IsReloadSignal(syscall.SIGHUP) {
		t.Fatal("expected SIGHUP to be reload signal")
	}
	if IsReloadSignal(syscall.SIGTERM) {
		t.Fatal("expected SIGTERM to be non-reload signal")
	}

	ch := make(chan os.Signal, 1)
	RegisterReloadSignal(ch)
}

func TestReopenStandardLogFilesWithEnv(t *testing.T) {
	oldOut := os.Getenv(EnvLogStdoutPath)
	oldErr := os.Getenv(EnvLogStderrPath)
	defer func() {
		_ = os.Setenv(EnvLogStdoutPath, oldOut)
		_ = os.Setenv(EnvLogStderrPath, oldErr)
	}()

	_ = os.Unsetenv(EnvLogStdoutPath)
	_ = os.Unsetenv(EnvLogStderrPath)
	if err := ReopenStandardLogFiles(); err != nil {
		t.Fatalf("expected nil when env vars are empty, got %v", err)
	}

	invalidOut := filepath.Join(t.TempDir(), "missing", "stdout.log")
	invalidErr := filepath.Join(t.TempDir(), "missing", "stderr.log")
	_ = os.Setenv(EnvLogStdoutPath, invalidOut)
	_ = os.Setenv(EnvLogStderrPath, invalidErr)
	err := ReopenStandardLogFiles()
	if err == nil {
		t.Fatal("expected reopen errors for invalid paths")
	}
	msg := err.Error()
	if !strings.Contains(msg, "stdout reopen failed") || !strings.Contains(msg, "stderr reopen failed") {
		t.Fatalf("expected joined stdout/stderr errors, got: %v", err)
	}
}

func TestSentryLevelAndTracingHelpers(t *testing.T) {
	if toSentryLevel(LevelDebug) != sentry.LevelDebug {
		t.Fatal("debug mapping mismatch")
	}
	if toSentryLevel(LevelInfo) != sentry.LevelInfo {
		t.Fatal("info mapping mismatch")
	}
	if toSentryLevel(LevelWarn) != sentry.LevelWarning {
		t.Fatal("warn mapping mismatch")
	}
	if toSentryLevel(LevelError) != sentry.LevelError {
		t.Fatal("error mapping mismatch")
	}
	if toSentryLevel(LevelCritical) != sentry.LevelFatal {
		t.Fatal("critical mapping mismatch")
	}

	if shouldEnableTracing(false, 0, 0) {
		t.Fatal("tracing should be disabled")
	}
	if !shouldEnableTracing(true, 0, 0) {
		t.Fatal("tracing should be enabled by flag")
	}
	if !shouldEnableTracing(false, 0.1, 0) {
		t.Fatal("tracing should be enabled by traces sample rate")
	}
	if !shouldEnableTracing(false, 0, 0.1) {
		t.Fatal("tracing should be enabled by profiles sample rate")
	}

	if got := normalizeTracesSampleRate(false, 0.2, 0); got != 0.2 {
		t.Fatalf("expected direct traces sample rate 0.2, got %v", got)
	}
	if got := normalizeTracesSampleRate(true, 0, 0); got != 1.0 {
		t.Fatalf("expected traces sample rate 1.0 when tracing enabled, got %v", got)
	}
	if got := normalizeTracesSampleRate(false, 0, 0.2); got != 1.0 {
		t.Fatalf("expected traces sample rate 1.0 when profiles enabled, got %v", got)
	}
	if got := normalizeTracesSampleRate(false, 0, 0); got != 0 {
		t.Fatalf("expected traces sample rate 0, got %v", got)
	}
}

func TestInitSentryStateTransitions(t *testing.T) {
	prev := currentSentryState()
	defer sentryCfg.Store(prev)

	if err := InitSentry(SentryOptions{}); err != nil {
		t.Fatalf("InitSentry(empty) failed: %v", err)
	}
	st := currentSentryState()
	if st.enabled {
		t.Fatal("expected sentry disabled with empty DSN")
	}
	if st.minLevel != LevelError {
		t.Fatalf("expected default min level error, got %v", st.minLevel)
	}

	err := InitSentry(SentryOptions{
		DSN:      "http://public@example.com/1",
		MinLevel: "bad-level",
	})
	if err == nil {
		t.Fatal("expected InitSentry to fail on invalid min level")
	}

	reportToSentry(LevelError, "test message when disabled")
}

func TestRedactURLCredentials(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "rtsp user password",
			in:   "rtsp://user:pass@10.0.0.1:554/live",
			want: "rtsp://redacted:redacted@10.0.0.1:554/live",
		},
		{
			name: "rtsp username only",
			in:   "rtsp://user@10.0.0.1:554/live",
			want: "rtsp://redacted@10.0.0.1:554/live",
		},
		{
			name: "no credentials",
			in:   "rtsp://10.0.0.1:554/live",
			want: "rtsp://10.0.0.1:554/live",
		},
		{
			name: "parse error fallback",
			in:   "rtsp://user:pass@10.0.0.1:554/live%zz",
			want: "rtsp://redacted:redacted@10.0.0.1:554/live%zz",
		},
		{
			name: "empty",
			in:   "",
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactURLCredentials(tc.in)
			if got != tc.want {
				t.Fatalf("RedactURLCredentials(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
