package cameradiscovery

import (
	"context"
	"testing"

	"videostream/internal/cameradiscovery/probe"
)

func TestScanSingleHostARPOnlyCreatesCamera(t *testing.T) {
	cfg := ManagerConfig{
		CommonPorts: nil,
	}
	camera, reachable, warnings := scanSingleHost(
		context.Background(),
		cfg,
		"192.168.1.10",
		"00:1B:2A:AA:BB:CC",
		nil,
	)
	if !reachable {
		t.Fatalf("expected host to be reachable via ARP")
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	if camera == nil {
		t.Fatalf("expected camera result for ARP-only host")
	}
	if camera.MACAddress != "00:1b:2a:aa:bb:cc" {
		t.Fatalf("unexpected normalized mac: %q", camera.MACAddress)
	}
	if !hasProtocol(camera.DetectedProtocols, "ARP") {
		t.Fatalf("expected ARP protocol in detected list: %v", camera.DetectedProtocols)
	}
	if camera.Vendor != "hikvision" {
		t.Fatalf("expected hikvision vendor hint from OUI lookup, got %q", camera.Vendor)
	}
}

func TestScanSingleHostARPOnlyPopularOUIVendors(t *testing.T) {
	cfg := ManagerConfig{CommonPorts: nil}
	cases := []struct {
		name string
		mac  string
		want string
	}{
		{name: "Hikvision", mac: "00:1B:2A:AA:BB:CC", want: "hikvision"},
		{name: "Dahua", mac: "3C:2C:30:AA:BB:CC", want: "dahua"},
		{name: "Axis", mac: "AC:CC:8E:AA:BB:CC", want: "axis"},
		{name: "Uniview", mac: "D4:E0:B0:AA:BB:CC", want: "uniview"},
		{name: "Hanwha", mac: "14:14:4B:AA:BB:CC", want: "hanwha"},
		{name: "Reolink", mac: "EC:71:DB:AA:BB:CC", want: "reolink"},
		{name: "Tiandy", mac: "E4:E6:6C:AA:BB:CC", want: "tiandy"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			camera, reachable, warnings := scanSingleHost(
				context.Background(),
				cfg,
				"192.168.1.20",
				tc.mac,
				nil,
			)
			if !reachable {
				t.Fatalf("expected host to be reachable via ARP")
			}
			if len(warnings) != 0 {
				t.Fatalf("expected no warnings, got %v", warnings)
			}
			if camera == nil {
				t.Fatalf("expected camera result for ARP-only host")
			}
			if camera.Vendor != tc.want {
				t.Fatalf("vendor=%q want=%q mac=%q", camera.Vendor, tc.want, tc.mac)
			}
		})
	}
}

func TestScanSingleHostNoSignalsReturnsNil(t *testing.T) {
	cfg := ManagerConfig{
		CommonPorts: nil,
	}
	camera, reachable, warnings := scanSingleHost(context.Background(), cfg, "192.168.1.11", "", nil)
	if reachable {
		t.Fatalf("expected host to be unreachable without ARP/ports/ONVIF")
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	if camera != nil {
		t.Fatalf("expected no camera result")
	}
}

func TestScanSingleHostARPOnlyUnknownVendorSkipped(t *testing.T) {
	cfg := ManagerConfig{CommonPorts: nil}
	camera, reachable, warnings := scanSingleHost(
		context.Background(),
		cfg,
		"192.168.1.12",
		"02:11:22:33:44:55",
		nil,
	)
	if !reachable {
		t.Fatalf("expected host to be reachable via ARP")
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	if camera != nil {
		t.Fatalf("expected unknown ARP-only device to be skipped, got %#v", camera)
	}
}

func TestScanSingleHostZeroMACSkipped(t *testing.T) {
	cfg := ManagerConfig{CommonPorts: nil}
	camera, reachable, warnings := scanSingleHost(
		context.Background(),
		cfg,
		"192.168.1.13",
		"00:00:00:00:00:00",
		nil,
	)
	if reachable {
		t.Fatalf("expected zero-mac host to be treated as unreachable without other signals")
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	if camera != nil {
		t.Fatalf("expected zero-mac host to be skipped")
	}
}

func TestScanSingleHostONVIFModelInfersVendor(t *testing.T) {
	cfg := ManagerConfig{CommonPorts: nil}
	camera, reachable, warnings := scanSingleHost(
		context.Background(),
		cfg,
		"192.168.1.200",
		"",
		&probe.ONVIFDevice{
			IP:    "192.168.1.200",
			Model: "tc-c34hs%20spec%3ai3%2fe%2fy%2fc%2fsd%2f2.8mm%2fv4.2",
		},
	)
	if !reachable {
		t.Fatalf("expected host to be reachable via ONVIF")
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", warnings)
	}
	if camera == nil {
		t.Fatalf("expected camera result")
	}
	if camera.Vendor != "tiandy" {
		t.Fatalf("vendor=%q want=%q", camera.Vendor, "tiandy")
	}
	if camera.Model == "" {
		t.Fatalf("expected normalized model to be non-empty")
	}
	if !hasProtocol(camera.DetectedProtocols, "ONVIF") {
		t.Fatalf("expected ONVIF protocol in detected list: %v", camera.DetectedProtocols)
	}
}

func hasProtocol(protocols []string, protocol string) bool {
	for _, item := range protocols {
		if item == protocol {
			return true
		}
	}
	return false
}
