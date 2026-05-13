package packet

import (
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/streamhls/runtime"

	"github.com/asticode/go-astiav"
)

// StreamState aliases the shared runtime state for stream tracks.
type StreamState = runtime.StreamState

// Runtime exposes the minimal runner surface required by the HLS packet pipeline.
type Runtime = runtime.Runtime

func resetStreamRuntimeState(s *StreamState) {
	runtime.ResetStreamRuntimeState(s)
}

// ApplyHLSDiscontinuityLocked proxies to the runtime discontinuity handler.
func ApplyHLSDiscontinuityLocked(segState *hlswriter.SegmentState, sc *config.StreamConfig, waitForKeyframe bool, reason string) {
	runtime.ApplyHLSDiscontinuityLocked(segState, sc, waitForKeyframe, reason)
}

// RefreshStreamStateFromInput proxies to the runtime stream refresh helper.
func RefreshStreamStateFromInput(s *StreamState, nowOpt ...time.Time) (bool, bool, astiav.MediaType, astiav.CodecID, astiav.MediaType, astiav.CodecID) {
	return runtime.RefreshStreamStateFromInput(s, nowOpt...)
}
