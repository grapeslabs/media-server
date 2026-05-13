package streamio

import (
	"errors"
	"testing"
	"time"

	"github.com/asticode/go-astiav"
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

func TestApplyInputOpenOptionsRTSPSetsFFlags(t *testing.T) {
	dict := astiav.NewDictionary()
	if dict == nil {
		t.Fatal("dictionary must be allocated")
	}
	t.Cleanup(dict.Free)

	applyInputOpenOptions(dict, "rtsp://example.local:554/live", "")

	rtspTransport := dict.Get("rtsp_transport", nil, 0)
	if rtspTransport == nil || rtspTransport.Value() != "tcp" {
		t.Fatalf("rtsp_transport = %v, want tcp", rtspTransport)
	}
	timeout := dict.Get("timeout", nil, 0)
	if timeout == nil || timeout.Value() != CurrentRTSPReadTimeoutUS() {
		t.Fatalf("timeout = %v, want %q", timeout, CurrentRTSPReadTimeoutUS())
	}
	fflags := dict.Get("fflags", nil, 0)
	if fflags == nil || fflags.Value() != liveInputFFlags {
		t.Fatalf("fflags = %v, want %q", fflags, liveInputFFlags)
	}
}

func TestApplyInputOpenOptionsHTTPSetsProbeAndFFlags(t *testing.T) {
	dict := astiav.NewDictionary()
	if dict == nil {
		t.Fatal("dictionary must be allocated")
	}
	t.Cleanup(dict.Free)

	applyInputOpenOptions(dict, "http://example.local/live.ts", "")

	analyze := dict.Get("analyzeduration", nil, 0)
	if analyze == nil || analyze.Value() != "10000000" {
		t.Fatalf("analyzeduration = %v, want 10000000", analyze)
	}
	probe := dict.Get("probesize", nil, 0)
	if probe == nil || probe.Value() != "10000000" {
		t.Fatalf("probesize = %v, want 10000000", probe)
	}
	fflags := dict.Get("fflags", nil, 0)
	if fflags == nil || fflags.Value() != liveInputFFlags {
		t.Fatalf("fflags = %v, want %q", fflags, liveInputFFlags)
	}
	for key, want := range map[string]string{
		"reconnect":                  "1",
		"reconnect_at_eof":           "1",
		"reconnect_on_network_error": "1",
		"reconnect_on_http_error":    "4xx,5xx",
		"reconnect_streamed":         "1",
		"reconnect_delay_max":        httpReconnectDelayMax,
		"reconnect_delay_total_max":  httpReconnectDelayTotal,
	} {
		entry := dict.Get(key, nil, 0)
		if entry == nil || entry.Value() != want {
			t.Fatalf("%s = %v, want %q", key, entry, want)
		}
	}
}

func TestApplyInputOpenOptionsSkipsLiveFlagsForFileInput(t *testing.T) {
	dict := astiav.NewDictionary()
	if dict == nil {
		t.Fatal("dictionary must be allocated")
	}
	t.Cleanup(dict.Free)

	applyInputOpenOptions(dict, "file:///tmp/sample.ts", "")

	if entry := dict.Get("fflags", nil, 0); entry != nil {
		t.Fatalf("fflags must stay unset for file input, got %q", entry.Value())
	}
	if entry := dict.Get("timeout", nil, 0); entry != nil {
		t.Fatalf("timeout must stay unset for file input, got %q", entry.Value())
	}
}

func TestInputOpenStatsStreamSummary(t *testing.T) {
	stats := InputOpenStats{
		Streams: []InputOpenStreamInfo{
			{Index: 0, MediaType: astiav.MediaTypeVideo, CodecID: astiav.CodecIDH264},
			{Index: 1, MediaType: astiav.MediaTypeAudio, CodecID: astiav.CodecIDAac},
		},
	}

	got := stats.StreamSummary()
	if got != "0:video/h264,1:audio/aac" {
		t.Fatalf("StreamSummary() = %q", got)
	}
}
