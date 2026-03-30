package hls

import (
	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/streamstate"
)

// RuntimeHost exposes the StreamRunner surface needed to satisfy streamhls.Runtime.
type RuntimeHost interface {
	IsRunning() bool
	HlsSegmentState() *hlswriter.SegmentState
	StreamConfig() *config.StreamConfig
	StreamStates() map[int]*streamstate.StreamState
	LockHLSWrite()
	UnlockHLSWrite()
	RequestInputReconnect(reason string)
	RequestInputReconnectHard(reason string)
	ReconnectRequested() bool
}

// Runtime adapts a RuntimeHost to the streamhls.Runtime interface.
type Runtime struct {
	host RuntimeHost
}

// NewRuntime builds a streamhls.Runtime adapter for packet writes.
func NewRuntime(host RuntimeHost) Runtime {
	return Runtime{host: host}
}

func (h Runtime) IsRunning() bool {
	if h.host == nil {
		return false
	}
	return h.host.IsRunning()
}

func (h Runtime) SegmentState() *hlswriter.SegmentState {
	if h.host == nil {
		return nil
	}
	return h.host.HlsSegmentState()
}

func (h Runtime) Config() *config.StreamConfig {
	if h.host == nil {
		return nil
	}
	return h.host.StreamConfig()
}

func (h Runtime) Streams() map[int]*streamstate.StreamState {
	if h.host == nil {
		return nil
	}
	return h.host.StreamStates()
}

func (h Runtime) LockHLSWrite() {
	if h.host == nil {
		return
	}
	h.host.LockHLSWrite()
}

func (h Runtime) UnlockHLSWrite() {
	if h.host == nil {
		return
	}
	h.host.UnlockHLSWrite()
}

func (h Runtime) RequestInputReconnect(reason string) {
	if h.host == nil {
		return
	}
	h.host.RequestInputReconnect(reason)
}

func (h Runtime) RequestInputReconnectHard(reason string) {
	if h.host == nil {
		return
	}
	h.host.RequestInputReconnectHard(reason)
}

func (h Runtime) ReconnectRequested() bool {
	if h.host == nil {
		return false
	}
	return h.host.ReconnectRequested()
}
