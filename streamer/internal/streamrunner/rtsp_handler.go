package streamrunner

import (
	runnerrtsp "videostream/internal/streamrunner/rtsp"

	"github.com/asticode/go-astiav"
)

// RTSPHandler forwards packet handling to the RTSP subpackage.
type RTSPHandler struct {
	IsTranscode bool
}

// HandlePacket encodes and sends media packets to RTSP clients.
func (h *RTSPHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {
	handler := runnerrtsp.Handler{IsTranscode: h != nil && h.IsTranscode}
	handler.HandlePacket(pkt, s, r)
}

// Flush finalizes handler state (no-op for RTSP).
func (h *RTSPHandler) Flush(r *StreamRunner) {
	handler := runnerrtsp.Handler{IsTranscode: h != nil && h.IsTranscode}
	handler.Flush(r)
}
