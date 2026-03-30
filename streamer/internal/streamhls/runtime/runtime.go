package runtime

import (
	"videostream/internal/config"
	"videostream/internal/hlswriter"
)

// Runtime exposes the minimal runner surface required by the HLS packet pipeline.
type Runtime interface {
	IsRunning() bool
	SegmentState() *hlswriter.SegmentState
	Config() *config.StreamConfig
	Streams() map[int]*StreamState
	LockHLSWrite()
	UnlockHLSWrite()
	RequestInputReconnect(reason string)
	RequestInputReconnectHard(reason string)
	ReconnectRequested() bool
}
