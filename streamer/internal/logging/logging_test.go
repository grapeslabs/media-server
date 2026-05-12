package logging

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"regexp"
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

func TestLogLineFormatUsesTimestampSeverityMessage(t *testing.T) {
	prevLevel := GetLevel()
	prevWriter := log.Writer()
	prevFlags := log.Flags()
	prevPrefix := log.Prefix()
	defer func() {
		SetLevel(prevLevel)
		log.SetOutput(prevWriter)
		log.SetFlags(prevFlags)
		log.SetPrefix(prevPrefix)
	}()

	var buf bytes.Buffer
	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	SetLevel(LevelDebug)

	Infof("stream %s started", "stream_259")
	Warn("HLS timing discontinuity detected", "uid=stream_259")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected two log lines, got %d:\n%s", len(lines), buf.String())
	}
	assertFormattedLogLine(t, lines[0], "INFO", "stream stream_259 started")
	assertFormattedLogLine(t, lines[1], "WARNING", "HLS timing discontinuity detected uid=stream_259")
	for _, line := range lines {
		if strings.Contains(line, "[INFO]") || strings.Contains(line, "[WARN]") || strings.Contains(line, "[WARNING]") {
			t.Fatalf("log line must not use bracket severity prefix: %q", line)
		}
	}
}

func TestLogLineFormatHonorsFiltering(t *testing.T) {
	prevLevel := GetLevel()
	prevWriter := log.Writer()
	prevFlags := log.Flags()
	prevPrefix := log.Prefix()
	defer func() {
		SetLevel(prevLevel)
		log.SetOutput(prevWriter)
		log.SetFlags(prevFlags)
		log.SetPrefix(prevPrefix)
	}()

	var buf bytes.Buffer
	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	SetLevel(LevelError)

	Info("hidden")
	Error("visible")

	out := strings.TrimSpace(buf.String())
	if strings.Contains(out, "hidden") {
		t.Fatalf("filtered info log must not be emitted: %q", out)
	}
	assertFormattedLogLine(t, out, "ERROR", "visible")
}

func assertFormattedLogLine(t *testing.T, line, wantSeverity, wantMessage string) {
	t.Helper()

	re := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2} ` + regexp.QuoteMeta(wantSeverity) + ` ` + regexp.QuoteMeta(wantMessage) + `$`)
	if !re.MatchString(line) {
		t.Fatalf("unexpected log format:\n got: %q\nwant: <RFC3339> %s %s", line, wantSeverity, wantMessage)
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
