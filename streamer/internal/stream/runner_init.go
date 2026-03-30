package stream

import (
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"videostream/internal/config"
	"videostream/internal/hls"
	"videostream/internal/logging"
	"videostream/internal/rtsp"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
)

var (
	ffmpegLogMu   sync.Mutex
	ffmpegLogLast = map[string]time.Time{}
)

const (
	// Keep queue bounded while still allowing short I/O stalls without immediate packet shedding.
	hlsPacketQueueCapacity = 480
)

func shouldLogFFmpegMessage(streamUID string, sourceLabel string, msg string) bool {
	m := strings.TrimSpace(msg)
	if m == "" {
		return false
	}
	ml := strings.ToLower(m)
	key := ""
	if strings.Contains(ml, "could not find ref with poc") {
		key = "hevc_ref_poc_missing"
	} else if strings.Contains(ml, "error constructing the frame rps") {
		key = "hevc_rps_construct_error"
	} else if strings.Contains(ml, "non-existing pps") {
		key = "h264_pps_missing"
	} else if strings.Contains(ml, "sps_id") {
		key = "h264_sps_missing"
	} else if strings.Contains(ml, "no frame!") {
		key = "no_frame"
	} else if strings.Contains(ml, "illegal reordering_of_pic_nums_idc") {
		key = "h264_illegal_reordering_pic_nums"
	} else if strings.Contains(ml, "reference count") && strings.Contains(ml, "overflow") {
		key = "h264_reference_count_overflow"
	}
	if key != "" {
		if key == "h264_pps_missing" || key == "h264_sps_missing" || key == "no_frame" {
			return false
		}
		scopeKey := strings.TrimSpace(streamUID)
		if scopeKey == "" {
			scopeKey = "unknown"
		}
		if src := strings.TrimSpace(sourceLabel); src != "" {
			scopeKey += "|" + src
		}
		throttleKey := scopeKey + "|" + key

		ffmpegLogMu.Lock()
		defer ffmpegLogMu.Unlock()
		now := time.Now()
		last := ffmpegLogLast[throttleKey]
		limit := 2 * time.Second
		if strings.HasPrefix(key, "h264") || key == "no_frame" {
			limit = 5 * time.Second
		}
		if !last.IsZero() && now.Sub(last) < limit {
			return false
		}
		ffmpegLogLast[throttleKey] = now
		if len(ffmpegLogLast) > 4096 {
			cutoff := now.Add(-15 * time.Minute)
			for k, ts := range ffmpegLogLast {
				if ts.Before(cutoff) {
					delete(ffmpegLogLast, k)
				}
			}
		}
	}
	return true
}

// archiveCleanupLoop periodically triggers archive cleanup in a separate goroutine.
func archiveCleanupLoop(done <-chan struct{}, outputDir string, depthHours int) {
	if depthHours <= 0 || outputDir == "" {
		return
	}

	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			hls.CleanupArchive(outputDir, depthHours)
		}
	}
}

// creates and initializes a new StreamRunner.
func NewStreamRunner(sc *config.StreamConfig, server *gortsplib.Server, handler *rtsp.ServerHandler, done chan struct{}) (*StreamRunner, error) {
	if sc != nil && sc.EnableHLS && sc.OutputDir != "" {
		if err := os.MkdirAll(sc.OutputDir, 0755); err != nil {
			return nil, fmt.Errorf("create output_dir %s: %w", sc.OutputDir, err)
		}
	}
	preferredRTSPTransport := ""
	if sc != nil {
		preferredRTSPTransport = defaultRTSPTransportForInput(sc.InputURL)
	}

	ifc, streams, gstreamOriginal, gstreamTranscode, segState, selectedRTSPTransport, err := initStream(sc, server, handler)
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
			segState = &hls.SegmentState{}
		} else {
			segState = nil
		}
	}

	runner := &StreamRunner{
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
		Handler:                handler,
		Finished:               make(chan struct{}),
		Handlers:               nil,
		HLSChan:                make(chan PacketWithGen, hlsPacketQueueCapacity),
		HLSStop:                make(chan struct{}),
	}
	if runner.ActiveRTSPTransport != "" {
		runner.PreferredRTSPTransport = runner.ActiveRTSPTransport
	}
	runner.HLSWriterProgressNs.Store(time.Now().UnixNano())

	go runner.hlsWriter()

	if sc.EnableHLS {
		go runner.hlsWatchdog()
		logging.Infof("HLS watchdog started for stream uid:%s", sc.StreamUID)
	}

	if sc.EnableHLS && sc.ArchiveDepthHours > 0 {
		go archiveCleanupLoop(done, sc.OutputDir, sc.ArchiveDepthHours)
		logging.Infof("archive cleanup loop started for stream uid:%s (depth %d hours)", sc.StreamUID, sc.ArchiveDepthHours)
	}

	return runner, nil
}

// opens the input RTSP stream and initializes internal state.
func initStream(sc *config.StreamConfig, server *gortsplib.Server, handler *rtsp.ServerHandler) (
	*astiav.FormatContext, map[int]*StreamState, *gortsplib.ServerStream, *gortsplib.ServerStream, *hls.SegmentState, string, error,
) {
	astiav.SetLogLevel(astiav.LogLevelError)
	astiav.SetLogCallback(func(c astiav.Classer, l astiav.LogLevel, fmtstr, msg string) {
		if l <= astiav.LogLevelError {
			src := ffmpegSourceLabel(c)
			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}
			if shouldLogFFmpegMessage(uid, src, msg) {
				if src != "" {
					logging.Warnf("ffmpeg[%s]: %s", src, msg)
				} else {
					logging.Warnf("ffmpeg: %s", msg)
				}
			}
		}
	})

	preferredRTSPTransport := defaultRTSPTransportForInput(sc.InputURL)
	ifc, activeRTSPTransport, err := openInputWithFallback(sc.InputURL, preferredRTSPTransport)
	if err != nil {
		logging.Errorf("initStream failed: open input %s: %v", sc.InputURL, err)
		return nil, nil, nil, nil, nil, "", fmt.Errorf("open input %s: %w", sc.InputURL, err)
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

	for _, ss := range streams {
		if ss.InputStream.CodecParameters().MediaType() == astiav.MediaTypeVideo {
			fr := ss.InputStream.AvgFrameRate()
			fps := float64(fr.Num()) / float64(fr.Den())
			if fps > 999 || fps <= 0 || math.IsNaN(fps) || math.IsInf(fps, 0) {
				logging.Warnf("fixing insane fps %.2f to 30 (uid:%s idx:%d)", fps, sc.StreamUID, ss.InputStream.Index())
				ss.InputStream.SetAvgFrameRate(astiav.NewRational(30, 1))
				ss.InputStream.SetRFrameRate(astiav.NewRational(30, 1))
			}
		}
		if err := initBSF(ss); err != nil {
			ifc.CloseInput()
			ifc.Free()
			logging.Errorf("initStream failed: init bsf: %v", err)
			return nil, nil, nil, nil, nil, "", fmt.Errorf("init bsf: %w", err)
		}
	}

	primeTranscodeOverrides(sc, streams)

	var gstreamOriginal *gortsplib.ServerStream
	var gstreamTranscode *gortsplib.ServerStream

	if sc.EnableRTSP {
		if sc.MountPath != "" {
			desc := buildDescription(ifc, sc, false)

			gstreamOriginal = &gortsplib.ServerStream{
				Server: server,
				Desc:   desc,
			}
			if err := gstreamOriginal.Initialize(); err != nil {
				ifc.CloseInput()
				ifc.Free()
				return nil, nil, nil, nil, nil, "", fmt.Errorf("gstreamOriginal initialize: %w", err)
			}

			handler.AddStream(sc.MountPath, gstreamOriginal, sc.StreamUID)
			logging.Infof("RTSP: added stream for mount: /%s (uid: %s)", sc.MountPath, sc.StreamUID)

			if err := bindRTPEncoders(streams, gstreamOriginal, ifc, sc, false); err != nil {
				handler.RemoveStream(sc.MountPath)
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
				ifc.CloseInput()
				ifc.Free()
				return nil, nil, nil, nil, nil, "", fmt.Errorf("bind rtp encoders original: %w", err)
			}
		}

		if sc.TranscodeMountPath != "" && (sc.TranscodeVideoCodec != "" || sc.TranscodeAudioCodec != "") {
			desc := buildDescription(ifc, sc, true)

			gstreamTranscode = &gortsplib.ServerStream{
				Server: server,
				Desc:   desc,
			}
			if err := gstreamTranscode.Initialize(); err != nil {
				if gstreamOriginal != nil {
					handler.RemoveStream(sc.MountPath)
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
				ifc.CloseInput()
				ifc.Free()
				return nil, nil, nil, nil, nil, "", fmt.Errorf("gstreamTranscode initialize: %w", err)
			}

			handler.AddStream(sc.TranscodeMountPath, gstreamTranscode, sc.StreamUID)
			logging.Infof("RTSP: added transcode stream for mount: /%s (uid: %s)", sc.TranscodeMountPath, sc.StreamUID)

			if err := bindRTPEncoders(streams, gstreamTranscode, ifc, sc, true); err != nil {
				handler.RemoveStream(sc.TranscodeMountPath)
				gstreamTranscode.Close()
				if gstreamOriginal != nil {
					handler.RemoveStream(sc.MountPath)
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
				ifc.CloseInput()
				ifc.Free()
				return nil, nil, nil, nil, nil, "", fmt.Errorf("bind rtp encoders transcode: %w", err)
			}
		}
	}

	var segState *hls.SegmentState
	if sc.EnableHLS {
		segState = &hls.SegmentState{}
	}
	logging.Infof("starting stream: %s (hls: %t, rtsp: %t)", sc.InputURL, sc.EnableHLS, sc.EnableRTSP)
	return ifc, streams, gstreamOriginal, gstreamTranscode, segState, activeRTSPTransport, nil
}

func resolveConfiguredAudioCodecID(name string, fallback astiav.CodecID) astiav.CodecID {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "":
		return fallback
	case "copy":
		return fallback
	case "aac":
		return astiav.CodecIDAac
	case "opus":
		return astiav.CodecIDOpus
	case "pcma", "pcm_alaw":
		return astiav.CodecIDPcmAlaw
	case "pcmu", "pcm_mulaw":
		return astiav.CodecIDPcmMulaw
	default:
		return fallback
	}
}

func resolveTranscodeAudioCodecID(sc *config.StreamConfig, input astiav.CodecID) astiav.CodecID {
	if sc == nil {
		return input
	}
	if cid := resolveAudioCodecID(sc.TranscodeAudioCodec); cid != 0 {
		return cid
	}
	// HLS fallback for G711. Disable for RTSP transcode to avoid forcing AAC in RTSP SDP.
	rtspTranscodeActive := sc.EnableRTSP && sc.TranscodeMountPath != ""
	if sc.EnableHLS && !rtspTranscodeActive &&
		(input == astiav.CodecIDPcmAlaw || input == astiav.CodecIDPcmMulaw) {
		return astiav.CodecIDAac
	}
	return input
}

// generates the SDP session description for RTSP server streams.
func buildDescription(ifc *astiav.FormatContext, sc *config.StreamConfig, isTranscode bool) *description.Session {
	var medias []*description.Media
	var videoAdded bool
	for _, is := range ifc.Streams() {
		cp := is.CodecParameters()
		mt := cp.MediaType()
		codecID := cp.CodecID()

		var f format.Format

		if mt == astiav.MediaTypeVideo {
			if videoAdded {
				continue
			}
			targetID := codecID
			if isTranscode && sc.TranscodeVideoCodec != "" {
				target := strings.ToLower(sc.TranscodeVideoCodec)
				switch target {
				case "h264", "avc":
					targetID = astiav.CodecIDH264
				case "h265", "hevc":
					targetID = astiav.CodecIDHevc
				default:
					logging.Warnf("buildDescription: unsupported transcode codec: %s", target)
				}
			}

			if targetID != codecID || isTranscode {
				enc := findPreferredEncoder(targetID)
				if enc == nil {
					logging.Warnf("buildDescription: encoder not found for %v", targetID)
					continue
				}
				encCtx := astiav.AllocCodecContext(enc)
				if encCtx == nil {
					logging.Errorf("buildDescription: alloc encCtx failed")
					continue
				}

				encCtx.SetWidth(cp.Width())
				encCtx.SetHeight(cp.Height())
				encCtx.SetPixelFormat(astiav.PixelFormatYuv420P)
				encCtx.SetTimeBase(is.TimeBase())
				encCtx.SetSampleAspectRatio(cp.SampleAspectRatio())
				encCtx.SetFramerate(is.AvgFrameRate())
				encCtx.SetFlags(astiav.CodecContextFlags(astiav.CodecContextFlagGlobalHeader))

				if targetID == astiav.CodecIDH264 {
					encCtx.SetProfile(astiav.ProfileH264High)
				} else if targetID == astiav.CodecIDHevc {
					encCtx.SetProfile(astiav.ProfileHevcMain)
				}

				dict := astiav.NewDictionary()
				if dict != nil {
					dict.Set("preset", "ultrafast", 0)
					dict.Set("tune", "zerolatency", 0)
					if targetID == astiav.CodecIDH264 {
						dict.Set("x264-params", "annexb=1:repeat-headers=1", 0)
					} else if targetID == astiav.CodecIDHevc {
						dict.Set("x265-params", "repeat-headers=1", 0)
					}
				}

				if err := encCtx.Open(enc, dict); err != nil {
					logging.Warnf("buildDescription: temp encoder open failed: %v", err)
					if dict != nil {
						dict.Free()
					}
					encCtx.Free()
					continue
				}
				if dict != nil {
					dict.Free()
				}

				extra := encCtx.ExtraData()
				if len(extra) == 0 {
					logging.Warn("buildDescription: no extradata from temp encoder")
				}

				if targetID == astiav.CodecIDH264 {
					h264f := &format.H264{
						PayloadTyp:        96,
						PacketizationMode: 1,
					}
					if len(extra) > 0 {
						sps, pps, err := utils.ParseH264Extra(extra)
						if err == nil && len(sps) > 0 {
							h264f.SPS = append([]byte(nil), sps...)
							if len(pps) > 0 {
								h264f.PPS = append([]byte(nil), pps...)
							}
						} else {
							logging.Warnf("buildDescription: failed to parse temp H264 extradata: %v", err)
						}
					}
					f = h264f
				} else if targetID == astiav.CodecIDHevc {
					h265f := &format.H265{
						PayloadTyp: 96,
					}
					if len(extra) > 0 {
						vps, sps, pps, err := utils.ParseH265Extra(extra)
						if err == nil {
							if len(vps) > 0 {
								h265f.VPS = append([]byte(nil), vps...)
							}
							if len(sps) > 0 {
								h265f.SPS = append([]byte(nil), sps...)
							}
							if len(pps) > 0 {
								h265f.PPS = append([]byte(nil), pps...)
							}
						} else {
							logging.Warnf("buildDescription: failed to parse temp H265 extradata: %v", err)
						}
					}
					f = h265f
				}

				encCtx.Free()
			} else {
				if codecID == astiav.CodecIDH264 {
					h264f := &format.H264{
						PayloadTyp:        96,
						PacketizationMode: 1,
					}
					extra := cp.ExtraData()
					if len(extra) > 0 {
						sps, pps, err := utils.ParseH264Extra(extra)
						if err == nil && len(sps) > 0 {
							h264f.SPS = append([]byte(nil), sps...)
							if len(pps) > 0 {
								h264f.PPS = append([]byte(nil), pps...)
							}
						} else {
							logging.Warnf("buildDescription: failed to parse H264 extradata: %v", err)
						}
					}
					f = h264f
				} else if codecID == astiav.CodecIDHevc {
					h265f := &format.H265{
						PayloadTyp: 96,
					}
					extra := cp.ExtraData()
					if len(extra) > 0 {
						vps, sps, pps, err := utils.ParseH265Extra(extra)
						if err == nil {
							if len(vps) > 0 {
								h265f.VPS = append([]byte(nil), vps...)
							}
							if len(sps) > 0 {
								h265f.SPS = append([]byte(nil), sps...)
							}
							if len(pps) > 0 {
								h265f.PPS = append([]byte(nil), pps...)
							}
						} else {
							logging.Warnf("buildDescription: failed to parse H265 extradata: %v", err)
						}
					}
					f = h265f
				}
			}
			if f != nil {
				medias = append(medias, &description.Media{
					Type:    description.MediaTypeVideo,
					Formats: []format.Format{f},
				})
				videoAdded = true
			}
		} else if mt == astiav.MediaTypeAudio {
			targetAudioID := codecID
			if isTranscode {
				targetAudioID = resolveTranscodeAudioCodecID(sc, codecID)
			}
			sampleRate := int(cp.SampleRate())
			if sampleRate == 0 {
				sampleRate = 8000
			}
			channelCount := int(cp.ChannelLayout().Channels())
			if channelCount <= 0 {
				channelCount = 1
			}

			switch targetAudioID {
			case astiav.CodecIDAac:
				medias = append(medias, &description.Media{
					Type: description.MediaTypeAudio,
					Formats: []format.Format{&format.MPEG4Audio{
						PayloadTyp: 97,
						Config: &mpeg4audio.AudioSpecificConfig{
							Type:         mpeg4audio.ObjectTypeAACLC,
							SampleRate:   sampleRate,
							ChannelCount: channelCount,
						},
						SizeLength:       13,
						IndexLength:      3,
						IndexDeltaLength: 3,
					}},
				})
			case astiav.CodecIDOpus:
				medias = append(medias, &description.Media{
					Type: description.MediaTypeAudio,
					Formats: []format.Format{&format.Opus{
						PayloadTyp: 96,
					}},
				})
			case astiav.CodecIDPcmAlaw, astiav.CodecIDPcmMulaw:
				mulaw := targetAudioID == astiav.CodecIDPcmMulaw
				medias = append(medias, &description.Media{
					Type: description.MediaTypeAudio,
					Formats: []format.Format{&format.G711{
						PayloadTyp:   8,
						MULaw:        mulaw,
						SampleRate:   sampleRate,
						ChannelCount: channelCount,
					}},
				})
			}
		}
	}

	return &description.Session{Medias: medias}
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
			if asc := buildAACAudioSpecificConfig(sr, ch); len(asc) > 0 {
				ss.TranscodeExtraData = make([]byte, len(asc))
				copy(ss.TranscodeExtraData, asc)
			}
		}
	}
}
