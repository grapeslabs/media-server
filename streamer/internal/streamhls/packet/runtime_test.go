package packet

import (
	"sync"
	"videostream/internal/config"
	"videostream/internal/hlswriter"
)

type testRuntime struct {
	running                bool
	segState               *hlswriter.SegmentState
	sc                     *config.StreamConfig
	streams                map[int]*StreamState
	reconnectRequested     bool
	hardReconnectRequested bool
	lastReconnectReason    string
	lastReconnectHard      bool
	mu                     sync.Mutex
}

func (t *testRuntime) IsRunning() bool {
	return t != nil && t.running
}

func (t *testRuntime) SegmentState() *hlswriter.SegmentState {
	if t == nil {
		return nil
	}
	return t.segState
}

func (t *testRuntime) Config() *config.StreamConfig {
	if t == nil {
		return nil
	}
	return t.sc
}

func (t *testRuntime) Streams() map[int]*StreamState {
	if t == nil {
		return nil
	}
	return t.streams
}

func (t *testRuntime) LockHLSWrite() {
	if t == nil {
		return
	}
	t.mu.Lock()
}

func (t *testRuntime) UnlockHLSWrite() {
	if t == nil {
		return
	}
	t.mu.Unlock()
}

func (t *testRuntime) RequestInputReconnect(reason string) {
	if t == nil {
		return
	}
	t.reconnectRequested = true
	t.lastReconnectReason = reason
	t.lastReconnectHard = false
}

func (t *testRuntime) RequestInputReconnectHard(reason string) {
	if t == nil {
		return
	}
	t.hardReconnectRequested = true
	t.reconnectRequested = true
	t.lastReconnectReason = reason
	t.lastReconnectHard = true
}

func (t *testRuntime) ReconnectRequested() bool {
	if t == nil {
		return false
	}
	return t.reconnectRequested || t.hardReconnectRequested
}
