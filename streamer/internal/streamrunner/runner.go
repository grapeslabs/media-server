package streamrunner

import (
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"videostream/internal/logging"
	"videostream/internal/streamhls"
	"videostream/internal/streamio"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
)

func reinitBSFForStream(s *StreamState) error {
	if s == nil {
		return nil
	}
	if s.BSFCtx != nil {
		s.BSFCtx.Free()
		s.BSFCtx = nil
	}
	if s.BSFPkt != nil {
		s.BSFPkt.Unref()
		s.BSFPkt.Free()
		s.BSFPkt = nil
	}
	return initBSF(s)
}

func (r *StreamRunner) withHLSWriteLock(fn func()) {
	if r == nil || fn == nil {
		return
	}
	r.HLSWriteMu.Lock()
	defer r.HLSWriteMu.Unlock()
	fn()
}

// starts the stream processing loop, including RTSP input and packet routing.
func (r *StreamRunner) Run() error {
	sleepOrDone := func(done <-chan struct{}, d time.Duration) bool {
		if d <= 0 {
			return true
		}
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-done:
			return false
		case <-t.C:
			return true
		}
	}

	inputURL := ""
	if r.SC != nil {
		inputURL = r.SC.InputURL
	}
	sanitizedInputURL := logging.RedactURLCredentials(inputURL)
	inputPacer := newInputPacer(inputURL)

	reopenInput := func() error {
		preferredTransport := r.PreferredRTSPTransport
		if preferredTransport == "" {
			preferredTransport = streamio.DefaultRTSPTransportForInput(r.SC.InputURL)
		}
		ifc, selectedTransport, err := streamio.OpenInputWithFallback(r.SC.InputURL, preferredTransport)
		if err != nil {
			return fmt.Errorf("reopen input %s: %w", sanitizedInputURL, err)
		}
		registerFFmpegFormatContext(ifc, r.SC.StreamUID)
		registerFFmpegFormatContextRunner(ifc, r)
		if selectedTransport != "" {
			prevTransport := streamio.NormalizeRTSPTransport(r.ActiveRTSPTransport)
			if prevTransport != "" && prevTransport != selectedTransport {
				logging.Warnf("RTSP transport switched after reconnect (uid:%s): %s -> %s", r.SC.StreamUID, prevTransport, selectedTransport)
			}
			r.ActiveRTSPTransport = selectedTransport
			r.PreferredRTSPTransport = selectedTransport
		} else {
			r.ActiveRTSPTransport = ""
			r.PreferredRTSPTransport = ""
		}

		newStreams := make(map[int]*StreamState)
		for _, is := range ifc.Streams() {
			mt := is.CodecParameters().MediaType()
			if mt != astiav.MediaTypeVideo && mt != astiav.MediaTypeAudio {
				continue
			}
			newStreams[is.Index()] = &StreamState{
				InputStream:     is,
				CachedMediaType: mt,
				CachedCodecID:   is.CodecParameters().CodecID(),
				CachedTimeBase:  is.TimeBase(),
				SeenKeyFrame:    false,
				LastPts:         0,
				SentInitNALUs:   false,
			}
		}

		for _, ss := range newStreams {
			if err := initBSF(ss); err != nil {
				for _, s := range newStreams {
					s.Close()
				}
				closeFFmpegInput(ifc)
				return fmt.Errorf("reopen init bsf: %w", err)
			}
		}
		primeTranscodeOverrides(r.SC, newStreams)

		var gstreamOriginal *gortsplib.ServerStream
		var gstreamTranscode *gortsplib.ServerStream
		if r.SC.EnableRTSP {
			if r.Server == nil {
				logging.Warnf("reopen: server is nil, skipping RTSP rebind (uid:%s)", r.SC.StreamUID)
			} else {
				if r.SC.MountPath != "" {
					desc := streamio.BuildDescription(ifc, r.SC, false)
					gstreamOriginal = &gortsplib.ServerStream{
						Server: r.Server,
						Desc:   desc,
					}
					if err := gstreamOriginal.Initialize(); err != nil {
						for _, s := range newStreams {
							s.Close()
						}
						closeFFmpegInput(ifc)
						return fmt.Errorf("reopen gstreamOriginal initialize: %w", err)
					}
					if err := streamio.BindRTPEncoders(newStreams, gstreamOriginal, ifc, r.SC, false); err != nil {
						gstreamOriginal.Close()
						for _, s := range newStreams {
							s.Close()
						}
						closeFFmpegInput(ifc)
						return fmt.Errorf("reopen bind rtp encoders original: %w", err)
					}
					r.Handler.AddStream(r.SC.MountPath, gstreamOriginal, r.SC.StreamUID)
					logging.Debugf("RTSP: re-added stream for mount: /%s (uid: %s)", r.SC.MountPath, r.SC.StreamUID)
				}
				if r.SC.TranscodeMountPath != "" && (r.SC.TranscodeVideoCodec != "" || r.SC.TranscodeAudioCodec != "") {
					desc := streamio.BuildDescription(ifc, r.SC, true)
					gstreamTranscode = &gortsplib.ServerStream{
						Server: r.Server,
						Desc:   desc,
					}
					if err := gstreamTranscode.Initialize(); err != nil {
						if gstreamOriginal != nil {
							r.Handler.RemoveStreamIfMatch(r.SC.MountPath, gstreamOriginal)
							gstreamOriginal.Close()
						}
						for _, s := range newStreams {
							s.Close()
						}
						closeFFmpegInput(ifc)
						return fmt.Errorf("reopen gstreamTranscode initialize: %w", err)
					}
					if err := streamio.BindRTPEncoders(newStreams, gstreamTranscode, ifc, r.SC, true); err != nil {
						gstreamTranscode.Close()
						if gstreamOriginal != nil {
							r.Handler.RemoveStreamIfMatch(r.SC.MountPath, gstreamOriginal)
							gstreamOriginal.Close()
						}
						for _, s := range newStreams {
							s.Close()
						}
						closeFFmpegInput(ifc)
						return fmt.Errorf("reopen bind rtp encoders transcode: %w", err)
					}
					r.Handler.AddStream(r.SC.TranscodeMountPath, gstreamTranscode, r.SC.StreamUID)
					logging.Debugf("RTSP: re-added transcode stream for mount: /%s (uid: %s)", r.SC.TranscodeMountPath, r.SC.StreamUID)
				}
			}
		}
		r.IFC = ifc
		r.ReconnectReq.Store(0)
		r.HardReconnectReq.Store(0)
		r.ReconnectMu.Lock()
		r.ReconnectReason = ""
		r.ReconnectMu.Unlock()

		r.StreamsMu.Lock()
		r.Streams = nil
		r.Streams = newStreams
		r.Generation.Add(1)
		r.StreamsMu.Unlock()

		r.SwapPrimaryStream(gstreamOriginal)
		r.SwapTranscodeStream(gstreamTranscode)
		r.resetSegmentStateForReconnect()
		inputPacer.reset()
		return nil
	}

	pkt := astiav.AllocPacket()
	if pkt == nil {
		return fmt.Errorf("alloc packet failed")
	}
	defer func() {
		pkt.Unref()
		pkt.Free()
		close(r.HLSStop)
	}()

	atomic.StoreInt32(&r.State, StateRunning)

	reconnectCtl := newReconnectController()
	recoveryAttempts := 0
	trackRecoveryProgress := r.SC != nil && r.SC.EnableHLS
	recoveryProgressTimeout := 25 * time.Second
	awaitingRecoveryProgress := false
	recoveryProgressDeadline := time.Time{}
	nextRecoveryCheck := time.Time{}
	lastObservedCompletedSegments := int64(0)

	readCompletedSegments := func() int64 {
		if r == nil {
			return 0
		}
		r.HLSWriteMu.Lock()
		defer r.HLSWriteMu.Unlock()
		if r.SegState == nil {
			return 0
		}
		return r.SegState.CompletedSegments
	}
	if trackRecoveryProgress {
		lastObservedCompletedSegments = readCompletedSegments()
	}

	applyHardReconnectReset := func() {
		r.resetSegmentStateForHardReconnect()
		if trackRecoveryProgress {
			lastObservedCompletedSegments = 0
			awaitingRecoveryProgress = false
			recoveryProgressDeadline = time.Time{}
		}
	}

	markReconnectSuccess := func(now time.Time) {
		if trackRecoveryProgress {
			awaitingRecoveryProgress = true
			recoveryProgressDeadline = now.Add(recoveryProgressTimeout)
		}
		reconnectCtl.markReconnectSuccess(now)
	}

	observeRecoveryProgress := func(now time.Time) {
		if !trackRecoveryProgress {
			return
		}
		completed := readCompletedSegments()
		if completed < lastObservedCompletedSegments {
			lastObservedCompletedSegments = completed
		}
		if completed > lastObservedCompletedSegments {
			lastObservedCompletedSegments = completed
			if awaitingRecoveryProgress || recoveryAttempts > 0 {
				awaitingRecoveryProgress = false
				recoveryProgressDeadline = time.Time{}
				recoveryAttempts = 0
				reconnectCtl.markHealthy()
				logging.Infof("recovery stabilized (uid:%s): completed segment observed", r.SC.StreamUID)
			}
		}
		if awaitingRecoveryProgress && !recoveryProgressDeadline.IsZero() && now.After(recoveryProgressDeadline) {
			reason := fmt.Sprintf("no completed segment for %.0fs after reconnect attempt=%d", recoveryProgressTimeout.Seconds(), recoveryAttempts)
			if reconnectCtl.shouldHardReconnect() {
				r.RequestInputReconnectHard(reason)
			} else {
				r.RequestInputReconnect(reason)
			}
			awaitingRecoveryProgress = false
			recoveryProgressDeadline = time.Time{}
		}
	}

	performReconnect := func(trigger string, reason string, successLog string, memtrimReason string, hardRequested bool, beforeCleanup func()) bool {
		now := time.Now()
		if reconnectCtl.maybeResetForStability(now) {
			recoveryAttempts = 0
		}
		reconnectCtl.noteFailure(now)
		recoveryAttempts++
		hardReconnect := hardRequested || reconnectCtl.shouldHardReconnect()

		if hardReconnect {
			logging.Warnf(
				"forcing HARD reconnect (uid:%s): trigger=%s attempt=%d rapid=%d reason=%s",
				r.SC.StreamUID,
				trigger,
				reconnectCtl.attemptCount(),
				reconnectCtl.rapidCount(),
				reason,
			)
		} else {
			logging.Warnf(
				"forcing reconnect (uid:%s): trigger=%s attempt=%d rapid=%d reason=%s",
				r.SC.StreamUID,
				trigger,
				reconnectCtl.attemptCount(),
				reconnectCtl.rapidCount(),
				reason,
			)
		}

		atomic.StoreInt32(&r.State, StateReconnecting)

		if beforeCleanup != nil {
			beforeCleanup()
		}

		r.CleanupStreamRunnerResources()
		maybeTrimAfterReconnect(r.SC.StreamUID, memtrimReason)
		if hardReconnect {
			applyHardReconnectReset()
		}

		for {
			select {
			case <-r.Done:
				return false
			default:
			}

			waitBase := reconnectCtl.currentDelay()
			waitFor := reconnectDelayWithJitter(waitBase, time.Now())
			if waitFor > 0 {
				if !sleepOrDone(r.Done, waitFor) {
					return false
				}
			}

			if err := reopenInput(); err != nil {
				reconnectCtl.noteOpenFailure(time.Now())
				nextWait := reconnectDelayWithJitter(reconnectCtl.currentDelay(), time.Now())
				logging.Warnf(
					"reopenInput failed (uid:%s): %v - retrying in %s (attempt=%d rapid=%d)",
					r.SC.StreamUID,
					err,
					nextWait,
					reconnectCtl.attemptCount(),
					reconnectCtl.rapidCount(),
				)
				continue
			}

			successAt := time.Now()
			atomic.StoreInt32(&r.State, StateRunning)
			markReconnectSuccess(successAt)
			logging.Infof("%s (uid:%s)", successLog, r.SC.StreamUID)
			return true
		}
	}

readLoop:
	for {
		now := time.Now()
		if nextRecoveryCheck.IsZero() || !now.Before(nextRecoveryCheck) {
			observeRecoveryProgress(now)
			if reconnectCtl.maybeResetForStability(now) {
				recoveryAttempts = 0
			}
			nextRecoveryCheck = now.Add(time.Second)
		}

		select {
		case <-r.Done:
			goto flush
		default:
		}

		if reconnectReason, hardRequested, ok := r.popReconnectRequest(); ok {
			if !performReconnect(
				"request",
				reconnectReason,
				"reconnected after forced reconnect",
				reconnectReason,
				hardRequested,
				nil,
			) {
				goto flush
			}
			continue readLoop
		}

		if r.IFC == nil {
			if !performReconnect(
				"input-missing",
				"input context is nil",
				"reconnected after missing input",
				"input context is nil",
				false,
				nil,
			) {
				goto flush
			}
			continue
		}

		if err := r.IFC.ReadFrame(pkt); err != nil {
			pkt.Unref()
			if streamio.ShouldSwitchRTSPToUDP(r.ActiveRTSPTransport, err) && streamio.NormalizeRTSPTransport(r.PreferredRTSPTransport) != "udp" {
				r.PreferredRTSPTransport = "udp"
				logging.Warnf("switching RTSP reconnect preference to UDP after TCP read timeout (uid:%s)", r.SC.StreamUID)
			}
			logging.Warnf("ReadFrame failed (uid:%s): %v - attempting reconnect", r.SC.StreamUID, err)
			if !performReconnect(
				"read-frame-failure",
				err.Error(),
				"reconnected",
				"read frame failure",
				false,
				nil,
			) {
				goto flush
			}
			continue
		}

		r.StreamsMu.RLock()
		s, ok := r.Streams[pkt.StreamIndex()]
		r.StreamsMu.RUnlock()
		if !ok || s == nil {
			pkt.Unref()
			r.RequestInputReconnect(fmt.Sprintf("unknown stream index: %d", pkt.StreamIndex()))
			continue
		}
		if delay := inputPacer.delayForPacket(pkt, s, time.Now()); delay > 0 {
			if !sleepOrDone(r.Done, delay) {
				pkt.Unref()
				goto flush
			}
		}

		if changed, pending, oldMedia, oldCodec, newMedia, newCodec := streamhls.RefreshStreamStateFromInput(s); changed {
			pkt.Unref()
			changeReason := fmt.Sprintf("input stream changed idx:%d %v/%v -> %v/%v",
				s.InputStream.Index(), oldMedia, oldCodec, newMedia, newCodec)

			if r.SC != nil && r.SC.EnableRTSP {
				r.RequestInputReconnect(changeReason)
				continue
			}

			if err := reinitBSFForStream(s); err != nil {
				r.RequestInputReconnect(fmt.Sprintf("%s (bsf reinit failed: %v)", changeReason, err))
				continue
			}

			if oldMedia == astiav.MediaTypeAudio && newMedia == astiav.MediaTypeAudio && oldCodec != 0 && newCodec != 0 && oldCodec != newCodec {
				r.withHLSWriteLock(func() {
					if r.SegState != nil {
						streamhls.MarkAudioCodecSwitchTransition(r.SegState, s.InputStream.Index(), oldCodec, newCodec, time.Now())
						if r.SegState.Ctx != nil {
							r.SegState.SegmentEndedByAudioSwitch = true
						}
					}
				})
			}

			waitForKeyframe := streamhls.HasVideoInStreams(r.StreamStates())
			r.markHLSDiscontinuity(waitForKeyframe, changeReason)

			r.withHLSWriteLock(func() {
				if r.SegState != nil {
					idx := s.InputStream.Index()
					if r.SegState.ExtraDataOverride != nil {
						delete(r.SegState.ExtraDataOverride, idx)
					}
					if newMedia == astiav.MediaTypeAudio {
						if r.SegState.AudioSampleRateOverride != nil {
							delete(r.SegState.AudioSampleRateOverride, idx)
						}
						if r.SegState.AudioChannelLayoutOverride != nil {
							delete(r.SegState.AudioChannelLayoutOverride, idx)
						}
					}
				}
			})

			logging.Warnf("applied soft codec switch (uid:%s): %s", r.SC.StreamUID, changeReason)
			continue
		} else if pending {
			pkt.Unref()
			continue
		}

		cb := func(processed *astiav.Packet) error {
			for _, h := range r.Handlers {
				clone := astiav.AllocPacket()
				if clone == nil {
					return errors.New("alloc clone failed")
				}
				if err := clone.Ref(processed); err != nil {
					clone.Unref()
					clone.Free()
					return err
				}
				h.HandlePacket(clone, s, r)
				clone.Unref()
				clone.Free()
			}
			return nil
		}

		var err error
		if s.BSFCtx != nil {
			err = filterBitStream(pkt, s, r.SegState, r.SC, r)
		} else {
			err = cb(pkt)
		}

		if err != nil {
			pkt.Unref()
			logging.Errorf("processing error (uid:%s): %v - attempting reconnect", r.SC.StreamUID, err)
			if !performReconnect(
				"packet-processing-failure",
				err.Error(),
				"reconnected after processing error",
				"packet processing failure",
				false,
				func() {
					r.withHLSWriteLock(func() {
						if r.SegState != nil {
							closeOrAbortSegment(r.SegState, r.SC)
						}
					})
					for _, h := range r.Handlers {
						h.Flush(r)
					}
				},
			) {
				goto flush
			}
			continue readLoop
		}

		pkt.Unref()
	}

flush:

	atomic.StoreInt32(&r.State, StateStopping)

	r.CleanupStreamRunnerResources()

	logging.Infof("stream stopped cleanly (uid: %s)", r.SC.StreamUID)
	return nil
}
