package streamtranscode

import (
	"time"
	"videostream/internal/config"
	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
)

type StreamState = streamstate.StreamState

type Runtime interface {
	StreamUID() string
	RequestInputReconnectHard(reason string)
	ReconnectRequested() bool
}

type Handler interface {
	HandlePacket(pkt *astiav.Packet, s *StreamState, r Runtime)
	Flush(r Runtime)
}

type Deps interface {
	OutputProgressThreshold(sc *config.StreamConfig) time.Duration
	RegisterCodecContext(cc *astiav.CodecContext, streamUID string, streamIdx int, mediaType astiav.MediaType, role string)
	UnregisterCodecContext(cc *astiav.CodecContext)
	FindPreferredEncoder(codecID astiav.CodecID) *astiav.Codec
	PreferredEncoderNames(codecID astiav.CodecID) []string
}
