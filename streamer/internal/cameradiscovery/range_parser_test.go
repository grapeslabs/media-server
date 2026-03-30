package cameradiscovery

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

