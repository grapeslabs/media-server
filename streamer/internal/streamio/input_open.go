package streamio

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/asticode/go-astiav"
)

const (
	defaultRTSPTransport = "tcp"
	defaultRTSPTimeoutUS = "5000000"
)

func NormalizeRTSPTransport(transport string) string {
	switch strings.ToLower(strings.TrimSpace(transport)) {
	case "tcp":
		return "tcp"
	case "udp":
		return "udp"
	default:
		return ""
	}
}

func inputURLScheme(inputURL string) string {
	u, err := url.Parse(inputURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(u.Scheme))
}

func isRTSPScheme(scheme string) bool {
	return scheme == "rtsp" || scheme == "rtsps"
}

func DefaultRTSPTransportForInput(inputURL string) string {
	if isRTSPScheme(inputURLScheme(inputURL)) {
		return defaultRTSPTransport
	}
	return ""
}

func rtspTransportOrder(preferred string) []string {
	p := NormalizeRTSPTransport(preferred)
	if p == "" {
		p = defaultRTSPTransport
	}
	if p == "udp" {
		return []string{"udp", "tcp"}
	}
	return []string{"tcp", "udp"}
}

func applyInputOpenOptions(dict *astiav.Dictionary, inputURL string, rtspTransport string) {
	if dict == nil {
		return
	}
	dict.Set("fflags", "+genpts+discardcorrupt", 0)
	dict.Set("err_detect", "ignore_err", 0)

	switch inputURLScheme(inputURL) {
	case "rtsp", "rtsps":
		tr := NormalizeRTSPTransport(rtspTransport)
		if tr == "" {
			tr = defaultRTSPTransport
		}
		dict.Set("rtsp_transport", tr, 0)
		dict.Set("timeout", defaultRTSPTimeoutUS, 0)
	case "http", "https":
		// Give FFmpeg more data to detect audio params for long-running HTTP MPEG-TS streams.
		dict.Set("analyzeduration", "10000000", 0) // microseconds
		dict.Set("probesize", "10000000", 0)       // bytes
	}
}

func openInputOnce(inputURL string, rtspTransport string) (*astiav.FormatContext, error) {
	ifc := astiav.AllocFormatContext()
	if ifc == nil {
		return nil, fmt.Errorf("alloc format context failed")
	}

	dict := astiav.NewDictionary()
	if dict == nil {
		ifc.Free()
		return nil, fmt.Errorf("alloc dict failed")
	}
	applyInputOpenOptions(dict, inputURL, rtspTransport)

	if err := ifc.OpenInput(inputURL, nil, dict); err != nil {
		dict.Free()
		ifc.Free()
		return nil, err
	}
	dict.Free()

	if err := ifc.FindStreamInfo(nil); err != nil {
		ifc.CloseInput()
		ifc.Free()
		return nil, fmt.Errorf("find stream info: %w", err)
	}
	return ifc, nil
}

func OpenInputWithFallback(inputURL string, preferredRTSPTransport string) (*astiav.FormatContext, string, error) {
	if !isRTSPScheme(inputURLScheme(inputURL)) {
		ifc, err := openInputOnce(inputURL, "")
		if err != nil {
			return nil, "", err
		}
		return ifc, "", nil
	}

	candidates := rtspTransportOrder(preferredRTSPTransport)
	var lastErr error
	for _, tr := range candidates {
		ifc, err := openInputOnce(inputURL, tr)
		if err == nil {
			return ifc, tr, nil
		}
		lastErr = err
	}
	return nil, "", fmt.Errorf("all RTSP transports failed (%s): %w", strings.Join(candidates, ","), lastErr)
}

func isTimeoutReadError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timed out") ||
		strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "i/o timeout") ||
		strings.Contains(msg, "connection timed out")
}

func ShouldSwitchRTSPToUDP(activeTransport string, err error) bool {
	return NormalizeRTSPTransport(activeTransport) == "tcp" && isTimeoutReadError(err)
}
