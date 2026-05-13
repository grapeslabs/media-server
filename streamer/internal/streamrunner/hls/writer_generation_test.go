package hls

import (
	"sync"
	"testing"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
)

type writerGenerationHost struct {
	queue      chan streamstate.PacketWithGen
	stop       chan struct{}
	generation int64

	switchGenerationOnLock bool
	nextGeneration         int64
	closeStopOnUnlock      bool
	closeStopOnce          sync.Once

	segState        *hlswriter.SegmentState
	ensureCalls     int
	lockCalls       int
	unlockCalls     int
	reconnectReason string
}

func (h *writerGenerationHost) IsRunning() bool { return true }
func (h *writerGenerationHost) HlsSegmentState() *hlswriter.SegmentState {
	return h.segState
}
func (h *writerGenerationHost) StreamConfig() *config.StreamConfig {
	return &config.StreamConfig{StreamUID: "uid_writer_generation"}
}
func (h *writerGenerationHost) StreamStates() map[int]*streamstate.StreamState { return nil }
func (h *writerGenerationHost) LockHLSWrite() {
	h.lockCalls++
	if h.switchGenerationOnLock {
		h.generation = h.nextGeneration
	}
}
func (h *writerGenerationHost) UnlockHLSWrite() {
	h.unlockCalls++
	if h.closeStopOnUnlock {
		h.closeStopOnce.Do(func() {
			close(h.stop)
		})
	}
}
func (h *writerGenerationHost) RequestInputReconnect(reason string) {
	h.reconnectReason = reason
}
func (h *writerGenerationHost) RequestInputReconnectHard(reason string) {
	h.reconnectReason = reason
}
func (h *writerGenerationHost) ReconnectRequested() bool { return false }
func (h *writerGenerationHost) HLSStopChan() <-chan struct{} {
	return h.stop
}
func (h *writerGenerationHost) HLSQueue() <-chan streamstate.PacketWithGen {
	return h.queue
}
func (h *writerGenerationHost) GenerationValue() int64 { return h.generation }
func (h *writerGenerationHost) LookupStreamState(idx int) *streamstate.StreamState {
	return nil
}
func (h *writerGenerationHost) EnsureSegmentState() *hlswriter.SegmentState {
	h.ensureCalls++
	if h.segState == nil {
		h.segState = &hlswriter.SegmentState{}
	}
	return h.segState
}
func (h *writerGenerationHost) UpdateWriterProgressNs(ns int64) {}

func TestRunWriterDropsStalePacketAfterLockGenerationRecheck(t *testing.T) {
	queue := make(chan streamstate.PacketWithGen, 1)
	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	pkt.SetStreamIndex(0)

	queue <- streamstate.PacketWithGen{
		Pkt: pkt,
		Gen: 1,
		S:   &streamstate.StreamState{},
	}

	host := &writerGenerationHost{
		queue:                  queue,
		stop:                   make(chan struct{}),
		generation:             1,
		switchGenerationOnLock: true,
		nextGeneration:         2,
		closeStopOnUnlock:      true,
	}

	RunWriter(host)

	if host.lockCalls == 0 || host.unlockCalls == 0 {
		t.Fatalf("writer must acquire/release lock before stale drop (lock=%d unlock=%d)", host.lockCalls, host.unlockCalls)
	}
	if host.ensureCalls != 0 {
		t.Fatalf("stale packet must be dropped before EnsureSegmentState, got ensureCalls=%d", host.ensureCalls)
	}
	if host.reconnectReason != "" {
		t.Fatalf("stale packet must not trigger reconnect request, got %q", host.reconnectReason)
	}
}
