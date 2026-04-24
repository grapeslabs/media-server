package rtsp

import (
	"fmt"

	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
)

type PacketWithGen struct {
	Pkt         *astiav.Packet
	Gen         int64
	S           *streamstate.StreamState
	IsTranscode bool
}

// WriterHost exposes the StreamRunner surface required by the async RTSP writer.
type WriterHost interface {
	Runtime
	RTSPStopChan() <-chan struct{}
	RTSPQueue() <-chan PacketWithGen
	GenerationValue() int64
}

// RunWriter handles asynchronous RTSP packet proxying.
func RunWriter(host WriterHost) {
	if host == nil {
		return
	}

	queue := host.RTSPQueue()
	if queue == nil {
		return
	}

	defer func() {
		for {
			select {
			case pg, ok := <-queue:
				if !ok {
					return
				}
				if pg.Pkt != nil {
					pg.Pkt.Unref()
					pg.Pkt.Free()
				}
			default:
				return
			}
		}
	}()

	states := make(map[string]*streamstate.StreamState)
	currentGeneration := int64(-1)

	for {
		select {
		case <-host.RTSPStopChan():
			return
		case pg, ok := <-queue:
			if !ok {
				return
			}
			if pg.Pkt == nil {
				continue
			}
			if pg.Gen != host.GenerationValue() {
				pg.Pkt.Unref()
				pg.Pkt.Free()
				continue
			}

			if pg.Gen != currentGeneration {
				clear(states)
				currentGeneration = pg.Gen
			}

			state := buildWriterStreamState(states, pg)
			if state != nil {
				handler := Handler{IsTranscode: pg.IsTranscode}
				handler.HandlePacket(pg.Pkt, state, host)
			}

			pg.Pkt.Unref()
			pg.Pkt.Free()
		}
	}
}

func buildWriterStreamState(states map[string]*streamstate.StreamState, pg PacketWithGen) *streamstate.StreamState {
	if pg.S == nil {
		return nil
	}
	state := cloneWriterStreamState(pg.S)
	if state == nil {
		return nil
	}

	key := writerStreamStateKey(pg)
	if prev := states[key]; prev != nil {
		applyPersistentWriterState(state, prev)
	}
	states[key] = state
	return state
}

func writerStreamStateKey(pg PacketWithGen) string {
	idx := 0
	if pg.S != nil && pg.S.InputStream != nil {
		idx = pg.S.InputStream.Index()
	} else if pg.Pkt != nil {
		idx = pg.Pkt.StreamIndex()
	}
	if pg.IsTranscode {
		return fmt.Sprintf("transcode:%d", idx)
	}
	return fmt.Sprintf("primary:%d", idx)
}

func cloneWriterStreamState(src *streamstate.StreamState) *streamstate.StreamState {
	if src == nil {
		return nil
	}
	dst := *src
	if len(src.TranscodeExtraData) > 0 {
		dst.TranscodeExtraData = append([]byte(nil), src.TranscodeExtraData...)
	}
	if len(src.PendingVideoAUData) > 0 {
		dst.PendingVideoAUData = append([]byte(nil), src.PendingVideoAUData...)
	}
	if len(src.LastVideoParamSetPrefix) > 0 {
		dst.LastVideoParamSetPrefix = append([]byte(nil), src.LastVideoParamSetPrefix...)
	}
	if len(src.InitNALUs) > 0 {
		dst.InitNALUs = cloneWriterNALUs(src.InitNALUs)
	}
	return &dst
}

func applyPersistentWriterState(dst *streamstate.StreamState, prev *streamstate.StreamState) {
	if dst == nil || prev == nil {
		return
	}
	dst.InitNALUs = cloneWriterNALUs(prev.InitNALUs)
	dst.SentInitNALUs = prev.SentInitNALUs
	dst.SeenKeyFrame = prev.SeenKeyFrame
	dst.LastPts = prev.LastPts
	dst.LastRTSPRtpTs = prev.LastRTSPRtpTs
	dst.HasLastRTSPRtpTs = prev.HasLastRTSPRtpTs
	dst.LastRTSPPlayEpoch = prev.LastRTSPPlayEpoch
	dst.PendingVideoAUReady = prev.PendingVideoAUReady
	dst.PendingVideoAUPTS = prev.PendingVideoAUPTS
	dst.PendingVideoAUDTS = prev.PendingVideoAUDTS
	dst.PendingVideoAUBaseTS = prev.PendingVideoAUBaseTS
	dst.PendingVideoAUDuration = prev.PendingVideoAUDuration
	dst.PendingVideoAUFlags = prev.PendingVideoAUFlags
	dst.PendingVideoAUData = append([]byte(nil), prev.PendingVideoAUData...)
	dst.LastVideoParamSetPrefix = append([]byte(nil), prev.LastVideoParamSetPrefix...)
	dst.LastVideoParamSetCodecID = prev.LastVideoParamSetCodecID
	dst.LastVideoParamSetProfile = prev.LastVideoParamSetProfile
	dst.LastVideoParamSetWidth = prev.LastVideoParamSetWidth
	dst.LastVideoParamSetHeight = prev.LastVideoParamSetHeight
	dst.RequiredVideoParamSets = prev.RequiredVideoParamSets
	dst.ObservedVideoParamSets = prev.ObservedVideoParamSets
}

func cloneWriterNALUs(src [][]byte) [][]byte {
	if len(src) == 0 {
		return nil
	}
	dst := make([][]byte, len(src))
	for i := range src {
		if len(src[i]) == 0 {
			continue
		}
		dst[i] = append([]byte(nil), src[i]...)
	}
	return dst
}
