package hls

import (
	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/streamhls"
)

// DiscontinuityHost exposes the minimal surface required to schedule HLS discontinuities.
type DiscontinuityHost interface {
	EnableHLS() bool
	HlsSegmentState() *hlswriter.SegmentState
	StreamConfig() *config.StreamConfig
	LockHLSWrite()
	UnlockHLSWrite()
}

// MarkDiscontinuity schedules a discontinuity on the active HLS segment.
func MarkDiscontinuity(host DiscontinuityHost, waitForKeyframe bool, reason string) {
	if host == nil || !host.EnableHLS() {
		return
	}
	segState := host.HlsSegmentState()
	sc := host.StreamConfig()
	if segState == nil || sc == nil {
		return
	}
	host.LockHLSWrite()
	defer host.UnlockHLSWrite()
	streamhls.ApplyHLSDiscontinuityLocked(segState, sc, waitForKeyframe, reason)
}
