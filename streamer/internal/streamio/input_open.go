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
	httpReconnectDelayMax     = "2"
	httpReconnectDelayTotal   = "30"
)

type InputOpenStreamInfo struct {
	Index     int
	MediaType astiav.MediaType
	CodecID   astiav.CodecID
}

type InputOpenStats struct {
	OpenDuration       time.Duration
	StreamInfoDuration time.Duration
	TotalDuration      time.Duration
	Streams            []InputOpenStreamInfo
}

func (s InputOpenStats) StreamSummary() string {
	if len(s.Streams) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(s.Streams))
	for _, stream := range s.Streams {
		parts = append(parts, fmt.Sprintf("%d:%s/%v", stream.Index, inputOpenMediaTypeLabel(stream.MediaType), stream.CodecID))
	}
	return strings.Join(parts, ",")
}

func inputOpenMediaTypeLabel(mt astiav.MediaType) string {
	switch mt {
	case astiav.MediaTypeVideo:
		return "video"
	case astiav.MediaTypeAudio:
		return "audio"
	default:
		return "other"
	}
}

func snapshotInputOpenStreams(ifc *astiav.FormatContext) []InputOpenStreamInfo {
	if ifc == nil {
		return nil
	}
	streams := ifc.Streams()
	if len(streams) == 0 {
		return nil
	}
	out := make([]InputOpenStreamInfo, 0, len(streams))
	for _, is := range streams {
		if is == nil || is.CodecParameters() == nil {
			continue
		}
		out = append(out, InputOpenStreamInfo{
			Index:     is.Index(),
			MediaType: is.CodecParameters().MediaType(),
			CodecID:   is.CodecParameters().CodecID(),
		})
	}
	return out
}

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
		dict.Set("reconnect", "1", 0)
		dict.Set("reconnect_at_eof", "1", 0)
		dict.Set("reconnect_on_network_error", "1", 0)
		dict.Set("reconnect_on_http_error", "4xx,5xx", 0)
		dict.Set("reconnect_streamed", "1", 0)
		dict.Set("reconnect_delay_max", httpReconnectDelayMax, 0)
		dict.Set("reconnect_delay_total_max", httpReconnectDelayTotal, 0)
	}
}

func openInputOnce(inputURL string, rtspTransport string) (*astiav.FormatContext, InputOpenStats, error) {
	var stats InputOpenStats
	startedAt := time.Now()
	ifc := astiav.AllocFormatContext()
	if ifc == nil {
		return nil, stats, fmt.Errorf("alloc format context failed")
	}

	dict := astiav.NewDictionary()
	if dict == nil {
		ifc.Free()
		return nil, stats, fmt.Errorf("alloc dict failed")
	}
	applyInputOpenOptions(dict, inputURL, rtspTransport)

	if err := ifc.OpenInput(inputURL, nil, dict); err != nil {
		dict.Free()
		ifc.Free()
		stats.OpenDuration = time.Since(startedAt)
		stats.TotalDuration = stats.OpenDuration
		return nil, stats, err
	}
	dict.Free()
	openedAt := time.Now()
	stats.OpenDuration = openedAt.Sub(startedAt)

	streamInfoStartedAt := time.Now()
	if err := ifc.FindStreamInfo(nil); err != nil {
		ifc.CloseInput()
		ifc.Free()
		stats.StreamInfoDuration = time.Since(streamInfoStartedAt)
		stats.TotalDuration = time.Since(startedAt)
		return nil, stats, fmt.Errorf("find stream info: %w", err)
	}
	stats.StreamInfoDuration = time.Since(streamInfoStartedAt)
	stats.TotalDuration = time.Since(startedAt)
	stats.Streams = snapshotInputOpenStreams(ifc)
	return ifc, stats, nil
}

func OpenInputWithFallback(inputURL string, preferredRTSPTransport string) (*astiav.FormatContext, string, InputOpenStats, error) {
	if !isRTSPScheme(inputURLScheme(inputURL)) {
		ifc, stats, err := openInputOnce(inputURL, "")
		if err != nil {
			return nil, "", stats, err
		}
		return ifc, "", stats, nil
	}

	candidates := rtspTransportOrder(preferredRTSPTransport)
	var lastErr error
	var lastStats InputOpenStats
	for _, tr := range candidates {
		ifc, stats, err := openInputOnce(inputURL, tr)
		if err == nil {
			return ifc, tr, stats, nil
		}
		lastStats = stats
		lastErr = err
	}
	return nil, "", lastStats, fmt.Errorf("all RTSP transports failed (%s): %w", strings.Join(candidates, ","), lastErr)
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
