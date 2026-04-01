package streamrunner

import (
	"time"

	"videostream/internal/config"
	"videostream/internal/streamio"
	"videostream/internal/streamtranscode"

	"github.com/asticode/go-astiav"
)

type TranscodeHandler struct {
	inner *streamtranscode.TranscodeHandler
}

type transcodeRuntime struct {
	r *StreamRunner
}

func (t transcodeRuntime) StreamUID() string {
	if t.r == nil || t.r.SC == nil {
		return ""
	}
	return t.r.SC.StreamUID
}

func (t transcodeRuntime) RequestInputReconnectHard(reason string) {
	if t.r == nil {
		return
	}
	t.r.RequestInputReconnectHard(reason)
}

func (t transcodeRuntime) ReconnectRequested() bool {
	if t.r == nil {
		return false
	}
	return t.r.ReconnectReq.Load() == 1
}

func (t transcodeRuntime) streamRunner() *StreamRunner {
	return t.r
}

type runnerProvider interface {
	streamRunner() *StreamRunner
}

type streamHandlerAdapter struct {
	h StreamHandler
}

func (a streamHandlerAdapter) HandlePacket(pkt *astiav.Packet, s *streamtranscode.StreamState, r streamtranscode.Runtime) {
	if a.h == nil || pkt == nil || s == nil || r == nil {
		return
	}
	rp, ok := r.(runnerProvider)
	if !ok {
		return
	}
	rr := rp.streamRunner()
	if rr == nil {
		return
	}
	a.h.HandlePacket(pkt, s, rr)
}

func (a streamHandlerAdapter) Flush(r streamtranscode.Runtime) {
	if a.h == nil || r == nil {
		return
	}
	rp, ok := r.(runnerProvider)
	if !ok {
		return
	}
	rr := rp.streamRunner()
	if rr == nil {
		return
	}
	a.h.Flush(rr)
}

type transcodeDeps struct{}

func (transcodeDeps) OutputProgressThreshold(sc *config.StreamConfig) time.Duration {
	return outputProgressThreshold(sc)
}

func (transcodeDeps) RegisterCodecContext(cc *astiav.CodecContext, streamUID string, streamIdx int, mediaType astiav.MediaType, role string) {
	registerFFmpegCodecContext(cc, streamUID, streamIdx, mediaType, role)
}

func (transcodeDeps) UnregisterCodecContext(cc *astiav.CodecContext) {
	unregisterFFmpegCodecContext(cc)
}

func (transcodeDeps) FindPreferredEncoder(codecID astiav.CodecID) *astiav.Codec {
	return streamio.FindPreferredEncoder(codecID)
}

func (transcodeDeps) PreferredEncoderNames(codecID astiav.CodecID) []string {
	return streamio.PreferredEncoderNames(codecID)
}

// NewTranscodeHandlerForRunner creates a new adapter around the transcode handler.
func NewTranscodeHandlerForRunner(sc *config.StreamConfig, next []StreamHandler) (*TranscodeHandler, error) {
	inner, err := streamtranscode.NewTranscodeHandler(sc, adaptTranscodeHandlers(next), transcodeDeps{})
	if err != nil {
		return nil, err
	}
	return &TranscodeHandler{inner: inner}, nil
}

func adaptTranscodeHandlers(next []StreamHandler) []streamtranscode.Handler {
	if len(next) == 0 {
		return nil
	}
	out := make([]streamtranscode.Handler, 0, len(next))
	for _, h := range next {
		if h == nil {
			continue
		}
		out = append(out, streamHandlerAdapter{h: h})
	}
	return out
}

func resolveTargetCodecIDForStream(sc *config.StreamConfig, s *StreamState) astiav.CodecID {
	return streamtranscode.ResolveTargetCodecIDForStream(sc, s)
}

func (h *TranscodeHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {
	if h == nil || h.inner == nil || r == nil {
		return
	}
	h.inner.HandlePacket(pkt, s, transcodeRuntime{r: r})
}

func (h *TranscodeHandler) Flush(r *StreamRunner) {
	if h == nil || h.inner == nil || r == nil {
		return
	}
	h.inner.Flush(transcodeRuntime{r: r})
}

func (h *TranscodeHandler) workerStats() (workers int, queueUsed int, queueCap int) {
	if h == nil || h.inner == nil {
		return 0, 0, 0
	}
	return h.inner.WorkerStats()
}

func (h *TranscodeHandler) stopTimeouts() int64 {
	if h == nil || h.inner == nil {
		return 0
	}
	return h.inner.StopTimeouts()
}
