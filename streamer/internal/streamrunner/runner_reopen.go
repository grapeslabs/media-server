package streamrunner

import (
	"fmt"

	"videostream/internal/logging"
	"videostream/internal/streamio"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
)

func (r *StreamRunner) reopenInput(inputPacer *inputPacer, sanitizedInputURL string) error {
	runtimeContainer := r.runtimeContainer()
	previousInputProfile := r.lastKnownInputProfile()
	previousOutputSig := r.lastKnownOutputSignature()
	preferredTransport := r.PreferredRTSPTransport
	if preferredTransport == "" {
		preferredTransport = runtimeContainer.defaultRTSPTransportForInput(r.SC.InputURL)
		r.PreferredRTSPTransport = preferredTransport
	}
	ifc, selectedTransport, openStats, err := runtimeContainer.openInputWithFallback(r.SC.InputURL, preferredTransport)
	if err != nil {
		return fmt.Errorf("reopen input %s: %w", sanitizedInputURL, err)
	}
	logInputOpenStats(r.SC.StreamUID, "reopen input", openStats)
	runtimeContainer.registerFormatContext(ifc, r.SC.StreamUID)
	runtimeContainer.registerFormatContextRunner(ifc, r)
	if selectedTransport != "" {
		prevTransport := streamio.NormalizeRTSPTransport(r.ActiveRTSPTransport)
		if prevTransport != "" && prevTransport != selectedTransport {
			logging.Warnf("RTSP transport switched after reconnect (uid:%s): %s -> %s", r.SC.StreamUID, prevTransport, selectedTransport)
		}
		r.ActiveRTSPTransport = selectedTransport
		logging.Infof(
			"RTSP input reopened (uid:%s): active_transport=%s preferred_transport=%s read_timeout_us=%s",
			r.SC.StreamUID,
			reconnectTransportLabel(r.ActiveRTSPTransport),
			reconnectTransportLabel(r.PreferredRTSPTransport),
			streamio.CurrentRTSPReadTimeoutUS(),
		)
	} else {
		r.ActiveRTSPTransport = ""
	}

	newStreams := make(map[int]*StreamState)
	for _, is := range ifc.Streams() {
		mt := is.CodecParameters().MediaType()
		if mt != astiav.MediaTypeVideo && mt != astiav.MediaTypeAudio {
			continue
		}
		newStreams[is.Index()] = &StreamState{
			InputStream:       is,
			CachedMediaType:   mt,
			CachedCodecID:     is.CodecParameters().CodecID(),
			CachedTimeBase:    is.TimeBase(),
			SeenKeyFrame:      false,
			LastPts:           -1,
			LastRTSPPlayEpoch: 0,
			SentInitNALUs:     false,
		}
	}
	for _, ss := range newStreams {
		sanitizeVideoStreamStateMetadata(ss, r.SC.StreamUID, previousInputProfile)
		if err := initBSF(ss); err != nil {
			for _, s := range newStreams {
				s.Close()
			}
			runtimeContainer.closeInput(ifc)
			return fmt.Errorf("reopen init bsf: %w", err)
		}
	}
	currentInputProfile := snapshotInputProfileWithWeakHints(ifc, newStreams)
	if err := validateRecoverableInputProfile(currentInputProfile); err != nil {
		runtimeContainer.closeInput(ifc)
		return fmt.Errorf("reopen input %s: %w", sanitizedInputURL, err)
	}
	primeTranscodeOverrides(r.SC, newStreams)
	currentOutputSig := outputSignatureFromStreamStates(newStreams)
	profileTransition := classifyInputProfileTransition(previousInputProfile, previousOutputSig, currentInputProfile, currentOutputSig)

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
					runtimeContainer.closeInput(ifc)
					return fmt.Errorf("reopen gstreamOriginal initialize: %w", err)
				}
				if err := streamio.BindRTPEncoders(newStreams, gstreamOriginal, ifc, r.SC, false); err != nil {
					gstreamOriginal.Close()
					for _, s := range newStreams {
						s.Close()
					}
					runtimeContainer.closeInput(ifc)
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
					runtimeContainer.closeInput(ifc)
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
					runtimeContainer.closeInput(ifc)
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
	r.updateKnownProfiles(currentInputProfile, currentOutputSig)
	r.setInputProfileTransition(profileTransition)

	r.StreamsMu.Lock()
	r.Streams = nil
	r.Streams = newStreams
	r.Generation.Add(1)
	r.StreamsMu.Unlock()

	r.SwapPrimaryStream(gstreamOriginal)
	r.SwapTranscodeStream(gstreamTranscode)
	r.resetSegmentStateForReconnect()
	r.startUnknownStreamGraceWindow()
	if inputPacer != nil {
		inputPacer.reset()
	}
	if profileTransition != nil {
		logging.Infof("%s (uid:%s): %s",
			profileTransition.ReopenLogLabel(),
			r.SC.StreamUID,
			profileTransition.Summary(),
		)
	}
	return nil
}
