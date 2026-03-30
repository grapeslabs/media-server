package streamrunner

import "github.com/asticode/go-astiav"

// StreamHandler defines the interface for components that process media packets.
type StreamHandler interface {
	HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner)
	Flush(r *StreamRunner)
}
