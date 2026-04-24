package streamtranscode

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"videostream/internal/logging"

	"videostream/internal/config"
	"videostream/internal/mediaaudio"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
)

// TranscodeHandler manages media transcoding for a stream.
type TranscodeHandler struct {
	next    []Handler
	sc      *config.StreamConfig
	deps    Deps
	mu      sync.Mutex
	workers map[string]*streamWorker
	// stopTimeouts counts worker stop operations that exceeded timeout.
	stopTimeouts int64
}

type streamWorker struct {
	key                string
	sc                 *config.StreamConfig
	deps               Deps
	r                  Runtime
	s                  *StreamState
	targetCodecID      astiav.CodecID
	ch                 chan *astiav.Packet
	stop               chan struct{}
	done               chan struct{}
	stopTimedOut       bool
	wg                 sync.WaitGroup
	codec              *transcodeCodec
	inCount            int64
	encodedCount       int64
	sentCount          int64
	keyCount           int64
	waitingForKeyframe bool
	lastRecoveryTime   int64
	dropCounter        uint64
	forceKeyframe      bool
	flushDecoder       bool
	transcodeState     *StreamState
	noOutputSince      time.Time
	lastOutputAt       time.Time
	lastNoOutputWarnAt time.Time
	mu                 sync.Mutex
}

const (
	// Smaller queue reduces retained AVPacket memory when transcoder falls behind.
	transcodePacketQueueCapacity = 192
	// Enter recovery before queue saturation to avoid large packet accumulation.
	transcodeRecoveryHighWatermarkPct = 75
	// Avoid FFmpeg auto thread explosion across many streams (high native RSS + context switches).
	transcodeCodecThreadCount = 2
	// Prevent reconnect flow from hanging forever on stuck transcoder shutdown.
	transcodeWorkerStopTimeout = 15 * time.Second
)

type transcodeCodec struct {
	decCtx            *astiav.CodecContext
	encCtx            *astiav.CodecContext
	decFrm            *astiav.Frame
	encPkt            *astiav.Packet
	encID             astiav.CodecID
	isAudio           bool
	filterGraph       *astiav.FilterGraph
	buffersrcContext  *astiav.BuffersrcFilterContext
	buffersinkContext *astiav.BuffersinkFilterContext
	filterFrame       *astiav.Frame
	lastDecPts        int64
	lastOutPts        int64
	mu                sync.Mutex
}

func (w *streamWorker) isInputVideoKeyframe(pkt *astiav.Packet) bool {
	if w == nil || w.s == nil || pkt == nil || w.s.CachedMediaType != astiav.MediaTypeVideo {
		return false
	}
	data := pkt.Data()
	if len(data) == 0 {
		return pkt.Flags()&astiav.PacketFlags(1) != 0
	}
	codecID := w.s.EffectiveCodecID()
	if codecID == astiav.CodecIDH264 || codecID == astiav.CodecIDHevc {
		return utils.IsIndependentKeyframeAnnexB(data, codecID)
	}
	if utils.IsKeyframeAnnexB(data, codecID) {
		return true
	}
	return pkt.Flags()&astiav.PacketFlags(1) != 0
}

func (w *streamWorker) enterVideoRecovery(reason string) {
	if w == nil || w.s == nil || w.s.CachedMediaType != astiav.MediaTypeVideo {
		return
	}

	w.mu.Lock()
	alreadyWaiting := w.waitingForKeyframe
	w.waitingForKeyframe = true
	w.flushDecoder = true
	w.lastRecoveryTime = time.Now().UnixNano()
	w.mu.Unlock()

	dropped := 0
	for {
		select {
		case pkt := <-w.ch:
			if pkt != nil {
				pkt.Unref()
				pkt.Free()
				dropped++
			}
		default:
			if !alreadyWaiting {
				logging.Warnf("transcode: recovery mode (%s) uid:%s dropped_queued=%d", reason, streamUID(w.sc, w.r), dropped)
			}
			return
		}
	}
}

// consumeWaitingForKeyframe applies the waiting-for-keyframe transition atomically.
// Returns true when packet should be dropped while still waiting for keyframe.
func (w *streamWorker) consumeWaitingForKeyframe(pkt *astiav.Packet, resumeLogFormat string) bool {
	if w == nil || w.s == nil || w.s.CachedMediaType != astiav.MediaTypeVideo {
		return false
	}

	isKey := w.isInputVideoKeyframe(pkt)

	w.mu.Lock()
	waiting := w.waitingForKeyframe
	if !waiting {
		w.mu.Unlock()
		return false
	}
	if !isKey {
		w.mu.Unlock()
		return true
	}
	w.waitingForKeyframe = false
	w.forceKeyframe = true
	w.flushDecoder = true
	w.mu.Unlock()

	if strings.TrimSpace(resumeLogFormat) != "" {
		logging.Infof(resumeLogFormat, streamUID(w.sc, w.r))
	}
	return false
}

func (w *streamWorker) reinitCodecForRecovery() error {
	w.freeCodec()
	return w.initCodec()
}

// NewTranscodeHandler creates a new handler and starts its workers.
func NewTranscodeHandler(sc *config.StreamConfig, next []Handler, deps Deps) (*TranscodeHandler, error) {
	if deps == nil {
		return nil, errors.New("transcode deps not configured")
	}
	h := &TranscodeHandler{
		next:    next,
		sc:      sc,
		deps:    deps,
		workers: make(map[string]*streamWorker),
	}
	return h, nil
}

func (h *TranscodeHandler) forwardToNext(pkt *astiav.Packet, s *StreamState, r Runtime) {
	if pkt == nil || s == nil || r == nil {
		return
	}
	for _, nh := range h.next {
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					logging.Errorf("transcode: downstream panic uid:%s handler=%T: %v", streamUID(h.sc, r), nh, rec)
				}
			}()
			nh.HandlePacket(pkt, s, r)
		}()
	}
}

func shouldReportTranscodeNoOutput(now, noOutputSince, lastWarnAt time.Time, threshold, warnInterval time.Duration) (bool, time.Duration) {
	if noOutputSince.IsZero() {
		return false, 0
	}
	stalledFor := now.Sub(noOutputSince)
	if stalledFor < threshold {
		return false, stalledFor
	}
	if !lastWarnAt.IsZero() && now.Sub(lastWarnAt) < warnInterval {
		return false, stalledFor
	}
	return true, stalledFor
}

func (w *streamWorker) maybeHandleNoOutput(next []Handler) {
	if w == nil || w.r == nil || w.sc == nil || len(next) == 0 {
		return
	}
	now := time.Now()
	threshold := 30 * time.Second
	if w.deps != nil {
		threshold = w.deps.OutputProgressThreshold(w.sc)
	}
	warnInterval := 10 * time.Second
	shouldWarn, stalledFor := shouldReportTranscodeNoOutput(now, w.noOutputSince, w.lastNoOutputWarnAt, threshold, warnInterval)
	if !shouldWarn {
		return
	}

	w.lastNoOutputWarnAt = now
	logging.Errorf(
		"transcode: no encoded output uid:%s idx:%d media=%v target=%v stalled=%.1fs in=%d encoded=%d sent=%d q=%d/%d",
		streamUID(w.sc, w.r),
		w.s.InputStream.Index(),
		w.s.CachedMediaType,
		w.targetCodecID,
		stalledFor.Seconds(),
		w.inCount,
		w.encodedCount,
		w.sentCount,
		len(w.ch),
		cap(w.ch),
	)

	if stalledFor >= threshold*2 && !w.r.ReconnectRequested() {
		w.r.RequestInputReconnectHard(
			fmt.Sprintf(
				"transcode no output %.1fs idx:%d media=%v target=%v",
				stalledFor.Seconds(),
				w.s.InputStream.Index(),
				w.s.CachedMediaType,
				w.targetCodecID,
			),
		)
	}
}

func resolveTargetCodecIDForStream(sc *config.StreamConfig, s *StreamState) astiav.CodecID {
	if sc == nil || s == nil {
		return 0
	}

	if s.CachedMediaType == astiav.MediaTypeVideo {
		switch strings.ToLower(strings.TrimSpace(sc.TranscodeVideoCodec)) {
		case "h264", "avc":
			return astiav.CodecIDH264
		case "h265", "hevc":
			return astiav.CodecIDHevc
		}
		if sc.EnableHLS {
			switch s.CachedCodecID {
			case astiav.CodecIDVp8, astiav.CodecIDVp9:
				return astiav.CodecIDH264
			}
		}
		return 0
	}

	if s.CachedMediaType == astiav.MediaTypeAudio {
		if cid := mediaaudio.ResolveCodecID(sc.TranscodeAudioCodec); cid != 0 {
			return cid
		}
		noTranscodeConfigured := strings.TrimSpace(sc.TranscodeVideoCodec) == "" &&
			strings.TrimSpace(sc.TranscodeAudioCodec) == ""
		// HLS fallback for G711: convert to AAC only when no transcode codecs are configured.
		if noTranscodeConfigured && sc.EnableHLS &&
			(s.CachedCodecID == astiav.CodecIDPcmAlaw || s.CachedCodecID == astiav.CodecIDPcmMulaw) {
			return astiav.CodecIDAac
		}
	}

	return 0
}

func ResolveTargetCodecIDForStream(sc *config.StreamConfig, s *StreamState) astiav.CodecID {
	return resolveTargetCodecIDForStream(sc, s)
}

func (h *TranscodeHandler) resolveTargetCodecID(s *StreamState) astiav.CodecID {
	if h == nil {
		return 0
	}
	return resolveTargetCodecIDForStream(h.sc, s)
}

// HandlePacket routes packets: packets that need transcoding go to workers, others are passed through.
func (h *TranscodeHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r Runtime) {
	if h == nil || r == nil || h.sc == nil {
		return
	}
	if s == nil || s.InputStream == nil {
		return
	}

	targetCodecID := h.resolveTargetCodecID(s)
	if targetCodecID == 0 || targetCodecID == s.CachedCodecID {
		h.forwardToNext(pkt, s, r)
		return
	}

	key := fmt.Sprintf("%s:%d:%d", streamUID(h.sc, r), s.InputStream.Index(), targetCodecID)
	w := h.getOrCreateWorker(key, r, s, targetCodecID)
	if w == nil {
		return
	}

	isVideo := s.CachedMediaType == astiav.MediaTypeVideo
	if isVideo {
		if len(w.ch) > (cap(w.ch)*transcodeRecoveryHighWatermarkPct)/100 {
			if !w.isInputVideoKeyframe(pkt) {
				w.enterVideoRecovery("backlog (GOP safety)")
				return
			}
		}

		if w.consumeWaitingForKeyframe(pkt, "transcode: recovery - keyframe found, resuming (uid:%s)") {
			return
		}
	}

	if isVideo && pkt.Flags()&astiav.PacketFlags(2) != 0 {
		w.enterVideoRecovery("corrupt input packet")
		return
	}

	clone := astiav.AllocPacket()
	if clone == nil {
		logging.Warn("transcode: alloc packet failed - dropping")
		return
	}
	if err := clone.Ref(pkt); err != nil {
		clone.Unref()
		clone.Free()
		logging.Warnf("transcode: packet Ref failed: %v - dropping", err)
		return
	}

	select {
	case w.ch <- clone:
	default:
		clone.Unref()
		clone.Free()
		if isVideo {
			w.enterVideoRecovery("queue full")
		}
	}
}

// Flush stops workers associated with the given runtime.
func (h *TranscodeHandler) Flush(r Runtime) {
	if h == nil || r == nil {
		return
	}
	prefix := r.StreamUID() + ":"

	type workerEntry struct {
		key string
		w   *streamWorker
	}
	toStop := make([]workerEntry, 0)

	h.mu.Lock()
	for k, w := range h.workers {
		if strings.HasPrefix(k, prefix) {
			toStop = append(toStop, workerEntry{key: k, w: w})
		}
	}
	h.mu.Unlock()

	stopped := make(map[string]bool, len(toStop))
	for _, e := range toStop {
		stopped[e.key] = h.stopWorker(e.key, e.w)
	}

	h.mu.Lock()
	for _, e := range toStop {
		if cur, ok := h.workers[e.key]; ok && cur == e.w {
			delete(h.workers, e.key)
		}
		if !stopped[e.key] {
			logging.Errorf("transcode: worker still alive after stop timeout key=%s uid=%s", e.key, streamUID(h.sc, r))
			if !r.ReconnectRequested() {
				r.RequestInputReconnectHard(fmt.Sprintf("transcode worker stop timeout key=%s", e.key))
			}
			continue
		}
	}
	h.mu.Unlock()
}

func (h *TranscodeHandler) WorkerStats() (workers int, queueUsed int, queueCap int) {
	if h == nil {
		return 0, 0, 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	workers = len(h.workers)
	for _, w := range h.workers {
		if w == nil {
			continue
		}
		queueUsed += len(w.ch)
		queueCap += cap(w.ch)
	}
	return workers, queueUsed, queueCap
}

func (h *TranscodeHandler) StopTimeouts() int64 {
	if h == nil {
		return 0
	}
	return atomic.LoadInt64(&h.stopTimeouts)
}

func (h *TranscodeHandler) getOrCreateWorker(key string, r Runtime, s *StreamState, targetCodecID astiav.CodecID) *streamWorker {
	h.mu.Lock()
	w, ok := h.workers[key]
	if ok && w.hasStopTimedOut() {
		delete(h.workers, key)
		ok = false
	}
	if ok && w.s == s && w.targetCodecID == targetCodecID {
		h.mu.Unlock()
		return w
	}
	if ok {
		delete(h.workers, key)
		logging.Warnf("transcode: detected stale worker for %s (stream/codec changed) - restarting", key)
	}
	h.mu.Unlock()

	if ok && !h.stopWorker(key, w) && r != nil && !r.ReconnectRequested() {
		r.RequestInputReconnectHard(fmt.Sprintf("transcode worker stop timeout key=%s", key))
	}

	h.mu.Lock()
	if existing, exists := h.workers[key]; exists {
		if !existing.hasStopTimedOut() && existing.s == s && existing.targetCodecID == targetCodecID {
			h.mu.Unlock()
			return existing
		}
		delete(h.workers, key)
	}

	w = &streamWorker{
		key:           key,
		sc:            h.sc,
		deps:          h.deps,
		r:             r,
		s:             s,
		targetCodecID: targetCodecID,
		ch:            make(chan *astiav.Packet, transcodePacketQueueCapacity),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
	}
	h.workers[key] = w
	h.mu.Unlock()

	if err := w.initCodec(); err != nil {
		logging.Errorf("transcode: initCodec failed for %s: %v", key, err)
		h.mu.Lock()
		delete(h.workers, key)
		h.mu.Unlock()
		return nil
	}

	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		defer close(w.done)
		w.loop(h.next)
		w.freeCodec()
		logging.Debugf("transcode worker %s stopped - in=%d encoded=%d sent=%d keys=%d",
			w.key, w.inCount, w.encodedCount, w.sentCount, w.keyCount)
	}()

	if s.CachedMediaType == astiav.MediaTypeAudio && h.sc.TranscodeAudioCodec == "" && targetCodecID == astiav.CodecIDAac {
		logging.Infof("transcode: auto audio fallback g711 -> aac for HLS (uid:%s idx:%d)", h.sc.StreamUID, s.InputStream.Index())
	}

	return w
}

func (h *TranscodeHandler) stopWorker(key string, w *streamWorker) bool {
	if w == nil {
		return true
	}
	select {
	case <-w.stop:
	default:
		close(w.stop)
	}

	select {
	case <-w.done:
		return true
	case <-time.After(transcodeWorkerStopTimeout):
		w.markStopTimedOut()
		atomic.AddInt64(&h.stopTimeouts, 1)
		logging.Errorf("transcode: worker stop timeout key=%s uid=%s", key, streamUID(h.sc, w.r))
		return false
	}
}

func (w *streamWorker) hasStopTimedOut() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stopTimedOut
}

func (w *streamWorker) markStopTimedOut() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.stopTimedOut = true
	w.mu.Unlock()
}

func (w *streamWorker) initCodec() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	decCodecID := w.s.InputStream.CodecParameters().CodecID()
	dec := astiav.FindDecoder(decCodecID)
	if dec == nil {
		return fmt.Errorf("decoder not found for %v", decCodecID)
	}
	decCtx := astiav.AllocCodecContext(dec)
	if decCtx == nil {
		return errors.New("alloc decCtx failed")
	}
	if w.deps != nil {
		w.deps.RegisterCodecContext(decCtx, streamUID(w.sc, w.r), w.s.InputStream.Index(), w.s.CachedMediaType, "decoder")
	}
	if err := decCtx.FromCodecParameters(w.s.InputStream.CodecParameters()); err != nil {
		if w.deps != nil {
			w.deps.UnregisterCodecContext(decCtx)
		}
		decCtx.Free()
		return err
	}
	decCtx.SetThreadCount(transcodeCodecThreadCount)
	if err := decCtx.Open(dec, nil); err != nil {
		if w.deps != nil {
			w.deps.UnregisterCodecContext(decCtx)
		}
		decCtx.Free()
		return err
	}

	encID := w.targetCodecID
	var enc *astiav.Codec
	if w.deps != nil {
		enc = w.deps.FindPreferredEncoder(encID)
	}
	if enc == nil {
		if w.deps != nil {
			w.deps.UnregisterCodecContext(decCtx)
		}
		decCtx.Free()
		return fmt.Errorf("encoder not found for %v", encID)
	}
	decName := strings.TrimSpace(dec.Name())
	if decName == "" {
		decName = fmt.Sprintf("%v", decCodecID)
	}
	encName := strings.TrimSpace(enc.Name())
	if encName == "" {
		encName = fmt.Sprintf("%v", encID)
	}
	var preferredNames []string
	if w.deps != nil {
		preferredNames = w.deps.PreferredEncoderNames(encID)
	}
	if len(preferredNames) > 0 && !strings.EqualFold(encName, preferredNames[0]) {
		logging.Warnf("transcode: selected fallback encoder uid:%s idx:%d media=%v dec=%s enc=%s preferred=%s",
			streamUID(w.sc, w.r), w.s.InputStream.Index(), w.s.CachedMediaType, decName, encName, preferredNames[0])
	} else {
		logging.Infof("transcode: selected codecs uid:%s idx:%d media=%v dec=%s enc=%s",
			streamUID(w.sc, w.r), w.s.InputStream.Index(), w.s.CachedMediaType, decName, encName)
	}
	encCtx := astiav.AllocCodecContext(enc)
	if encCtx == nil {
		if w.deps != nil {
			w.deps.UnregisterCodecContext(decCtx)
		}
		decCtx.Free()
		return errors.New("alloc encCtx failed")
	}
	if w.deps != nil {
		w.deps.RegisterCodecContext(encCtx, streamUID(w.sc, w.r), w.s.InputStream.Index(), w.s.CachedMediaType, "encoder")
	}

	isAudio := w.s.CachedMediaType == astiav.MediaTypeAudio
	if isAudio {
		channelLayout := decCtx.ChannelLayout()
		if channelLayout.Channels() <= 0 {
			channelLayout = astiav.ChannelLayoutStereo
		}
		sampleRate := int(decCtx.SampleRate())
		if sampleRate <= 0 {
			sampleRate = 8000
		}

		sampleFormats := enc.SupportedSampleFormats()
		if len(sampleFormats) > 0 {
			encCtx.SetSampleFormat(sampleFormats[0])
		} else {
			encCtx.SetSampleFormat(decCtx.SampleFormat())
		}
		encCtx.SetChannelLayout(channelLayout)
		encCtx.SetSampleRate(sampleRate)
		encCtx.SetTimeBase(astiav.NewRational(1, sampleRate))
		decTB := decCtx.TimeBase()
		if decTB.Num() == 0 || decTB.Den() == 0 {
			decCtx.SetTimeBase(astiav.NewRational(1, sampleRate))
		}
		if br := decCtx.BitRate(); br > 0 {
			encCtx.SetBitRate(br)
		} else {
			encCtx.SetBitRate(64000)
		}
	} else {
		encCtx.SetWidth(decCtx.Width())
		encCtx.SetHeight(decCtx.Height())
		encCtx.SetPixelFormat(decCtx.PixelFormat())
		encCtx.SetSampleAspectRatio(decCtx.SampleAspectRatio())
		encCtx.SetBitRate(decCtx.BitRate())
		encCtx.SetGopSize(30)
		if encID == astiav.CodecIDH264 {
			encCtx.SetProfile(astiav.ProfileH264High)
		} else if encID == astiav.CodecIDHevc {
			encCtx.SetProfile(astiav.ProfileHevcMain)
		}

		fr := w.s.InputStream.AvgFrameRate()
		fps := float64(fr.Num()) / float64(fr.Den())
		if fps <= 0 || fps > 999 || math.IsNaN(fps) || math.IsInf(fps, 0) {
			logging.Warnf("transcode: invalid fps %.2f, fallback to 30 (uid:%s idx:%d)", fps, streamUID(w.sc, w.r), w.s.InputStream.Index())
			fps = 30
		}
		fpsRounded := int(math.Round(fps))
		if fpsRounded == 0 {
			fpsRounded = 30
		}

		decTB := decCtx.TimeBase()
		if decTB.Num() == 0 || decTB.Den() == 0 {
			decTB = astiav.NewRational(1, fpsRounded)
		}
		encCtx.SetTimeBase(decTB)
		encCtx.SetFramerate(astiav.NewRational(fpsRounded, 1))
	}

	encCtx.SetThreadCount(transcodeCodecThreadCount)
	dict := astiav.NewDictionary()
	if dict != nil && !isAudio {
		dict.Set("preset", "ultrafast", 0)
		dict.Set("tune", "zerolatency", 0)
		if encID == astiav.CodecIDH264 {
			dict.Set("x264-params", "annexb=1:repeat-headers=1", 0)
		} else if encID == astiav.CodecIDHevc {
			dict.Set("x265-params", "repeat-headers=1", 0)
		}
	}
	if err := encCtx.Open(enc, dict); err != nil {
		if w.deps != nil {
			w.deps.UnregisterCodecContext(encCtx)
			w.deps.UnregisterCodecContext(decCtx)
		}
		encCtx.Free()
		decCtx.Free()
		if dict != nil {
			dict.Free()
		}
		return err
	}
	if dict != nil {
		dict.Free()
	}

	decFrm := astiav.AllocFrame()
	if decFrm == nil {
		if w.deps != nil {
			w.deps.UnregisterCodecContext(encCtx)
			w.deps.UnregisterCodecContext(decCtx)
		}
		encCtx.Free()
		decCtx.Free()
		return errors.New("alloc decFrm failed")
	}
	encPkt := astiav.AllocPacket()
	if encPkt == nil {
		if w.deps != nil {
			w.deps.UnregisterCodecContext(encCtx)
			w.deps.UnregisterCodecContext(decCtx)
		}
		encCtx.Free()
		decCtx.Free()
		decFrm.Free()
		return errors.New("alloc encPkt failed")
	}

	c := &transcodeCodec{
		decCtx:     decCtx,
		encCtx:     encCtx,
		decFrm:     decFrm,
		encPkt:     encPkt,
		encID:      encID,
		isAudio:    isAudio,
		lastDecPts: -1,
		lastOutPts: -1,
	}

	if isAudio {
		if err := w.initAudioFilterGraph(c); err != nil {
			encPkt.Unref()
			encPkt.Free()
			decFrm.Free()
			if w.deps != nil {
				w.deps.UnregisterCodecContext(encCtx)
				w.deps.UnregisterCodecContext(decCtx)
			}
			encCtx.Free()
			decCtx.Free()
			return err
		}
	}

	logging.Debugf("transcode: init codec threads dec=%d enc=%d uid:%s idx:%d media=%v",
		transcodeCodecThreadCount, transcodeCodecThreadCount, streamUID(w.sc, w.r), w.s.InputStream.Index(), w.s.CachedMediaType)

	w.codec = c
	return nil
}

func (w *streamWorker) initAudioFilterGraph(c *transcodeCodec) error {
	fg := astiav.AllocFilterGraph()
	if fg == nil {
		return errors.New("alloc filter graph failed")
	}

	outputs := astiav.AllocFilterInOut()
	if outputs == nil {
		fg.Free()
		return errors.New("alloc outputs failed")
	}
	defer outputs.Free()

	inputs := astiav.AllocFilterInOut()
	if inputs == nil {
		fg.Free()
		return errors.New("alloc inputs failed")
	}
	defer inputs.Free()

	params := astiav.AllocBuffersrcFilterContextParameters()
	if params == nil {
		fg.Free()
		return errors.New("alloc buffersrc params failed")
	}
	defer params.Free()

	abuffer := astiav.FindFilterByName("abuffer")
	abuffersink := astiav.FindFilterByName("abuffersink")
	if abuffer == nil || abuffersink == nil {
		fg.Free()
		return errors.New("audio filters not found")
	}

	decLayout := c.decCtx.ChannelLayout()
	if decLayout.Channels() <= 0 {
		decLayout = astiav.ChannelLayoutStereo
	}
	decRate := c.decCtx.SampleRate()
	if decRate <= 0 {
		decRate = 8000
	}
	params.SetChannelLayout(decLayout)
	params.SetSampleFormat(c.decCtx.SampleFormat())
	params.SetSampleRate(decRate)
	params.SetTimeBase(c.decCtx.TimeBase())

	bsrc, err := fg.NewBuffersrcFilterContext(abuffer, "in")
	if err != nil {
		fg.Free()
		return fmt.Errorf("create abuffer failed: %w", err)
	}
	bsink, err := fg.NewBuffersinkFilterContext(abuffersink, "out")
	if err != nil {
		fg.Free()
		return fmt.Errorf("create abuffersink failed: %w", err)
	}

	if err := bsrc.SetParameters(params); err != nil {
		fg.Free()
		return fmt.Errorf("set abuffer params failed: %w", err)
	}
	if err := bsrc.Initialize(nil); err != nil {
		fg.Free()
		return fmt.Errorf("init abuffer failed: %w", err)
	}

	outputs.SetName("in")
	outputs.SetFilterContext(bsrc.FilterContext())
	outputs.SetPadIdx(0)
	outputs.SetNext(nil)

	inputs.SetName("out")
	inputs.SetFilterContext(bsink.FilterContext())
	inputs.SetPadIdx(0)
	inputs.SetNext(nil)

	content := fmt.Sprintf("aformat=sample_fmts=%s:channel_layouts=%s:sample_rates=%d",
		c.encCtx.SampleFormat().Name(), c.encCtx.ChannelLayout().String(), c.encCtx.SampleRate())
	if fs := c.encCtx.FrameSize(); fs > 0 {
		content = fmt.Sprintf("%s,asetnsamples=n=%d:p=1", content, fs)
		logging.Debugf("transcode: audio filter uses fixed frame_size=%d (uid:%s idx:%d)", fs, streamUID(w.sc, w.r), w.s.InputStream.Index())
	}
	if err := fg.Parse(content, inputs, outputs); err != nil {
		fg.Free()
		return fmt.Errorf("parse audio filter failed: %w", err)
	}
	if err := fg.Configure(); err != nil {
		fg.Free()
		return fmt.Errorf("configure audio filter failed: %w", err)
	}

	ff := astiav.AllocFrame()
	if ff == nil {
		fg.Free()
		return errors.New("alloc filter frame failed")
	}

	c.filterGraph = fg
	c.buffersrcContext = bsrc
	c.buffersinkContext = bsink
	c.filterFrame = ff
	return nil
}

func (w *streamWorker) freeCodec() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.codec == nil {
		return
	}
	c := w.codec

	if c.encPkt != nil {
		c.encPkt.Unref()
		c.encPkt.Free()
		c.encPkt = nil
	}
	if c.decFrm != nil {
		c.decFrm.Free()
		c.decFrm = nil
	}
	if c.filterFrame != nil {
		c.filterFrame.Unref()
		c.filterFrame.Free()
		c.filterFrame = nil
	}
	if c.filterGraph != nil {
		c.filterGraph.Free()
		c.filterGraph = nil
	}
	if c.encCtx != nil {
		if w.deps != nil {
			w.deps.UnregisterCodecContext(c.encCtx)
		}
		c.encCtx.Free()
		c.encCtx = nil
	}
	if c.decCtx != nil {
		if w.deps != nil {
			w.deps.UnregisterCodecContext(c.decCtx)
		}
		c.decCtx.Free()
		c.decCtx = nil
	}

	w.codec = nil
}

func (w *streamWorker) loop(next []Handler) {
	for {
		select {
		case pkt, ok := <-w.ch:
			if !ok {
				return
			}
			if w.noOutputSince.IsZero() {
				w.noOutputSince = time.Now()
			}
			if w.s != nil && w.s.CachedMediaType == astiav.MediaTypeVideo {
				if w.consumeWaitingForKeyframe(pkt, "transcode: recovery - keyframe found in backlog, resuming (uid:%s)") {
					pkt.Unref()
					pkt.Free()
					continue
				}
			}
			w.inCount++
			if err := w.processPacket(pkt, next); err != nil {
				logging.Errorf("transcode: processPacket error for %s: %v", w.key, err)
				if w.s.CachedMediaType == astiav.MediaTypeVideo {
					w.enterVideoRecovery("process error")
				}
			}
			w.maybeHandleNoOutput(next)
			pkt.Unref()
			pkt.Free()
		case <-w.stop:
		drainLoop:
			for {
				select {
				case pkt := <-w.ch:
					if pkt != nil {
						pkt.Unref()
						pkt.Free()
					}
				default:
					break drainLoop
				}
			}
			return
		}
	}
}

func (w *streamWorker) processPacket(pkt *astiav.Packet, next []Handler) error {
	w.mu.Lock()
	needReinit := w.flushDecoder
	if w.flushDecoder {
		w.flushDecoder = false
	}
	w.mu.Unlock()

	if needReinit {
		if err := w.reinitCodecForRecovery(); err != nil {
			return fmt.Errorf("reinit codec: %w", err)
		}
	}

	if w.codec == nil {
		return errors.New("codec nil")
	}
	c := w.codec
	c.mu.Lock()
	defer c.mu.Unlock()

	pkt.RescaleTs(w.s.CachedTimeBase, c.decCtx.TimeBase())
	if err := c.decCtx.SendPacket(pkt); err != nil && !errors.Is(err, astiav.ErrEagain) {
		return fmt.Errorf("dec SendPacket: %w", err)
	}

	for {
		if err := c.decCtx.ReceiveFrame(c.decFrm); err != nil {
			if errors.Is(err, astiav.ErrEagain) || errors.Is(err, astiav.ErrEof) {
				break
			}
			return fmt.Errorf("dec ReceiveFrame: %w", err)
		}

		if c.decFrm.Pts() < 0 {
			if c.lastDecPts < 0 {
				c.lastDecPts = 0
			} else {
				c.lastDecPts++
			}
			c.decFrm.SetPts(c.lastDecPts)
		} else if c.decFrm.Pts() > c.lastDecPts {
			c.lastDecPts = c.decFrm.Pts()
		}

		if c.isAudio {
			if err := w.transcodeAudioFrame(next); err != nil {
				c.decFrm.Unref()
				return err
			}
			c.decFrm.Unref()
			continue
		}

		c.decFrm.SetPictureType(astiav.PictureTypeNone)

		w.mu.Lock()
		if w.forceKeyframe {
			c.decFrm.SetPictureType(astiav.PictureTypeI)
			w.forceKeyframe = false
			logging.Debugf("transcode: requesting forced IDR (uid:%s)", streamUID(w.sc, w.r))
		}
		w.mu.Unlock()

		if err := w.encodeAndDispatchFrame(c.decFrm, next); err != nil {
			c.decFrm.Unref()
			return err
		}
		c.decFrm.Unref()
	}

	return nil
}

func (w *streamWorker) transcodeAudioFrame(next []Handler) error {
	c := w.codec
	if c == nil {
		return errors.New("codec nil")
	}

	if c.buffersrcContext == nil || c.buffersinkContext == nil || c.filterFrame == nil {
		return w.encodeAndDispatchFrame(c.decFrm, next)
	}

	if err := c.buffersrcContext.AddFrame(c.decFrm, astiav.NewBuffersrcFlags(astiav.BuffersrcFlagKeepRef)); err != nil {
		return fmt.Errorf("audio filter add frame: %w", err)
	}

	for {
		if err := c.buffersinkContext.GetFrame(c.filterFrame, astiav.NewBuffersinkFlags()); err != nil {
			if errors.Is(err, astiav.ErrEagain) || errors.Is(err, astiav.ErrEof) {
				break
			}
			return fmt.Errorf("audio filter get frame: %w", err)
		}

		if err := w.encodeAndDispatchFrame(c.filterFrame, next); err != nil {
			c.filterFrame.Unref()
			return err
		}
		c.filterFrame.Unref()
	}

	return nil
}

func (w *streamWorker) encodeAndDispatchFrame(f *astiav.Frame, next []Handler) error {
	c := w.codec
	if c == nil {
		return errors.New("codec nil")
	}

	if err := c.encCtx.SendFrame(f); err != nil && !errors.Is(err, astiav.ErrEagain) {
		return fmt.Errorf("enc SendFrame: %w", err)
	}

	for {
		if err := c.encCtx.ReceivePacket(c.encPkt); err != nil {
			if errors.Is(err, astiav.ErrEagain) || errors.Is(err, astiav.ErrEof) {
				break
			}
			return fmt.Errorf("enc ReceivePacket: %w", err)
		}
		w.encodedCount++

		c.encPkt.RescaleTs(c.encCtx.TimeBase(), w.s.CachedTimeBase)

		outPts := c.encPkt.Pts()
		if outPts <= c.lastOutPts {
			outPts = c.lastOutPts + 1
			c.encPkt.SetPts(outPts)
			c.encPkt.SetDts(outPts)
		}
		c.lastOutPts = outPts

		c.encPkt.SetStreamIndex(w.s.InputStream.Index())
		if !c.isAudio && utils.IsKeyframeAnnexB(c.encPkt.Data(), c.encID) {
			w.keyCount++
		}
		extra := buildTranscodeExtraData(c)

		w.mu.Lock()
		if w.transcodeState == nil {
			ts := *w.s
			ts.UseTranscode = true
			ts.TranscodeCodecID = c.encID
			if c.isAudio {
				ts.TranscodeSampleRate = int(c.encCtx.SampleRate())
				ts.TranscodeChannelLayout = c.encCtx.ChannelLayout()
			}
			ts.SeenKeyFrame = false
			ts.LastPts = -1
			ts.LastRTSPRtpTs = 0
			ts.HasLastRTSPRtpTs = false
			ts.LastRTSPPlayEpoch = 0
			ts.PendingVideoAUReady = false
			ts.PendingVideoAUPTS = 0
			ts.PendingVideoAUDTS = 0
			ts.PendingVideoAUBaseTS = 0
			ts.PendingVideoAUDuration = 0
			ts.PendingVideoAUFlags = 0
			ts.PendingVideoAUData = nil
			ts.TimelineInit = false
			ts.TimeBaseNum = 0
			ts.TimeBaseDen = 0
			ts.LastInPts = 0
			ts.LastOutPts = 0
			ts.LastOutDelta = 0
			ts.PtsOffset = 0
			ts.InitNALUs = nil
			ts.SentInitNALUs = false
			ts.NALULengthSize = 0
			if len(extra) > 0 {
				ts.TranscodeExtraData = make([]byte, len(extra))
				copy(ts.TranscodeExtraData, extra)
			}
			w.transcodeState = &ts
		}

		w.transcodeState.TranscodeCodecID = c.encID
		if c.isAudio {
			w.transcodeState.TranscodeSampleRate = int(c.encCtx.SampleRate())
			w.transcodeState.TranscodeChannelLayout = c.encCtx.ChannelLayout()
		}
		if len(extra) > 0 {
			w.transcodeState.TranscodeExtraData = extra
		}
		ss := w.transcodeState
		w.mu.Unlock()

		for _, nh := range next {
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						logging.Errorf("transcode: downstream panic uid:%s handler=%T: %v", streamUID(w.sc, w.r), nh, rec)
					}
				}()
				nh.HandlePacket(c.encPkt, ss, w.r)
			}()
		}
		w.sentCount++
		w.lastOutputAt = time.Now()
		w.noOutputSince = time.Time{}
		c.encPkt.Unref()
	}

	return nil
}

func buildTranscodeExtraData(c *transcodeCodec) []byte {
	if c == nil || c.encCtx == nil {
		return nil
	}
	if extra := c.encCtx.ExtraData(); len(extra) > 0 {
		out := make([]byte, len(extra))
		copy(out, extra)
		return out
	}
	if c.encID != astiav.CodecIDAac {
		return nil
	}
	sampleRate := int(c.encCtx.SampleRate())
	channels := int(c.encCtx.ChannelLayout().Channels())
	if sampleRate <= 0 || channels <= 0 {
		return nil
	}
	asc := mediaaudio.BuildAACAudioSpecificConfig(sampleRate, channels)
	if len(asc) == 0 {
		return nil
	}
	out := make([]byte, len(asc))
	copy(out, asc)
	return out
}

func streamUID(sc *config.StreamConfig, r Runtime) string {
	if r != nil {
		if uid := strings.TrimSpace(r.StreamUID()); uid != "" {
			return uid
		}
	}
	if sc != nil {
		return sc.StreamUID
	}
	return ""
}
