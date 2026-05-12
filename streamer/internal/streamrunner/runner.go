package streamrunner

import (
	"errors"
	"fmt"
	"time"

	"videostream/internal/logging"
	"videostream/internal/streamhls"
	"videostream/internal/streamio"

	"github.com/asticode/go-astiav"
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
	inputURL := ""
	if r.SC != nil {
		inputURL = r.SC.InputURL
	}
	sanitizedInputURL := logging.RedactURLCredentials(inputURL)
	inputPacer := newInputPacer(inputURL)

	pkt := astiav.AllocPacket()
	if pkt == nil {
		return fmt.Errorf("alloc packet failed")
	}
	defer func() {
		pkt.Free()
		r.stopWriters()
	}()

	r.setState(StateRunning)
	supervisor := newReconnectSupervisor(r, &inputPacer, sanitizedInputURL)
	lastSuccessfulReadAt := time.Now()

readLoop:
	for {
		supervisor.tick(time.Now())

		select {
		case <-r.Done:
			goto flush
		default:
		}

		if reconnectReason, hardRequested, ok := r.popReconnectRequest(); ok {
			if !supervisor.performReconnect(
				"request",
				reconnectReason,
				"reconnected after forced reconnect",
				reconnectReason,
				hardRequested,
				nil,
			) {
				goto flush
			}
			lastSuccessfulReadAt = time.Now()
			continue readLoop
		}

		if r.IFC == nil {
			if !supervisor.performReconnect(
				"input-missing",
				"input context is nil",
				"reconnected after missing input",
				"input context is nil",
				false,
				nil,
			) {
				goto flush
			}
			lastSuccessfulReadAt = time.Now()
			continue readLoop
		}

		readErr := r.IFC.ReadFrame(pkt)
		if readErr != nil {
			pkt.Unref()
			if errors.Is(readErr, astiav.ErrEagain) {
				continue readLoop
			}
			idle := time.Since(lastSuccessfulReadAt)
			if shouldSoftReopenHTTPReadError(inputURL, r.SC != nil && r.SC.EnableRTSP, readErr) {
				logging.Debugf(
					"ReadFrame reached HTTP EOF (uid:%s): %v idle=%.3fs - soft input reopen",
					r.SC.StreamUID,
					readErr,
					idle.Seconds(),
				)
				if !supervisor.performSoftInputReopen("read-frame-eof", readErr.Error()) {
					goto flush
				}
				lastSuccessfulReadAt = time.Now()
				continue readLoop
			}
			logging.Warnf(
				"ReadFrame failed (uid:%s): %v idle=%.3fs active_transport=%s preferred_transport=%s - attempting reconnect",
				r.SC.StreamUID,
				readErr,
				idle.Seconds(),
				reconnectTransportLabel(r.ActiveRTSPTransport),
				reconnectTransportLabel(r.PreferredRTSPTransport),
			)
			if !supervisor.performReconnect(
				"read-frame-failure",
				readErr.Error(),
				"reconnected",
				"read frame failure",
				false,
				nil,
			) {
				goto flush
			}
			lastSuccessfulReadAt = time.Now()
			continue readLoop
		}
		lastSuccessfulReadAt = time.Now()

		s, dropPacket, reconnectReason := r.lookupOrRecoverStreamState(pkt.StreamIndex(), time.Now())
		if reconnectReason != "" {
			pkt.Unref()
			r.RequestInputReconnect(reconnectReason)
			continue
		}
		if dropPacket || s == nil {
			pkt.Unref()
			continue
		}
		if delay := inputPacer.delayForPacket(pkt, s, time.Now()); delay > 0 {
			if !sleepOrDone(r.Done, delay) {
				pkt.Unref()
				goto flush
			}
		}

		r.StreamsMu.Lock()
		s = r.Streams[pkt.StreamIndex()]
		var changed bool
		var pending bool
		var oldMedia astiav.MediaType
		var oldCodec astiav.CodecID
		var newMedia astiav.MediaType
		var newCodec astiav.CodecID
		if s != nil {
			changed, pending, oldMedia, oldCodec, newMedia, newCodec = streamhls.RefreshStreamStateFromInput(s)
		}
		r.StreamsMu.Unlock()
		if s == nil {
			s, dropPacket, reconnectReason = r.lookupOrRecoverStreamState(pkt.StreamIndex(), time.Now())
			if reconnectReason != "" {
				pkt.Unref()
				r.RequestInputReconnect(reconnectReason)
				continue
			}
			if dropPacket || s == nil {
				pkt.Unref()
				continue
			}

			r.StreamsMu.Lock()
			s = r.Streams[pkt.StreamIndex()]
			if s != nil {
				changed, pending, oldMedia, oldCodec, newMedia, newCodec = streamhls.RefreshStreamStateFromInput(s)
			}
			r.StreamsMu.Unlock()
			if s == nil {
				pkt.Unref()
				continue
			}
		}

		if changed {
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

		var err error
		if s.BSFCtx != nil {
			err = filterBitStream(pkt, s, r.SegState, r.SC, r)
		} else {
			err = dispatchFilteredPacket(pkt, s, r.SegState, r)
		}

		if err != nil {
			pkt.Unref()
			logging.Errorf("processing error (uid:%s): %v - attempting reconnect", r.SC.StreamUID, err)
			if !supervisor.performReconnect(
				"packet-processing-failure",
				err.Error(),
				"reconnected after processing error",
				"packet processing failure",
				false,
				func() {
					r.withHLSWriteLock(func() {
						if r.SegState != nil {
							finalizeOrAbortSegment(r.SegState, r.SC, false)
						}
					})
					for _, h := range r.Handlers {
						h.Flush(r)
					}
				},
			) {
				goto flush
			}
			lastSuccessfulReadAt = time.Now()
			continue readLoop
		}

		pkt.Unref()
	}

flush:
	r.setState(StateStopping)
	r.stopWriters()
	r.WritersWG.Wait()
	r.CleanupStreamRunnerResources()
	logging.Infof("stream stopped cleanly (uid: %s)", r.SC.StreamUID)
	return nil
}

func (r *StreamRunner) stopWriters() {
	if r == nil {
		return
	}
	r.WriterStopOnce.Do(func() {
		if r.RTSPStop != nil {
			close(r.RTSPStop)
		}
		if r.HLSStop != nil {
			close(r.HLSStop)
		}
	})
}

func reconnectTransportLabel(raw string) string {
	normalized := streamio.NormalizeRTSPTransport(raw)
	if normalized != "" {
		return normalized
	}
	return "none"
}
