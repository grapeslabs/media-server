package streamrunner

import (
	"github.com/asticode/go-astiav"
)

// CompositeHandler groups multiple StreamHandlers to process packets sequentially.
type CompositeHandler struct {
	handlers []StreamHandler
}

// NewCompositeHandler creates a new handler that delegates to a list of sub-handlers.
func NewCompositeHandler(h []StreamHandler) *CompositeHandler {
	if h == nil {
		h = []StreamHandler{}
	}
	return &CompositeHandler{handlers: append([]StreamHandler{}, h...)}
}

// HandlePacket passes the packet to all registered sub-handlers.
func (c *CompositeHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {
	for _, hh := range c.handlers {
		func(h StreamHandler) {
			defer func() { _ = recover() }()
			h.HandlePacket(pkt, s, r)
		}(hh)
	}
}

// Flush calls Flush on all registered sub-handlers.
func (c *CompositeHandler) Flush(r *StreamRunner) {
	for _, hh := range c.handlers {
		func(h StreamHandler) {
			defer func() { _ = recover() }()
			h.Flush(r)
		}(hh)
	}
}
