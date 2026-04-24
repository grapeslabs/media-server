package streamrunner

import "testing"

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
