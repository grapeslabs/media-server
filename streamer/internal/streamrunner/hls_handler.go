package streamrunner

import (
	runnerhls "videostream/internal/streamrunner/hls"

	"github.com/asticode/go-astiav"
)

// DefaultHandler forwards HLS queueing to the HLS subpackage.
type DefaultHandler struct {
	impl *runnerhls.Handler
}

// HandlePacket sends media packets to the HLS processing queue.
func (h *DefaultHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {
	if h.impl == nil {
		h.impl = &runnerhls.Handler{}
	}
	h.impl.HandlePacket(pkt, s, r)
}

// Flush finalizes the current HLS segment and writes the live playlist.
func (h *DefaultHandler) Flush(r *StreamRunner) {
	if h.impl == nil {
		h.impl = &runnerhls.Handler{}
	}
	h.impl.Flush(r)
}
