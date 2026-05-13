package streamhls

import (
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/streamhls/packet"
	"videostream/internal/streamhls/runtime"

	"github.com/asticode/go-astiav"
)

// StreamState aliases the shared runtime state for stream tracks.
type StreamState = runtime.StreamState

// Runtime exposes the minimal runner surface required by the HLS packet pipeline.
type Runtime = runtime.Runtime

// WritePacket forwards to the packet pipeline implementation.
func WritePacket(pkt *astiav.Packet, s *StreamState, r Runtime) error {
	return packet.WritePacket(pkt, s, r)
}

// WritePacketLocked forwards to the packet pipeline implementation and assumes
// the caller already holds the runtime HLS write lock.
func WritePacketLocked(pkt *astiav.Packet, s *StreamState, r Runtime) error {
	return packet.WritePacketLocked(pkt, s, r)
}

// ApplyHLSDiscontinuityLocked forwards to the runtime discontinuity handler.
func ApplyHLSDiscontinuityLocked(segState *hlswriter.SegmentState, sc *config.StreamConfig, waitForKeyframe bool, reason string) {
	runtime.ApplyHLSDiscontinuityLocked(segState, sc, waitForKeyframe, reason)
}

// RefreshStreamStateFromInput forwards to the runtime stream refresh helper.
func RefreshStreamStateFromInput(s *StreamState, nowOpt ...time.Time) (bool, bool, astiav.MediaType, astiav.CodecID, astiav.MediaType, astiav.CodecID) {
	return runtime.RefreshStreamStateFromInput(s, nowOpt...)
}

// MarkAudioCodecSwitchTransition forwards to the packet transition tracker.
func MarkAudioCodecSwitchTransition(segState *hlswriter.SegmentState, streamIdx int, fromCodec, toCodec astiav.CodecID, nowOpt ...time.Time) bool {
	return packet.MarkAudioCodecSwitchTransition(segState, streamIdx, fromCodec, toCodec, nowOpt...)
}

// HasVideoInStreams reports whether any video streams exist in the map.
func HasVideoInStreams(streams map[int]*StreamState) bool {
	return packet.HasVideoInStreams(streams)
}
