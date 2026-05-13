package netutil

import "testing"

func TestExpandNetworkRangeSingleIP(t *testing.T) {
	hosts, err := ExpandNetworkRange("192.168.1.10", 16, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(hosts) != 1 || hosts[0].String() != "192.168.1.10" {
		t.Fatalf("unexpected hosts: %+v", hosts)
	}
}

func TestExpandNetworkRangeCIDR(t *testing.T) {
	hosts, err := ExpandNetworkRange("192.168.1.0/30", 16, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(hosts) != 4 {
		t.Fatalf("expected 4 hosts, got %d", len(hosts))
	}
	if hosts[0].String() != "192.168.1.0" || hosts[3].String() != "192.168.1.3" {
		t.Fatalf("unexpected cidr expansion: %+v", hosts)
	}
}

func TestExpandNetworkRangeDashRange(t *testing.T) {
	hosts, err := ExpandNetworkRange("10.0.0.5-10.0.0.7", 16, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(hosts) != 3 {
		t.Fatalf("expected 3 hosts, got %d", len(hosts))
	}
	if hosts[0].String() != "10.0.0.5" || hosts[2].String() != "10.0.0.7" {
		t.Fatalf("unexpected range expansion: %+v", hosts)
	}
}

func TestExpandNetworkRangeTooLarge(t *testing.T) {
	_, err := ExpandNetworkRange("192.168.0.0/24", 32, true)
	if err == nil {
		t.Fatalf("expected error for oversized range")
	}
}

func TestExpandNetworkRangePrivateOnly(t *testing.T) {
	_, err := ExpandNetworkRange("8.8.8.8", 16, true)
	if err == nil {
		t.Fatalf("expected private-only validation error")
	}
}

func TestNormalizeMAC(t *testing.T) {
	if got := NormalizeMAC("00:1B:2A:AA:BB:CC"); got != "00:1b:2a:aa:bb:cc" {
		t.Fatalf("NormalizeMAC()=%q", got)
	}
	if got := NormalizeMAC(""); got != "" {
		t.Fatalf("NormalizeMAC(empty)=%q", got)
	}
}

func TestIsZeroMAC(t *testing.T) {
	if !IsZeroMAC("00:00:00:00:00:00") {
		t.Fatalf("expected true for zero mac")
	}
	if IsZeroMAC("00:1b:2a:aa:bb:cc") {
		t.Fatalf("expected false for non-zero mac")
	}
}

func TestHasPort(t *testing.T) {
	if !HasPort([]int{80, 443, 554}, 443) {
		t.Fatalf("expected port 443 to exist")
	}
	if HasPort([]int{80, 443, 554}, 8080) {
		t.Fatalf("did not expect port 8080")
	}
}

func TestIntToKey(t *testing.T) {
	if got := IntToKey(554); got != "554" {
		t.Fatalf("IntToKey(554)=%q", got)
	}
	if got := IntToKey(0); got != "0" {
		t.Fatalf("IntToKey(0)=%q", got)
	}
}
