package streamrunner

import (
	"fmt"
	"sync"

	"videostream/internal/logging"
	runnerrtsp "videostream/internal/streamrunner/rtsp"

	"github.com/asticode/go-astiav"
)

// RTSPHandler forwards packet handling to the RTSP subpackage.
type RTSPHandler struct {
	IsTranscode bool

	waitingForKeyframe map[string]bool
	mu                 sync.Mutex
}

func (h *RTSPHandler) waitingKey(streamIndex int) string {
	return fmt.Sprintf("%t:%d", h != nil && h.IsTranscode, streamIndex)
}

// HandlePacket queues media packets for asynchronous RTSP proxy output.
func (h *RTSPHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {
	if h == nil || pkt == nil || s == nil || r == nil {
		return
	}

	streamIndex := pkt.StreamIndex()
	if s.InputStream != nil {
		streamIndex = s.InputStream.Index()
	}
	isVideo := s.CachedMediaType == astiav.MediaTypeVideo

	h.mu.Lock()
	if h.waitingForKeyframe == nil {
		h.waitingForKeyframe = make(map[string]bool)
	}
	waiting := h.waitingForKeyframe[h.waitingKey(streamIndex)]
	h.mu.Unlock()

	if waiting && isVideo && !isIndependentBoundaryVideoPacket(pkt, s.EffectiveCodecID()) {
		return
	}

	clone := astiav.AllocPacket()
	if clone == nil {
		logging.Warn("RTSP: alloc clone failed - dropping packet")
		return
	}
	if err := clone.Ref(pkt); err != nil {
		clone.Unref()
		clone.Free()
		logging.Warnf("RTSP: clone Ref failed: %v - dropping packet", err)
		return
	}
	clone.SetStreamIndex(streamIndex)

	snapshot := cloneStreamStateSnapshot(s)
	if snapshot == nil {
		clone.Unref()
		clone.Free()
		return
	}

	if r.EnqueueRTSP(runnerrtsp.PacketWithGen{
		Pkt:         clone,
		Gen:         r.GenerationValue(),
		S:           snapshot,
		IsTranscode: h.IsTranscode,
	}) {
		if waiting && isVideo {
			h.mu.Lock()
			h.waitingForKeyframe[h.waitingKey(streamIndex)] = false
			h.mu.Unlock()
			logging.Infof("RTSP: recovery - keyframe found, resuming async proxy output (uid:%s idx:%d transcode:%t)",
				r.StreamUID(), streamIndex, h.IsTranscode)
		}
		return
	}

	clone.Unref()
	clone.Free()

	if isVideo {
		h.mu.Lock()
		if !h.waitingForKeyframe[h.waitingKey(streamIndex)] {
			h.waitingForKeyframe[h.waitingKey(streamIndex)] = true
			logging.Warnf("RTSP: queue full - entering keyframe recovery mode (uid:%s idx:%d transcode:%t)",
				r.StreamUID(), streamIndex, h.IsTranscode)
		}
		h.mu.Unlock()
	}
}

// Flush finalizes handler state (no-op for RTSP).
func (h *RTSPHandler) Flush(r *StreamRunner) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.waitingForKeyframe = nil
	h.mu.Unlock()
}
