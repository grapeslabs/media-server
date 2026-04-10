package streamrunner

import (
	"strings"
	"testing"
	"videostream/internal/config"
)

func TestRequestInputReconnectLogsNormalizedReason(t *testing.T) {
	logBuf, restore := withCapturedLogs(t)
	defer restore()

	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_reason_normalized"},
	}

	runner.RequestInputReconnect("   ")

	reason, hard, ok := runner.popReconnectRequest()
	if !ok {
		t.Fatalf("expected reconnect request")
	}
	if hard {
		t.Fatalf("expected soft reconnect")
	}
	if reason != "unspecified reason" {
		t.Fatalf("expected normalized reason, got %q", reason)
	}

	out := logBuf.String()
	if strings.Count(out, "input reconnect requested") != 1 {
		t.Fatalf("expected exactly one soft reconnect log, got: %q", out)
	}
	if !strings.Contains(out, "(uid:uid_reason_normalized)") {
		t.Fatalf("expected stream uid in log, got: %q", out)
	}
	if !strings.Contains(out, "unspecified reason") {
		t.Fatalf("expected normalized reason in log, got: %q", out)
	}
}

func TestRequestInputReconnectHardLogsUidAndReason(t *testing.T) {
	logBuf, restore := withCapturedLogs(t)
	defer restore()

	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_hard_reason"},
	}

	runner.RequestInputReconnectHard("watchdog lock hang 45.0s")

	reason, hard, ok := runner.popReconnectRequest()
	if !ok {
		t.Fatalf("expected reconnect request")
	}
	if !hard {
		t.Fatalf("expected hard reconnect")
	}
	if reason != "watchdog lock hang 45.0s" {
		t.Fatalf("expected hard reconnect reason, got %q", reason)
	}

	out := logBuf.String()
	if strings.Count(out, "input HARD reconnect requested") != 1 {
		t.Fatalf("expected exactly one hard reconnect log, got: %q", out)
	}
	if !strings.Contains(out, "(uid:uid_hard_reason)") {
		t.Fatalf("expected stream uid in log, got: %q", out)
	}
	if !strings.Contains(out, "watchdog lock hang 45.0s") {
		t.Fatalf("expected hard reconnect reason in log, got: %q", out)
	}
}

func TestRequestInputReconnectThrottleSuppressesDuplicateSoftLogs(t *testing.T) {
	logBuf, restore := withCapturedLogs(t)
	defer restore()

	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_soft_throttle_logs"},
	}

	runner.RequestInputReconnect("first reason")
	runner.RequestInputReconnect("second reason ignored by throttle")

	reason, hard, ok := runner.popReconnectRequest()
	if !ok {
		t.Fatalf("expected reconnect request")
	}
	if hard {
		t.Fatalf("expected soft reconnect")
	}
	if reason != "first reason" {
		t.Fatalf("expected first reason to be kept, got %q", reason)
	}

	out := logBuf.String()
	if strings.Count(out, "input reconnect requested") != 1 {
		t.Fatalf("expected throttle to suppress duplicate soft reconnect log, got: %q", out)
	}
	if strings.Contains(out, "second reason ignored by throttle") {
		t.Fatalf("expected throttled reason to be absent from log, got: %q", out)
	}
}
