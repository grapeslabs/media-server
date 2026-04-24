package hls

import (
	"sync"
	"videostream/internal/config"
	"videostream/internal/logging"

	"videostream/internal/hlswriter"
	"videostream/internal/streamstate"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
)

// HandlerHost exposes the minimal surface needed to enqueue HLS packets.
type HandlerHost interface {
	EnableHLS() bool
	StreamUID() string
	GenerationValue() int64
	EnqueueHLS(pg streamstate.PacketWithGen) bool
}

// FlushHost exposes the minimal surface needed to flush HLS output.
type FlushHost interface {
	EnableHLS() bool
	HlsSegmentState() *hlswriter.SegmentState
	StreamConfig() *config.StreamConfig
	LockHLSWrite()
	UnlockHLSWrite()
}

// Handler routes packets into the HLS writer queue.
type Handler struct {
	waitingForKeyframe map[int]bool
	mu                 sync.Mutex
}

// HandlePacket sends media packets to the HLS processing queue.
func (h *Handler) HandlePacket(pkt *astiav.Packet, s *streamstate.StreamState, host HandlerHost) {
	if host == nil || s == nil || pkt == nil {
		return
	}
	if !host.EnableHLS() {
		return
	}

	streamIdx := pkt.StreamIndex()
	isVideo := s.CachedMediaType == astiav.MediaTypeVideo

	h.mu.Lock()
	if h.waitingForKeyframe == nil {
		h.waitingForKeyframe = make(map[int]bool)
	}
	waiting := h.waitingForKeyframe[streamIdx]
	h.mu.Unlock()

	if waiting && isVideo {
		isKey := false
		if len(pkt.Data()) > 0 {
			codecID := s.EffectiveCodecID()
			if codecID == astiav.CodecIDH264 || codecID == astiav.CodecIDHevc {
				isKey = utils.IsIndependentKeyframeAnnexB(pkt.Data(), codecID)
			} else if utils.IsKeyframeAnnexB(pkt.Data(), codecID) {
				isKey = true
			}
		} else if pkt.Flags().Has(astiav.PacketFlagKey) {
			isKey = true
		}

		if !isKey {
			return // Drop silent
		}
	}

	clone := astiav.AllocPacket()
	if clone == nil {
		logging.Warn("HLS: alloc clone failed - skipping write")
		return
	}

	if err := clone.Ref(pkt); err != nil {
		clone.Unref()
		clone.Free()
		logging.Warnf("HLS: clone Ref failed: %v - skipping write", err)
		return
	}

	stateCopy := *s
	pg := streamstate.PacketWithGen{
		Pkt: clone,
		Gen: host.GenerationValue(),
		S:   &stateCopy,
	}

	if host.EnqueueHLS(pg) {
		if waiting && isVideo {
			h.mu.Lock()
			h.waitingForKeyframe[streamIdx] = false
			h.mu.Unlock()
			logging.Infof("HLS: recovery - keyframe found, resuming (uid:%s idx:%d)", host.StreamUID(), streamIdx)
		}
		return
	}

	clone.Unref()
	clone.Free()

	if isVideo {
		h.mu.Lock()
		if !h.waitingForKeyframe[streamIdx] {
			h.waitingForKeyframe[streamIdx] = true
			logging.Warnf("HLS: queue full - entering recovery mode (uid:%s idx:%d)", host.StreamUID(), streamIdx)
		}
		h.mu.Unlock()
	}
}

// Flush finalizes the current HLS segment and writes the live playlist.
func (h *Handler) Flush(host FlushHost) {
	if host == nil || !host.EnableHLS() {
		return
	}
	host.LockHLSWrite()
	defer host.UnlockHLSWrite()

	segState := host.HlsSegmentState()
	if segState == nil || segState.Ctx == nil {
		return
	}
	sc := host.StreamConfig()
	hlswriter.CloseCurrentSegment(segState, sc, 0)
	hlswriter.WriteLivePlaylist(segState, sc)
}
