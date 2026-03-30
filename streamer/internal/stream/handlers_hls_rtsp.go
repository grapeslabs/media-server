package stream

import (
	"sync"
	"videostream/internal/logging"

	"videostream/internal/hls"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
)

// DefaultHandler handles standard packet routing to the HLS writer.
type DefaultHandler struct {
	waitingForKeyframe map[int]bool
	mu                 sync.Mutex
}

// HandlePacket sends media packets to the HLS processing queue.
func (h *DefaultHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {
	if r == nil || r.SC == nil {
		return
	}

	if r.SC.EnableHLS {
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
				if utils.IsKeyframeAnnexB(pkt.Data(), s.EffectiveCodecID()) {
					isKey = true
				} else if pkt.Flags().Has(astiav.PacketFlagKey) {
					isKey = true
				}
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
		pg := PacketWithGen{
			Pkt: clone,
			Gen: r.Generation.Load(),
			S:   &stateCopy,
		}

		select {
		case r.HLSChan <- pg:
			if waiting && isVideo {
				h.mu.Lock()
				h.waitingForKeyframe[streamIdx] = false
				h.mu.Unlock()
				logging.Infof("HLS: recovery - keyframe found, resuming (uid:%s idx:%d)", r.SC.StreamUID, streamIdx)
			}
		default:
			clone.Unref()
			clone.Free()

			if isVideo {
				h.mu.Lock()
				if !h.waitingForKeyframe[streamIdx] {
					h.waitingForKeyframe[streamIdx] = true
					logging.Warnf("HLS: queue full - entering recovery mode (uid:%s idx:%d)", r.SC.StreamUID, streamIdx)
				}
				h.mu.Unlock()
			}
		}
	}
}

// Flush finalizes the current HLS segment and writes the live playlist.
func (h *DefaultHandler) Flush(r *StreamRunner) {
	if r == nil {
		return
	}
	r.HLSWriteMu.Lock()
	if r.SC.EnableHLS && r.SegState != nil && r.SegState.Ctx != nil {
		hls.CloseCurrentSegment(r.SegState, r.SC, 0)
		hls.WriteLivePlaylist(r.SegState, r.SC)
	}
	r.HLSWriteMu.Unlock()
}
