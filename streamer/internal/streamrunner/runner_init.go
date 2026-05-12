package streamrunner

import (
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/config"
	"videostream/internal/hlsarchive"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/mediaaudio"
	"videostream/internal/rtsp"
	"videostream/internal/streamio"
	runnerhls "videostream/internal/streamrunner/hls"
	runnerrtsp "videostream/internal/streamrunner/rtsp"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
)

const (
	// Keep queue bounded while still allowing short I/O stalls without immediate packet shedding.
	hlsPacketQueueCapacity = 480
	// Decouple RTSP proxy output from the input read loop.
	rtspPacketQueueCapacity = 480
)

func previousVideoTrackForStream(previous inputProfileSnapshot, index int, codec astiav.CodecID) (inputProfileTrack, bool) {
	for _, track := range previous.VideoTracks {
		if track.Index == index && track.CodecID == codec {
			return track, true
		}
	}
	for _, track := range previous.VideoTracks {
		if track.CodecID == codec {
			return track, true
		}
	}
	return inputProfileTrack{}, false
}

func sanitizeVideoStreamStateMetadata(ss *StreamState, uid string, previous inputProfileSnapshot) {
	if ss == nil || ss.InputStream == nil || ss.InputStream.CodecParameters() == nil {
		return
	}
	cp := ss.InputStream.CodecParameters()
	if cp.MediaType() != astiav.MediaTypeVideo {
		return
	}

	fr := ss.InputStream.AvgFrameRate()
	fps := float64(fr.Num()) / float64(fr.Den())
	if fps > 999 || fps <= 0 || math.IsNaN(fps) || math.IsInf(fps, 0) {
		logging.Debugf("fixing insane fps %.2f to 30 (uid:%s idx:%d)", fps, uid, ss.InputStream.Index())
		ss.InputStream.SetAvgFrameRate(astiav.NewRational(30, 1))
		ss.InputStream.SetRFrameRate(astiav.NewRational(30, 1))
		ss.FrameRateSanitized = true
	}

	if cp.Width() > 0 && cp.Height() > 0 {
		return
	}
	prev, ok := previousVideoTrackForStream(previous, ss.InputStream.Index(), cp.CodecID())
	if !ok || prev.Width <= 0 || prev.Height <= 0 {
		return
	}
	logging.Debugf(
		"retaining known video geometry on reopen (uid:%s idx:%d): %dx%d",
		uid,
		ss.InputStream.Index(),
		prev.Width,
		prev.Height,
	)
	cp.SetWidth(prev.Width)
	cp.SetHeight(prev.Height)
}

var ffmpegLogCallbackOnce sync.Once

func ensureFFmpegLogCallbackInstalled() {
	ffmpegLogCallbackOnce.Do(func() {
		astiav.SetLogLevel(astiav.LogLevelError)
		astiav.SetLogCallback(func(c astiav.Classer, l astiav.LogLevel, fmtstr, msg string) {
			if l > astiav.LogLevelError {
				return
			}
			src := ffmpegSourceLabel(c)
			uid := ""
			if r := ffmpegRunnerForClasser(c); r != nil && r.SC != nil {
				uid = r.SC.StreamUID
			}
			if uid == "" && strings.HasPrefix(src, "uid:") {
				uid = strings.TrimPrefix(src, "uid:")
				if i := strings.IndexByte(uid, ' '); i >= 0 {
					uid = uid[:i]
				}
			}
			if isFFmpegBadCseq(msg) {
				if r := ffmpegRunnerForClasser(c); r != nil {
					noteFFmpegBadCseq(r, time.Now())
				}
			}
			if shouldLogFFmpegMessage(uid, src, msg) {
				if src != "" {
					logging.Warnf("ffmpeg[%s]: %s", src, msg)
				} else {
					logging.Warnf("ffmpeg: %s", msg)
				}
			}
		})
	})
}

// archiveCleanupLoop periodically triggers archive cleanup in a separate goroutine.
func archiveCleanupLoop(done <-chan struct{}, sc *config.StreamConfig, depthHours int) {
	if depthHours <= 0 || sc == nil || sc.OutputDir == "" {
		return
	}

	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			hlsarchive.CleanupArchive(sc, depthHours)
		}
	}
}

// creates and initializes a new StreamRunner.
func NewStreamRunner(sc *config.StreamConfig, server *gortsplib.Server, handler *rtsp.ServerHandler, done chan struct{}) (*StreamRunner, error) {
	if sc == nil {
		return nil, fmt.Errorf("stream config is nil")
	}
	runtimeContainer := defaultRunnerRuntimeContainer()
	normalized := config.NormalizedRuntimeStreamConfig(*sc)
	sc = &normalized

	if sc != nil && sc.EnableHLS && sc.OutputDir != "" {
		if err := os.MkdirAll(sc.OutputDir, 0755); err != nil {
			return nil, fmt.Errorf("create output_dir %s: %w", sc.OutputDir, err)
		}
	}
	preferredRTSPTransport := ""
	if sc != nil {
		preferredRTSPTransport = runtimeContainer.defaultRTSPTransportForInput(sc.InputURL)
	}

	ifc, streams, gstreamOriginal, gstreamTranscode, segState, selectedRTSPTransport, err := initStream(sc, server, handler, runtimeContainer)
	if err != nil {
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf("initial stream init failed (uid:%s): %v; starting in deferred reconnect mode", uid, err)
		ifc = nil
		streams = make(map[int]*StreamState)
		gstreamOriginal = nil
		gstreamTranscode = nil
		if sc != nil && sc.EnableHLS {
			segState = &hlswriter.SegmentState{}
		} else {
			segState = nil
		}
	}

	var idx *archiveindex.Store
	if sc.EnableHLS && strings.TrimSpace(sc.OutputDir) != "" {
		idx, err = archiveindex.Acquire(sc.OutputDir)
		if err != nil {
			return nil, fmt.Errorf("open archive index for stream %s: %w", sc.StreamUID, err)
		}
		if segState != nil {
			segState.ArchiveIndex = idx
		}
	}
	if segState != nil {
		segState.DurabilitySync = hlswriter.NewDurabilitySyncer(sc)
	}

	runner := &StreamRunner{
		runtime:                runtimeContainer,
		IFC:                    ifc,
		Streams:                streams,
		GStream:                gstreamOriginal,
		GStreamTranscode:       gstreamTranscode,
		PreferredRTSPTransport: preferredRTSPTransport,
		ActiveRTSPTransport:    selectedRTSPTransport,
		Server:                 server,
		SegState:               segState,
		Done:                   done,
		SC:                     sc,
		ArchiveIndex:           idx,
		Handler:                handler,
		Finished:               make(chan struct{}),
		Handlers:               nil,
		HLSChan:                make(chan PacketWithGen, hlsPacketQueueCapacity),
		HLSStop:                make(chan struct{}),
		RTSPChan:               make(chan runnerrtsp.PacketWithGen, rtspPacketQueueCapacity),
		RTSPStop:               make(chan struct{}),
	}
	if runner.IFC != nil {
		runner.startUnknownStreamGraceWindow()
		runner.updateKnownProfiles(
			snapshotInputProfileWithWeakHints(runner.IFC, runner.Streams),
			outputSignatureFromStreamStates(runner.Streams),
		)
	}
	if runner.IFC != nil {
		runtimeContainer.registerFormatContextRunner(runner.IFC, runner)
	}
	runner.HLSWriterProgressNs.Store(time.Now().UnixNano())

	go runner.hlsWriter()
	if sc.EnableRTSP {
		go runner.rtspWriter()
	}

	if sc.EnableHLS {
		go runnerhls.RunWatchdog(runner)
		logging.Infof("HLS watchdog started for stream uid:%s", sc.StreamUID)
	}

	if sc.EnableHLS && sc.ArchiveDisabled && sc.ArchiveDepthHours > 0 {
		logging.Infof("archive disabled for stream uid:%s (archive_depth_hours=%d ignored)", sc.StreamUID, sc.ArchiveDepthHours)
	}

	if sc.EnableHLS && sc.ArchiveDepthHours > 0 && !sc.ArchiveDisabled {
		go archiveCleanupLoop(done, sc, sc.ArchiveDepthHours)
		logging.Infof("archive cleanup loop started for stream uid:%s (depth %d hours)", sc.StreamUID, sc.ArchiveDepthHours)
	}

	return runner, nil
}

// opens the input RTSP stream and initializes internal state.
func initStream(sc *config.StreamConfig, server *gortsplib.Server, handler *rtsp.ServerHandler, runtimeContainer runnerRuntimeContainer) (
	*astiav.FormatContext, map[int]*StreamState, *gortsplib.ServerStream, *gortsplib.ServerStream, *hlswriter.SegmentState, string, error,
) {
	streamUID := ""
	inputURL := ""
	if sc != nil {
		streamUID = sc.StreamUID
		inputURL = sc.InputURL
	}
	sanitizedInputURL := logging.RedactURLCredentials(inputURL)
	ensureFFmpegLogCallbackInstalled()

	preferredRTSPTransport := runtimeContainer.defaultRTSPTransportForInput(inputURL)
	ifc, activeRTSPTransport, openStats, err := runtimeContainer.openInputWithFallback(inputURL, preferredRTSPTransport)
	if err != nil {
		logging.Errorf("initStream failed (uid:%s): open input %s: %v", streamUID, sanitizedInputURL, err)
		return nil, nil, nil, nil, nil, "", fmt.Errorf("open input %s: %w", sanitizedInputURL, err)
	}
	logInputOpenStats(sc.StreamUID, "input opened", openStats)
	if activeRTSPTransport != "" {
		logging.Infof(
			"RTSP input opened (uid:%s): active_transport=%s preferred_transport=%s read_timeout_us=%s",
			sc.StreamUID,
			reconnectTransportLabel(activeRTSPTransport),
			reconnectTransportLabel(preferredRTSPTransport),
			streamio.CurrentRTSPReadTimeoutUS(),
		)
	}
	if sc != nil {
		runtimeContainer.registerFormatContext(ifc, sc.StreamUID)
	} else {
		runtimeContainer.registerFormatContext(ifc, "")
	}
	if activeRTSPTransport != "" && activeRTSPTransport != preferredRTSPTransport {
		logging.Warnf("initStream: RTSP transport fallback selected uid:%s transport=%s", sc.StreamUID, activeRTSPTransport)
	}

	streams := make(map[int]*StreamState)
	for _, is := range ifc.Streams() {
		mt := is.CodecParameters().MediaType()
		if mt != astiav.MediaTypeVideo && mt != astiav.MediaTypeAudio {
			continue
		}
		streams[is.Index()] = &StreamState{
			InputStream:     is,
			CachedMediaType: mt,
			CachedCodecID:   is.CodecParameters().CodecID(),
			CachedTimeBase:  is.TimeBase(),
			LastPts:         -1,
			SeenKeyFrame:    false,
		}
	}
	if err := validateRecoverableInputProfile(snapshotInputProfileFromFormatContext(ifc)); err != nil {
		runtimeContainer.closeInput(ifc)
		logging.Errorf("initStream failed (uid:%s): %v", streamUID, err)
		return nil, nil, nil, nil, nil, "", err
	}

	for _, ss := range streams {
		sanitizeVideoStreamStateMetadata(ss, sc.StreamUID, inputProfileSnapshot{})
		if err := initBSF(ss); err != nil {
			runtimeContainer.closeInput(ifc)
			logging.Errorf("initStream failed (uid:%s): init bsf: %v", streamUID, err)
			return nil, nil, nil, nil, nil, "", fmt.Errorf("init bsf: %w", err)
		}
	}

	primeTranscodeOverrides(sc, streams)

	var gstreamOriginal *gortsplib.ServerStream
	var gstreamTranscode *gortsplib.ServerStream

	if sc.EnableRTSP {
		if sc.MountPath != "" {
			desc := streamio.BuildDescription(ifc, sc, false)

			gstreamOriginal = &gortsplib.ServerStream{
				Server: server,
				Desc:   desc,
			}
			if err := gstreamOriginal.Initialize(); err != nil {
				runtimeContainer.closeInput(ifc)
				return nil, nil, nil, nil, nil, "", fmt.Errorf("gstreamOriginal initialize: %w", err)
			}

			if err := streamio.BindRTPEncoders(streams, gstreamOriginal, ifc, sc, false); err != nil {
				gstreamOriginal.Close()
				for _, s := range streams {
					if s.BSFCtx != nil {
						s.BSFCtx.Free()
						s.BSFCtx = nil
					}
					if s.BSFPkt != nil {
						s.BSFPkt.Unref()
						s.BSFPkt.Free()
						s.BSFPkt = nil
					}
				}
				runtimeContainer.closeInput(ifc)
				return nil, nil, nil, nil, nil, "", fmt.Errorf("bind rtp encoders original: %w", err)
			}

			handler.AddStream(sc.MountPath, gstreamOriginal, sc.StreamUID)
			logging.Infof("RTSP: added stream for mount: /%s (uid: %s)", sc.MountPath, sc.StreamUID)
		}

		if sc.TranscodeMountPath != "" && (sc.TranscodeVideoCodec != "" || sc.TranscodeAudioCodec != "") {
			desc := streamio.BuildDescription(ifc, sc, true)

			gstreamTranscode = &gortsplib.ServerStream{
				Server: server,
				Desc:   desc,
			}
			if err := gstreamTranscode.Initialize(); err != nil {
				if gstreamOriginal != nil {
					handler.RemoveStreamIfMatch(sc.MountPath, gstreamOriginal)
					gstreamOriginal.Close()
				}
				for _, s := range streams {
					if s.BSFCtx != nil {
						s.BSFCtx.Free()
						s.BSFCtx = nil
					}
					if s.BSFPkt != nil {
						s.BSFPkt.Unref()
						s.BSFPkt.Free()
						s.BSFPkt = nil
					}
				}
				runtimeContainer.closeInput(ifc)
				return nil, nil, nil, nil, nil, "", fmt.Errorf("gstreamTranscode initialize: %w", err)
			}

			if err := streamio.BindRTPEncoders(streams, gstreamTranscode, ifc, sc, true); err != nil {
				gstreamTranscode.Close()
				if gstreamOriginal != nil {
					handler.RemoveStreamIfMatch(sc.MountPath, gstreamOriginal)
					gstreamOriginal.Close()
				}
				for _, s := range streams {
					if s.BSFCtx != nil {
						s.BSFCtx.Free()
						s.BSFCtx = nil
					}
					if s.BSFPkt != nil {
						s.BSFPkt.Unref()
						s.BSFPkt.Free()
						s.BSFPkt = nil
					}
				}
				runtimeContainer.closeInput(ifc)
				return nil, nil, nil, nil, nil, "", fmt.Errorf("bind rtp encoders transcode: %w", err)
			}

			handler.AddStream(sc.TranscodeMountPath, gstreamTranscode, sc.StreamUID)
			logging.Infof("RTSP: added transcode stream for mount: /%s (uid: %s)", sc.TranscodeMountPath, sc.StreamUID)
		}
	}

	var segState *hlswriter.SegmentState
	if sc.EnableHLS {
		segState = &hlswriter.SegmentState{}
	}
	logging.Infof("starting stream: %s (hls: %t, rtsp: %t)", sanitizedInputURL, sc.EnableHLS, sc.EnableRTSP)
	return ifc, streams, gstreamOriginal, gstreamTranscode, segState, activeRTSPTransport, nil
}

func primeTranscodeOverrides(sc *config.StreamConfig, streams map[int]*StreamState) {
	if sc == nil || !sc.EnableHLS {
		return
	}
	for _, ss := range streams {
		if ss == nil {
			continue
		}
		target := resolveTargetCodecIDForStream(sc, ss)
		if target == 0 || target == ss.CachedCodecID {
			continue
		}
		ss.TranscodeCodecID = target
		if ss.CachedMediaType != astiav.MediaTypeAudio {
			continue
		}
		cp := ss.InputStream.CodecParameters()
		sr := 0
		layout := astiav.ChannelLayout{}
		if cp != nil {
			sr = int(cp.SampleRate())
			layout = cp.ChannelLayout()
		}
		if sr <= 0 {
			sr = 8000
		}
		if layout.Channels() <= 0 {
			layout = astiav.ChannelLayoutStereo
		}
		ss.TranscodeSampleRate = sr
		ss.TranscodeChannelLayout = layout
		if target == astiav.CodecIDAac {
			ch := int(layout.Channels())
			if ch <= 0 {
				ch = 1
			}
			if asc := mediaaudio.BuildAACAudioSpecificConfig(sr, ch); len(asc) > 0 {
				ss.TranscodeExtraData = make([]byte, len(asc))
				copy(ss.TranscodeExtraData, asc)
			}
		}
	}
}
