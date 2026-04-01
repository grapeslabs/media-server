package streamrunner

import (
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/streamhls"
	"videostream/internal/streamio"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
)

const (
	forcedReconnectEscalationAfter = 3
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

	reopenInput := func() error {
		preferredTransport := r.PreferredRTSPTransport
		if preferredTransport == "" {
			preferredTransport = streamio.DefaultRTSPTransportForInput(r.SC.InputURL)
		}
		ifc, selectedTransport, err := streamio.OpenInputWithFallback(r.SC.InputURL, preferredTransport)
		if err != nil {
			return fmt.Errorf("reopen input %s: %w", r.SC.InputURL, err)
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
					r.Handler.AddStream(r.SC.MountPath, gstreamOriginal, r.SC.StreamUID)
					logging.Debugf("RTSP: re-added stream for mount: /%s (uid: %s)", r.SC.MountPath, r.SC.StreamUID)
					if err := streamio.BindRTPEncoders(newStreams, gstreamOriginal, ifc, r.SC, false); err != nil {
						r.Handler.RemoveStream(r.SC.MountPath)
						gstreamOriginal.Close()
						for _, s := range newStreams {
							s.Close()
						}
						closeFFmpegInput(ifc)
						return fmt.Errorf("reopen bind rtp encoders original: %w", err)
					}
				}
				if r.SC.TranscodeMountPath != "" && (r.SC.TranscodeVideoCodec != "" || r.SC.TranscodeAudioCodec != "") {
					desc := streamio.BuildDescription(ifc, r.SC, true)
					gstreamTranscode = &gortsplib.ServerStream{
						Server: r.Server,
						Desc:   desc,
					}
					if err := gstreamTranscode.Initialize(); err != nil {
						if gstreamOriginal != nil {
							r.Handler.RemoveStream(r.SC.MountPath)
							gstreamOriginal.Close()
						}
						for _, s := range newStreams {
							s.Close()
						}
						closeFFmpegInput(ifc)
						return fmt.Errorf("reopen gstreamTranscode initialize: %w", err)
					}
					r.Handler.AddStream(r.SC.TranscodeMountPath, gstreamTranscode, r.SC.StreamUID)
					logging.Debugf("RTSP: re-added transcode stream for mount: /%s (uid: %s)", r.SC.TranscodeMountPath, r.SC.StreamUID)
					if err := streamio.BindRTPEncoders(newStreams, gstreamTranscode, ifc, r.SC, true); err != nil {
						r.Handler.RemoveStream(r.SC.TranscodeMountPath)
						gstreamTranscode.Close()
						if gstreamOriginal != nil {
							r.Handler.RemoveStream(r.SC.MountPath)
							gstreamOriginal.Close()
						}
						for _, s := range newStreams {
							s.Close()
						}
						closeFFmpegInput(ifc)
						return fmt.Errorf("reopen bind rtp encoders transcode: %w", err)
					}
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

		r.GStream = nil
		r.GStreamTranscode = nil
		r.GStream = gstreamOriginal
		r.GStreamTranscode = gstreamTranscode
		if r.SegState != nil {
			r.HLSWriteMu.Lock()
			// Force close of current segment to prevent corruption (mixing old/new stream params)
			hlswriter.CloseCurrentSegment(r.SegState, r.SC, 0)
			wasPending := r.SegState.PendingDiscontinuity
			if !wasPending {
				r.SegState.BaseWallTime = time.Time{}
				r.SegState.BasePTS = 0
				r.SegState.DiscontinuityResetDone = false
				logging.Debugf("HLS wall-clock base reset scheduled after reconnect (uid:%s)", r.SC.StreamUID)
				r.SegState.CodecOverride = nil
				r.SegState.ExtraDataOverride = nil
				r.SegState.LastParamHash = nil
			}
			r.SegState.PendingDiscontinuity = true
			hlswriter.MarkTimelineDiscontinuity(r.SegState)
			r.SegState.LastPtsUnits = nil
			r.SegState.LastMuxerDts = nil
			r.SegState.LastMuxerPts = nil
			r.SegState.LastVideoSec = 0
			r.SegState.LastAudioSec = 0
			r.SegState.AVSyncOffsetSec = 0
			r.SegState.AVSyncReady = false
			r.SegState.OutStreamMedia = nil
			r.SegState.SegmentVideoPkts = 0
			r.SegState.SegmentAudioPkts = 0
			r.SegState.SegmentFirstVideo = 0
			r.SegState.SegmentLastVideo = 0
			r.SegState.SegmentFirstAudio = 0
			r.SegState.SegmentLastAudio = 0
			r.SegState.PendingAudioSwitchTransition = false
			r.SegState.PendingAudioSwitchRollback = false
			r.SegState.SegmentTransitionAudioSwitch = false
			r.SegState.SegmentTransitionRollback = false
			r.SegState.SegmentEndedByAudioSwitch = false
			r.SegState.SegmentAudioTimingDiscontinuity = false
			r.SegState.SegmentAudioValidPackets = nil
			r.SegState.SegmentAudioInvalidPackets = nil
			hlswriter.ClearPacketFreshnessState(r.SegState)
			r.SegState.InvalidAVDropStreak = 0
			r.SegState.LastInvalidAVDrop = time.Time{}
			r.SegState.CorruptInputStreak = 0
			r.SegState.LastCorruptInputAt = time.Time{}
			r.SegState.LastCorruptInputLog = time.Time{}
			r.SegState.LastCorruptInputMedia = 0
			r.SegState.LastCorruptInputStream = 0
			r.SegState.NeedInputReconnect = false
			r.SegState.NeedInputReconnectInfo = ""
			r.SegState.WaitingForAudioSync = false
			r.SegState.WaitingAudioSince = time.Time{}
			r.SegState.WaitingForKeyframe = false
			r.SegState.WaitingKeyframeSince = time.Time{}
			r.SegState.PendingKeyPTS = 0
			r.SegState.VideoTimeShiftSec = 0
			r.SegState.VideoConfigWaitSince = time.Time{}
			r.SegState.StartupWaitSince = time.Time{}
			r.SegState.LastStartupWarn = time.Time{}
			r.SegState.MuxWriteErrStreak = 0
			r.SegState.LastMuxWriteErrLog = time.Time{}
			hlswriter.ReleasePendingBuffers(r.SegState)
			hlswriter.ClearPacketFreshnessState(r.SegState)
			r.HLSWriteMu.Unlock()
		}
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

	backoff := time.Second
	lastConnectTime := time.Now()
	consecutiveForcedReconnects := 0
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
		r.HLSWriteMu.Lock()
		r.SegState = &hlswriter.SegmentState{}
		r.HLSWriteMu.Unlock()
		r.LastReconnectReqNs.Store(0)
		backoff = time.Second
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
		} else {
			consecutiveForcedReconnects = 0
		}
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
			if awaitingRecoveryProgress || consecutiveForcedReconnects > 0 {
				awaitingRecoveryProgress = false
				recoveryProgressDeadline = time.Time{}
				consecutiveForcedReconnects = 0
				logging.Infof("recovery stabilized (uid:%s): completed segment observed", r.SC.StreamUID)
			}
		}
		if awaitingRecoveryProgress && !recoveryProgressDeadline.IsZero() && now.After(recoveryProgressDeadline) {
			reason := fmt.Sprintf("no completed segment for %.0fs after reconnect attempt=%d", recoveryProgressTimeout.Seconds(), consecutiveForcedReconnects)
			if consecutiveForcedReconnects >= forcedReconnectEscalationAfter {
				r.RequestInputReconnectHard(reason)
			} else {
				r.RequestInputReconnect(reason)
			}
			awaitingRecoveryProgress = false
			recoveryProgressDeadline = time.Time{}
		}
	}

readLoop:
	for {
		now := time.Now()
		if nextRecoveryCheck.IsZero() || !now.Before(nextRecoveryCheck) {
			observeRecoveryProgress(now)
			nextRecoveryCheck = now.Add(time.Second)
		}

		select {
		case <-r.Done:
			goto flush
		default:
		}

		if reconnectReason, hardRequested, ok := r.popReconnectRequest(); ok {
			consecutiveForcedReconnects++
			hardReconnect := hardRequested || consecutiveForcedReconnects >= forcedReconnectEscalationAfter

			if hardReconnect {
				logging.Warnf("forcing HARD reconnect (uid:%s): failed recoveries=%d reason=%s", r.SC.StreamUID, consecutiveForcedReconnects, reconnectReason)
			}
			logging.Warnf("forcing reconnect by request (uid:%s): %s", r.SC.StreamUID, reconnectReason)
			atomic.StoreInt32(&r.State, StateReconnecting)
			r.CleanupStreamRunnerResources()
			maybeTrimAfterReconnect(r.SC.StreamUID, reconnectReason)
			if hardReconnect {
				applyHardReconnectReset()
			}
			if time.Since(lastConnectTime) > 60*time.Second {
				backoff = time.Second
			}

			for {
				select {
				case <-r.Done:
					goto flush
				default:
				}
				if err2 := reopenInput(); err2 != nil {
					logging.Warnf("reopenInput failed (uid:%s): %v - retrying in %s", r.SC.StreamUID, err2, backoff)
					if !sleepOrDone(r.Done, backoff) {
						goto flush
					}
					if backoff < 3600*time.Second {
						backoff *= 2
						if backoff > 3600*time.Second {
							backoff = 3600 * time.Second
						}
					}
					continue
				}
				logging.Infof("reconnected after forced reconnect (uid:%s)", r.SC.StreamUID)
				atomic.StoreInt32(&r.State, StateRunning)
				lastConnectTime = time.Now()
				markReconnectSuccess(lastConnectTime)
				continue readLoop
			}
		}

		if r.IFC == nil {
			if err := reopenInput(); err != nil {
				logging.Warnf("reopenInput failed (uid:%s): %v - retrying in %s", r.SC.StreamUID, err, backoff)
				if !sleepOrDone(r.Done, backoff) {
					goto flush
				}
				if backoff < 3600*time.Second {
					backoff *= 2
					if backoff > 3600*time.Second {
						backoff = 3600 * time.Second
					}
				}
				continue
			}
			atomic.StoreInt32(&r.State, StateRunning)
			lastConnectTime = time.Now()
			continue
		}

		if err := r.IFC.ReadFrame(pkt); err != nil {
			pkt.Unref()
			if streamio.ShouldSwitchRTSPToUDP(r.ActiveRTSPTransport, err) && streamio.NormalizeRTSPTransport(r.PreferredRTSPTransport) != "udp" {
				r.PreferredRTSPTransport = "udp"
				logging.Warnf("switching RTSP reconnect preference to UDP after TCP read timeout (uid:%s)", r.SC.StreamUID)
			}
			logging.Warnf("ReadFrame failed (uid:%s): %v - attempting reconnect", r.SC.StreamUID, err)
			consecutiveForcedReconnects++
			hardReconnect := consecutiveForcedReconnects >= forcedReconnectEscalationAfter
			if hardReconnect {
				logging.Warnf("forcing HARD reconnect after read failure (uid:%s): failed recoveries=%d", r.SC.StreamUID, consecutiveForcedReconnects)
			}

			atomic.StoreInt32(&r.State, StateReconnecting)
			r.CleanupStreamRunnerResources()
			maybeTrimAfterReconnect(r.SC.StreamUID, "read frame failure")
			if hardReconnect {
				applyHardReconnectReset()
			}
			if time.Since(lastConnectTime) > 60*time.Second {
				backoff = time.Second
			}

			for {
				select {
				case <-r.Done:
					goto flush
				default:
				}
				if err2 := reopenInput(); err2 != nil {
					logging.Warnf("reopenInput failed (uid:%s): %v - retrying in %s", r.SC.StreamUID, err2, backoff)
					if !sleepOrDone(r.Done, backoff) {
						goto flush
					}
					if backoff < 3600*time.Second {
						backoff *= 2
						if backoff > 3600*time.Second {
							backoff = 3600 * time.Second
						}
					}
					continue
				}
				logging.Infof("reconnected (uid:%s)", r.SC.StreamUID)
				atomic.StoreInt32(&r.State, StateRunning)
				lastConnectTime = time.Now()
				markReconnectSuccess(lastConnectTime)
				continue readLoop
			}
		}

		s, ok := r.Streams[pkt.StreamIndex()]
		if !ok || s == nil {
			pkt.Unref()
			r.RequestInputReconnect(fmt.Sprintf("unknown stream index: %d", pkt.StreamIndex()))
			continue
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
				r.HLSWriteMu.Lock()
				if r.SegState != nil {
					streamhls.MarkAudioCodecSwitchTransition(r.SegState, s.InputStream.Index(), oldCodec, newCodec, time.Now())
					if r.SegState.Ctx != nil {
						r.SegState.SegmentEndedByAudioSwitch = true
					}
				}
				r.HLSWriteMu.Unlock()
			}

			waitForKeyframe := streamhls.HasVideoInStreams(r.Streams)
			r.markHLSDiscontinuity(waitForKeyframe, changeReason)

			r.HLSWriteMu.Lock()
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
			r.HLSWriteMu.Unlock()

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
			err = filterBitStream(pkt, s, r.Streams, r.GStream, r.SegState, r.SC, r)
		} else {
			err = cb(pkt)
		}

		if err != nil {
			pkt.Unref()
			logging.Errorf("processing error (uid:%s): %v - attempting reconnect", r.SC.StreamUID, err)
			consecutiveForcedReconnects++
			hardReconnect := consecutiveForcedReconnects >= forcedReconnectEscalationAfter
			if hardReconnect {
				logging.Warnf("forcing HARD reconnect after processing error (uid:%s): failed recoveries=%d", r.SC.StreamUID, consecutiveForcedReconnects)
			}

			atomic.StoreInt32(&r.State, StateReconnecting)

			if time.Since(lastConnectTime) > 60*time.Second {
				backoff = time.Second
			}

			if r.SegState != nil {
				r.HLSWriteMu.Lock()
				closeOrAbortSegment(r.SegState, r.SC)
				r.HLSWriteMu.Unlock()
			}

			for _, h := range r.Handlers {
				h.Flush(r)
			}

			r.CleanupStreamRunnerResources()
			maybeTrimAfterReconnect(r.SC.StreamUID, "packet processing failure")
			if hardReconnect {
				applyHardReconnectReset()
			}

			for {
				select {
				case <-r.Done:
					goto flush
				default:
				}
				if err2 := reopenInput(); err2 != nil {
					logging.Warnf("reopenInput failed (uid:%s): %v - retrying in %s", r.SC.StreamUID, err2, backoff)
					if !sleepOrDone(r.Done, backoff) {
						goto flush
					}
					if backoff < 3600*time.Second {
						backoff *= 2
						if backoff > 3600*time.Second {
							backoff = 3600 * time.Second
						}
					}
					continue
				}
				logging.Infof("reconnected after processing error (uid:%s)", r.SC.StreamUID)
				atomic.StoreInt32(&r.State, StateRunning)
				lastConnectTime = time.Now()
				markReconnectSuccess(lastConnectTime)

				continue readLoop
			}
		}

		pkt.Unref()
	}

flush:

	atomic.StoreInt32(&r.State, StateStopping)

	r.CleanupStreamRunnerResources()

	logging.Infof("stream stopped cleanly (uid: %s)", r.SC.StreamUID)
	return nil
}
