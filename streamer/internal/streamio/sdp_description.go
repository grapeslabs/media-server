package streamio

import (
	"strings"

	"videostream/internal/config"
	"videostream/internal/logging"
	"videostream/internal/streamstate"
	"videostream/internal/streamtranscode"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
)

func resolveTargetAudioCodecID(sc *config.StreamConfig, codecID astiav.CodecID, isTranscode bool) astiav.CodecID {
	if !isTranscode {
		return codecID
	}
	ss := &streamstate.StreamState{
		CachedMediaType: astiav.MediaTypeAudio,
		CachedCodecID:   codecID,
	}
	if target := streamtranscode.ResolveTargetCodecIDForStream(sc, ss); target != 0 {
		return target
	}
	return codecID
}

// generates the SDP session description for RTSP server streams.
func BuildDescription(ifc *astiav.FormatContext, sc *config.StreamConfig, isTranscode bool) *description.Session {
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
				enc := FindPreferredEncoder(targetID)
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
			targetAudioID := resolveTargetAudioCodecID(sc, codecID, isTranscode)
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
