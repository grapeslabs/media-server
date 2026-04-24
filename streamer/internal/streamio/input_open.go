package streamio

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/asticode/go-astiav"
)

const (
	defaultRTSPTransport      = "tcp"
	defaultRTSPTimeoutDefault = 15 * time.Second
	liveInputFFlags           = "+genpts+discardcorrupt"
)

var defaultRTSPTimeoutUS = "15000000"

func CurrentRTSPReadTimeoutUS() string {
	return defaultRTSPTimeoutUS
}

func SetDefaultRTSPReadTimeout(timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	timeoutUS := timeout.Microseconds()
	if timeoutUS <= 0 {
		return
	}
	defaultRTSPTimeoutUS = strconv.FormatInt(timeoutUS, 10)
}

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

	switch inputURLScheme(inputURL) {
	case "rtsp", "rtsps":
		tr := NormalizeRTSPTransport(rtspTransport)
		if tr == "" {
			tr = defaultRTSPTransport
		}
		dict.Set("rtsp_transport", tr, 0)
		dict.Set("timeout", defaultRTSPTimeoutUS, 0)
		dict.Set("fflags", liveInputFFlags, 0)
	case "http", "https":
		// Give FFmpeg more data to detect audio params for long-running HTTP MPEG-TS streams.
		dict.Set("analyzeduration", "10000000", 0) // microseconds
		dict.Set("probesize", "10000000", 0)       // bytes
		dict.Set("fflags", liveInputFFlags, 0)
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

func isEOFReadError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "end of file") ||
		strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "eof")
}

func currentRTSPReadTimeout() time.Duration {
	v := strings.TrimSpace(defaultRTSPTimeoutUS)
	timeoutUS, err := strconv.ParseInt(v, 10, 64)
	if err != nil || timeoutUS <= 0 {
		return defaultRTSPTimeoutDefault
	}
	return time.Duration(timeoutUS) * time.Microsecond
}

func looksLikeTimeoutEOF(idle time.Duration) bool {
	if idle <= 0 {
		return false
	}
	budget := currentRTSPReadTimeout()
	if budget <= 0 {
		return false
	}
	threshold := budget - budget/10
	if threshold <= 0 {
		threshold = budget
	}
	return idle >= threshold
}

func ShouldSwitchRTSPToUDP(activeTransport string, err error, idle time.Duration) bool {
	if NormalizeRTSPTransport(activeTransport) != "tcp" {
		return false
	}
	if isTimeoutReadError(err) {
		return true
	}
	return isEOFReadError(err) && looksLikeTimeoutEOF(idle)
}
