package streamrunner

import (
	"sync/atomic"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/streamstate"
)

// IsRunning reports whether the runner is in the running state.
func (r *StreamRunner) IsRunning() bool {
	if r == nil {
		return false
	}
	return atomic.LoadInt32(&r.State) == StateRunning
}

// HlsSegmentState exposes the current segment state for HLS helpers.
func (r *StreamRunner) HlsSegmentState() *hlswriter.SegmentState {
	if r == nil {
		return nil
	}
	return r.SegState
}

// StreamConfig exposes the active stream config.
func (r *StreamRunner) StreamConfig() *config.StreamConfig {
	if r == nil {
		return nil
	}
	return r.SC
}

// EnableHLS reports whether HLS output is enabled.
func (r *StreamRunner) EnableHLS() bool {
	return r != nil && r.SC != nil && r.SC.EnableHLS
}

// StreamStates exposes the track map for HLS helpers.
func (r *StreamRunner) StreamStates() map[int]*StreamState {
	if r == nil {
		return nil
	}
	r.StreamsMu.RLock()
	defer r.StreamsMu.RUnlock()
	if len(r.Streams) == 0 {
		return nil
	}
	snapshot := make(map[int]*StreamState, len(r.Streams))
	for idx, state := range r.Streams {
		snapshot[idx] = cloneStreamStateSnapshot(state)
	}
	return snapshot
}

func cloneStreamStateSnapshot(s *StreamState) *StreamState {
	if s == nil {
		return nil
	}
	copyState := *s
	if len(s.TranscodeExtraData) > 0 {
		copyState.TranscodeExtraData = append([]byte(nil), s.TranscodeExtraData...)
	}
	if len(s.PendingVideoAUData) > 0 {
		copyState.PendingVideoAUData = append([]byte(nil), s.PendingVideoAUData...)
	}
	if len(s.LastVideoParamSetPrefix) > 0 {
		copyState.LastVideoParamSetPrefix = append([]byte(nil), s.LastVideoParamSetPrefix...)
	}
	if len(s.InitNALUs) > 0 {
		copyState.InitNALUs = make([][]byte, len(s.InitNALUs))
		for i := range s.InitNALUs {
			if len(s.InitNALUs[i]) == 0 {
				continue
			}
			copyState.InitNALUs[i] = append([]byte(nil), s.InitNALUs[i]...)
		}
	}
	return &copyState
}

// LookupStreamState returns the stream state for a given index.
func (r *StreamRunner) LookupStreamState(idx int) *streamstate.StreamState {
	if r == nil {
		return nil
	}
	r.StreamsMu.RLock()
	s := r.Streams[idx]
	r.StreamsMu.RUnlock()
	return s
}

// HLSQueue returns the HLS packet queue.
func (r *StreamRunner) HLSQueue() <-chan streamstate.PacketWithGen {
	if r == nil {
		return nil
	}
	return r.HLSChan
}

// EnqueueHLS attempts to enqueue a packet into the HLS queue.
func (r *StreamRunner) EnqueueHLS(pg streamstate.PacketWithGen) bool {
	if r == nil || r.HLSChan == nil {
		return false
	}
	select {
	case r.HLSChan <- pg:
		return true
	default:
		return false
	}
}

// LockHLSWrite serializes HLS writer access.
func (r *StreamRunner) LockHLSWrite() {
	if r == nil {
		return
	}
	r.HLSWriteMu.Lock()
}

// UnlockHLSWrite releases the HLS writer lock.
func (r *StreamRunner) UnlockHLSWrite() {
	if r == nil {
		return
	}
	r.HLSWriteMu.Unlock()
}

// TryLockHLSWrite attempts to lock the HLS writer without blocking.
func (r *StreamRunner) TryLockHLSWrite() bool {
	if r == nil {
		return false
	}
	return r.HLSWriteMu.TryLock()
}

// WriterProgressNs exposes the last writer progress timestamp.
func (r *StreamRunner) WriterProgressNs() int64 {
	if r == nil {
		return 0
	}
	return r.HLSWriterProgressNs.Load()
}

// UpdateWriterProgressNs updates the last writer progress timestamp.
func (r *StreamRunner) UpdateWriterProgressNs(ns int64) {
	if r == nil {
		return
	}
	r.HLSWriterProgressNs.Store(ns)
}

// DoneChan returns the completion channel for the runner.
func (r *StreamRunner) DoneChan() <-chan struct{} {
	if r == nil {
		return nil
	}
	return r.Done
}

// HLSStopChan returns the channel used to stop HLS processing.
func (r *StreamRunner) HLSStopChan() <-chan struct{} {
	if r == nil {
		return nil
	}
	return r.HLSStop
}

// GenerationValue exposes the current stream generation.
func (r *StreamRunner) GenerationValue() int64 {
	if r == nil {
		return 0
	}
	return r.Generation.Load()
}

// EnsureSegmentState returns the segment state, creating it if needed.
func (r *StreamRunner) EnsureSegmentState() *hlswriter.SegmentState {
	if r == nil {
		return nil
	}
	if r.SegState == nil {
		r.SegState = &hlswriter.SegmentState{}
	}
	return r.SegState
}

// ReconnectRequested reports whether a reconnect is already pending.
func (r *StreamRunner) ReconnectRequested() bool {
	if r == nil {
		return false
	}
	if r.ReconnectReq.Load() == 1 || r.HardReconnectReq.Load() == 1 {
		return true
	}
	return atomic.LoadInt32(&r.State) == StateReconnecting
}

// HLSQueueStats returns the current HLS queue usage.
func (r *StreamRunner) HLSQueueStats() (used int, capacity int) {
	if r == nil || r.HLSChan == nil {
		return 0, 0
	}
	return len(r.HLSChan), cap(r.HLSChan)
}

// TranscodeWorkerStats returns aggregate stats for transcode workers.
func (r *StreamRunner) TranscodeWorkerStats() (workers int, queueUsed int, queueCap int) {
	if r == nil {
		return 0, 0, 0
	}
	r.HandlerMu.Lock()
	handlers := append([]StreamHandler(nil), r.Handlers...)
	r.HandlerMu.Unlock()
	return CountTranscodeWorkers(handlers)
}
