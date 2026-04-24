package streamio

import (
	"errors"
	"testing"
	"time"
)

func TestRTSPTransportOrder(t *testing.T) {
	tests := []struct {
		name      string
		preferred string
		want      []string
	}{
		{name: "default", preferred: "", want: []string{"tcp", "udp"}},
		{name: "tcp", preferred: "tcp", want: []string{"tcp", "udp"}},
		{name: "udp", preferred: "udp", want: []string{"udp", "tcp"}},
		{name: "invalid", preferred: "xxx", want: []string{"tcp", "udp"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := rtspTransportOrder(tc.preferred)
			if len(got) != len(tc.want) {
				t.Fatalf("unexpected order len: got=%d want=%d", len(got), len(tc.want))
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("unexpected order at idx=%d: got=%q want=%q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestDefaultRTSPTransportForInput(t *testing.T) {
	tests := []struct {
		inputURL string
		want     string
	}{
		{inputURL: "rtsp://example.local:554/live", want: "tcp"},
		{inputURL: "rtsps://example.local/live", want: "tcp"},
		{inputURL: "http://example.local/live.m3u8", want: ""},
		{inputURL: "not a url", want: ""},
	}

	for _, tc := range tests {
		got := DefaultRTSPTransportForInput(tc.inputURL)
		if got != tc.want {
			t.Fatalf("default transport mismatch for %q: got=%q want=%q", tc.inputURL, got, tc.want)
		}
	}
}

func TestShouldSwitchRTSPToUDP(t *testing.T) {
	original := defaultRTSPTimeoutUS
	t.Cleanup(func() {
		defaultRTSPTimeoutUS = original
	})
	SetDefaultRTSPReadTimeout(10 * time.Second)

	if !ShouldSwitchRTSPToUDP("tcp", errors.New("Connection timed out"), 0) {
		t.Fatal("expected UDP switch for TCP timeout")
	}
	if ShouldSwitchRTSPToUDP("udp", errors.New("Connection timed out"), 0) {
		t.Fatal("did not expect UDP switch when already on UDP")
	}
	if ShouldSwitchRTSPToUDP("tcp", errors.New("some other error"), 0) {
		t.Fatal("did not expect UDP switch for non-timeout error")
	}
	if ShouldSwitchRTSPToUDP("tcp", nil, 0) {
		t.Fatal("did not expect UDP switch for nil error")
	}
	if !ShouldSwitchRTSPToUDP("tcp", errors.New("End of file"), 9500*time.Millisecond) {
		t.Fatal("expected UDP switch for timeout-like EOF")
	}
	if ShouldSwitchRTSPToUDP("tcp", errors.New("End of file"), 200*time.Millisecond) {
		t.Fatal("did not expect UDP switch for short-idle EOF")
	}
}

func TestSetDefaultRTSPReadTimeout(t *testing.T) {
	original := defaultRTSPTimeoutUS
	t.Cleanup(func() {
		defaultRTSPTimeoutUS = original
	})

	SetDefaultRTSPReadTimeout(15 * time.Second)
	if got := CurrentRTSPReadTimeoutUS(); got != "15000000" {
		t.Fatalf("unexpected timeout after set: got=%q want=%q", got, "15000000")
	}

	SetDefaultRTSPReadTimeout(0)
	if got := CurrentRTSPReadTimeoutUS(); got != "15000000" {
		t.Fatalf("zero timeout must not change value: got=%q", got)
	}
}
