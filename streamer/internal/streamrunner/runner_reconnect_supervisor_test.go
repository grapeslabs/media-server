package streamrunner

import (
	"testing"
	"time"
	"videostream/internal/config"
)

func TestShouldPreferTCPForBoundaryIntegrityRecovery(t *testing.T) {
	if !shouldPreferTCPForBoundaryIntegrityRecovery("request", "invalid video start boundary: incomplete HEVC decoder init chain") {
		t.Fatalf("boundary-integrity reconnect reason must force TCP preference")
	}
	if !shouldPreferTCPForBoundaryIntegrityRecovery("request", "boundary integrity degraded after reconnect") {
		t.Fatalf("explicit boundary-integrity reason must force TCP preference")
	}
	if shouldPreferTCPForBoundaryIntegrityRecovery("read-frame-failure", "invalid video start boundary") {
		t.Fatalf("non-request triggers must not rewrite transport preference")
	}
	if shouldPreferTCPForBoundaryIntegrityRecovery("request", "Connection timed out") {
		t.Fatalf("timeout reconnects must keep existing timeout transport policy")
	}
}

func TestReconnectBackoffCapForHTTPInputs(t *testing.T) {
	runner := &StreamRunner{SC: &config.StreamConfig{InputURL: "http://127.0.0.1:8080/259"}}
	if got := reconnectBackoffCapForRunner(runner); got != reconnectHTTPBackoffMax {
		t.Fatalf("http backoff cap = %s, want %s", got, reconnectHTTPBackoffMax)
	}
	if got := capReconnectDelay(5*time.Minute, reconnectBackoffCapForRunner(runner)); got != reconnectHTTPBackoffMax {
		t.Fatalf("capped delay = %s, want %s", got, reconnectHTTPBackoffMax)
	}

	rtspRunner := &StreamRunner{SC: &config.StreamConfig{InputURL: "rtsp://example/stream"}}
	if got := reconnectBackoffCapForRunner(rtspRunner); got != 0 {
		t.Fatalf("rtsp backoff cap = %s, want none", got)
	}
	if got := capReconnectDelay(5*time.Minute, reconnectBackoffCapForRunner(rtspRunner)); got != 5*time.Minute {
		t.Fatalf("uncapped delay = %s, want 5m", got)
	}
}
