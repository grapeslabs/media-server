package packet

import (
	"bytes"
	"encoding/binary"
	"hash/fnv"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/streamstate"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
	h264codec "github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	h265codec "github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
)

func setExtraDataOverride(segState *hlswriter.SegmentState, idx int, data []byte) bool {
	if segState == nil || len(data) == 0 {
		return false
	}
	if segState.ExtraDataOverride == nil {
		segState.ExtraDataOverride = make(map[int][]byte)
	}
	if cur, ok := segState.ExtraDataOverride[idx]; ok && bytes.Equal(cur, data) {
		return false
	}
	buf := make([]byte, len(data))
	copy(buf, data)
	segState.ExtraDataOverride[idx] = buf
	return true
}

func parseAACASC(data []byte) (int, int, bool) {
	if len(data) < 2 {
		return 0, 0, false
	}
	var cfg mpeg4audio.AudioSpecificConfig
	if err := cfg.Unmarshal(data); err != nil {
		return 0, 0, false
	}
	if cfg.SampleRate <= 0 || cfg.ChannelCount <= 0 {
		return 0, 0, false
	}
	return cfg.SampleRate, cfg.ChannelCount, true
}

func videoCodecParamsUsable(cp *astiav.CodecParameters, codecID astiav.CodecID) bool {
	if cp == nil {
		return false
	}
	switch codecID {
	case astiav.CodecIDH264:
		if extra := cp.ExtraData(); len(extra) > 0 {
			if _, _, err := utils.ParseH264Extra(extra); err == nil {
				return true
			}
		}
		return false
	case astiav.CodecIDHevc:
		if extra := cp.ExtraData(); len(extra) > 0 {
			if _, _, _, err := utils.ParseH265Extra(extra); err == nil {
				return true
			}
		}
		return false
	case astiav.CodecIDMpeg2Video:
		return cp.Width() > 0 && cp.Height() > 0
	default:
		return true
	}
}

func syncVideoParamSetStateForCodec(s *StreamState, codecID astiav.CodecID) {
	if s == nil {
		return
	}
	required := streamstate.RequiredVideoParamSets(codecID)
	if s.RequiredVideoParamSets != required {
		s.ResetVideoParamSetState(codecID)
	}
}

func observeVideoParamSetsFromPacketData(s *StreamState, codecID astiav.CodecID, data []byte) {
	if s == nil || len(data) == 0 {
		return
	}
	nalus := utils.SplitNALUsForCodec(data, s.NALULengthSize, codecID)
	s.MarkObservedVideoParamSetsFromNALUs(codecID, nalus)
}

func observeVideoParamSetsFromExtraData(s *StreamState, codecID astiav.CodecID, extra []byte) {
	if s == nil || len(extra) == 0 {
		return
	}
	switch codecID {
	case astiav.CodecIDH264:
		sps, pps, err := utils.ParseH264Extra(extra)
		if err == nil && len(sps) > 0 {
			s.MarkObservedVideoParamSetsFromNALUs(codecID, [][]byte{sps, pps})
		}
	case astiav.CodecIDHevc:
		vps, sps, pps, err := utils.ParseH265Extra(extra)
		if err == nil {
			s.MarkObservedVideoParamSetsFromNALUs(codecID, [][]byte{vps, sps, pps})
		}
	}
}

func videoConfigReadyForStart(segState *hlswriter.SegmentState, s *StreamState, pkt *astiav.Packet) bool {
	if s == nil || s.InputStream == nil {
		return false
	}
	codecID := s.EffectiveCodecID()
	cp := s.InputStream.CodecParameters()
	syncVideoParamSetStateForCodec(s, codecID)
	if len(s.InitNALUs) > 0 {
		s.MarkObservedVideoParamSetsFromNALUs(codecID, s.InitNALUs)
		updateCachedVideoParamSetPrefix(s, codecID, buildVideoParamSetPrefixFromNALUs(codecID, s.InitNALUs))
	}
	if pkt != nil {
		observeVideoParamSetsFromPacketData(s, codecID, pkt.Data())
	}
	if s.UseTranscode && len(s.TranscodeExtraData) > 0 {
		observeVideoParamSetsFromExtraData(s, codecID, s.TranscodeExtraData)
		updateCachedVideoParamSetPrefix(s, codecID, buildVideoParamSetPrefixFromExtraData(codecID, s.TranscodeExtraData))
	}
	if segState != nil && segState.ExtraDataOverride != nil {
		if extra, ok := segState.ExtraDataOverride[s.InputStream.Index()]; ok && len(extra) > 0 {
			observeVideoParamSetsFromExtraData(s, codecID, extra)
			updateCachedVideoParamSetPrefix(s, codecID, buildVideoParamSetPrefixFromExtraData(codecID, extra))
		}
	}
	if cp != nil {
		observeVideoParamSetsFromExtraData(s, codecID, cp.ExtraData())
		updateCachedVideoParamSetPrefix(s, codecID, buildVideoParamSetPrefixFromExtraData(codecID, cp.ExtraData()))
	}
	packetHasCompletePrefix := pkt != nil && packetHasCompleteParamSets(pkt.Data(), codecID, s.NALULengthSize)
	boundaryPrefixReady := false
	if pkt != nil {
		_, boundaryPrefixReady = buildBoundaryVideoParamSetPrefix(s, pkt.Data())
	}
	switch codecID {
	case astiav.CodecIDH264, astiav.CodecIDHevc:
		if packetHasCompletePrefix {
			return true
		}
		if segState != nil && (segState.PendingAudioSwitchTransition ||
			segState.SegmentTransitionAudioSwitch ||
			segState.SegmentEndedByAudioSwitch) {
			return false
		}
		if boundaryPrefixReady {
			return true
		}
		return false
	case astiav.CodecIDMpeg2Video:
		return videoCodecParamsUsable(cp, codecID)
	default:
		return true
	}
}

func videoConfigReadyForStartWithFallback(segState *hlswriter.SegmentState, s *StreamState, sc *config.StreamConfig, pkt *astiav.Packet) bool {
	ready := videoConfigReadyForStart(segState, s, pkt)
	if ready {
		if segState != nil {
			segState.VideoConfigWaitSince = time.Time{}
		}
		return true
	}

	if segState == nil {
		return false
	}

	now := time.Now()
	if segState.VideoConfigWaitSince.IsZero() {
		segState.VideoConfigWaitSince = now
		return false
	}

	if s == nil || !s.UseTranscode || s.CachedMediaType != astiav.MediaTypeVideo {
		return false
	}

	waited := now.Sub(segState.VideoConfigWaitSince)
	logAfter := 6 * time.Second
	if sc != nil && sc.SegmentDuration > 0 {
		candidate := time.Duration(sc.SegmentDuration) * time.Second
		if candidate > logAfter {
			logAfter = candidate
		}
		if logAfter > 20*time.Second {
			logAfter = 20 * time.Second
		}
	}
	if waited < logAfter {
		return false
	}
	if segState.LastStartupWarn.IsZero() || now.Sub(segState.LastStartupWarn) >= 5*time.Second {
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		streamIdx := -1
		if s.InputStream != nil {
			streamIdx = s.InputStream.Index()
		}
		logging.Warnf("HLS startup: still waiting for strict video-config readiness (uid:%s idx:%d waited=%.1fs codec=%v)",
			uid, streamIdx, waited.Seconds(), s.EffectiveCodecID())
		segState.LastStartupWarn = now
	}
	return false
}

func audioSamplesPerFrame(codecID astiav.CodecID) int {
	switch codecID {
	case astiav.CodecIDMp2, astiav.CodecIDMp3:
		return 1152
	case astiav.CodecIDAac:
		return 1024
	case astiav.CodecIDAc3, astiav.CodecIDEac3:
		return 1536
	case astiav.CodecIDOpus:
		return 960
	default:
		return 0
	}
}

func packetHasParamSets(data []byte, codecID astiav.CodecID, lengthSize int) bool {
	return packetParamSetMask(data, codecID, lengthSize) != 0
}

func packetParamSetMask(data []byte, codecID astiav.CodecID, lengthSize int) streamstate.VideoParamSetMask {
	if len(data) == 0 {
		return 0
	}
	mask := streamstate.VideoParamSetMask(0)
	switch codecID {
	case astiav.CodecIDH264:
		for _, n := range utils.SplitNALUsForCodec(data, lengthSize, codecID) {
			if len(n) == 0 {
				continue
			}
			typ := n[0] & 0x1F
			if typ == 7 {
				mask |= streamstate.VideoParamSPS
			} else if typ == 8 {
				mask |= streamstate.VideoParamPPS
			}
		}
	case astiav.CodecIDHevc:
		for _, n := range utils.SplitNALUsForCodec(data, lengthSize, codecID) {
			if len(n) == 0 {
				continue
			}
			typ := (n[0] >> 1) & 0x3F
			switch typ {
			case 32:
				mask |= streamstate.VideoParamVPS
			case 33:
				mask |= streamstate.VideoParamSPS
			case 34:
				mask |= streamstate.VideoParamPPS
			}
		}
	}
	return mask
}

func packetHasCompleteParamSets(data []byte, codecID astiav.CodecID, lengthSize int) bool {
	required := streamstate.RequiredVideoParamSets(codecID)
	if required == 0 {
		return false
	}
	return packetParamSetMask(data, codecID, lengthSize)&required == required
}

func splitVideoParamSets(codecID astiav.CodecID, data []byte, lengthSize int) (vps, sps, pps []byte) {
	if len(data) == 0 {
		return nil, nil, nil
	}
	for _, n := range utils.SplitNALUsForCodec(data, lengthSize, codecID) {
		if len(n) == 0 {
			continue
		}
		switch codecID {
		case astiav.CodecIDH264:
			typ := n[0] & 0x1F
			if typ == 7 && sps == nil {
				sps = append([]byte(nil), n...)
			} else if typ == 8 && pps == nil {
				pps = append([]byte(nil), n...)
			}
		case astiav.CodecIDHevc:
			typ := (n[0] >> 1) & 0x3F
			if typ == 32 && vps == nil {
				vps = append([]byte(nil), n...)
			} else if typ == 33 && sps == nil {
				sps = append([]byte(nil), n...)
			} else if typ == 34 && pps == nil {
				pps = append([]byte(nil), n...)
			}
		}
	}
	return vps, sps, pps
}

func buildVideoParamSetPrefix(codecID astiav.CodecID, vps, sps, pps []byte) []byte {
	addAnnexB := func(dst []byte, nal []byte) []byte {
		if len(nal) == 0 {
			return dst
		}
		dst = append(dst, 0x00, 0x00, 0x00, 0x01)
		dst = append(dst, nal...)
		return dst
	}

	out := make([]byte, 0, len(vps)+len(sps)+len(pps)+12)
	switch codecID {
	case astiav.CodecIDH264:
		out = addAnnexB(out, sps)
		out = addAnnexB(out, pps)
	case astiav.CodecIDHevc:
		out = addAnnexB(out, vps)
		out = addAnnexB(out, sps)
		out = addAnnexB(out, pps)
	default:
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildVideoParamSetPrefixFromNALUs(codecID astiav.CodecID, nalus [][]byte) []byte {
	if len(nalus) == 0 {
		return nil
	}
	vps, sps, pps := splitParamSetsFromNALUs(codecID, nalus)
	return buildVideoParamSetPrefix(codecID, vps, sps, pps)
}

func splitParamSetsFromNALUs(codecID astiav.CodecID, nalus [][]byte) (vps, sps, pps []byte) {
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		switch codecID {
		case astiav.CodecIDH264:
			typ := n[0] & 0x1F
			if typ == 7 && sps == nil {
				sps = append([]byte(nil), n...)
			} else if typ == 8 && pps == nil {
				pps = append([]byte(nil), n...)
			}
		case astiav.CodecIDHevc:
			typ := (n[0] >> 1) & 0x3F
			if typ == 32 && vps == nil {
				vps = append([]byte(nil), n...)
			} else if typ == 33 && sps == nil {
				sps = append([]byte(nil), n...)
			} else if typ == 34 && pps == nil {
				pps = append([]byte(nil), n...)
			}
		}
	}
	return vps, sps, pps
}

func mergeVideoParamSetPrefix(codecID astiav.CodecID, existingPrefix []byte, updateData []byte, updateLengthSize int) []byte {
	curVPS, curSPS, curPPS := splitVideoParamSets(codecID, existingPrefix, 0)
	nextVPS, nextSPS, nextPPS := splitVideoParamSets(codecID, updateData, updateLengthSize)
	if nextVPS != nil {
		curVPS = nextVPS
	}
	if nextSPS != nil {
		curSPS = nextSPS
	}
	if nextPPS != nil {
		curPPS = nextPPS
	}
	return buildVideoParamSetPrefix(codecID, curVPS, curSPS, curPPS)
}

func buildVideoParamSetPrefixFromExtraData(codecID astiav.CodecID, extra []byte) []byte {
	if len(extra) == 0 {
		return nil
	}
	switch codecID {
	case astiav.CodecIDH264:
		sps, pps, err := utils.ParseH264Extra(extra)
		if err != nil {
			return nil
		}
		return buildVideoParamSetPrefix(codecID, nil, sps, pps)
	case astiav.CodecIDHevc:
		vps, sps, pps, err := utils.ParseH265Extra(extra)
		if err != nil {
			return nil
		}
		return buildVideoParamSetPrefix(codecID, vps, sps, pps)
	default:
		return nil
	}
}

type videoParamSetFormat struct {
	profile astiav.Profile
	width   int
	height  int
}

func h264ProfileFromSPS(sps h264codec.SPS) astiav.Profile {
	switch sps.ProfileIdc {
	case 66:
		if sps.ConstraintSet1Flag {
			return astiav.ProfileH264ConstrainedBaseline
		}
		return astiav.ProfileH264Baseline
	case 77:
		return astiav.ProfileH264Main
	case 88:
		return astiav.ProfileH264Extended
	case 100:
		return astiav.ProfileH264High
	case 110:
		return astiav.ProfileH264High10
	case 122:
		return astiav.ProfileH264High422
	case 244:
		return astiav.ProfileH264High444Predictive
	default:
		return astiav.ProfileUnknown
	}
}

func h265ProfileFromSPS(sps h265codec.SPS) astiav.Profile {
	switch sps.ProfileTierLevel.GeneralProfileIdc {
	case 1:
		return astiav.ProfileHevcMain
	case 2:
		return astiav.ProfileHevcMain10
	case 3:
		return astiav.ProfileHevcMainStillPicture
	case 4:
		return astiav.ProfileHevcRext
	default:
		return astiav.ProfileUnknown
	}
}

func videoFormatFromParamSets(codecID astiav.CodecID, data []byte, lengthSize int) (videoParamSetFormat, bool) {
	_, spsData, _ := splitVideoParamSets(codecID, data, lengthSize)
	if len(spsData) == 0 {
		return videoParamSetFormat{}, false
	}

	switch codecID {
	case astiav.CodecIDH264:
		var sps h264codec.SPS
		if err := sps.Unmarshal(spsData); err != nil {
			return videoParamSetFormat{}, false
		}
		w := sps.Width()
		h := sps.Height()
		if w <= 0 || h <= 0 {
			return videoParamSetFormat{}, false
		}
		return videoParamSetFormat{
			profile: h264ProfileFromSPS(sps),
			width:   w,
			height:  h,
		}, true
	case astiav.CodecIDHevc:
		var sps h265codec.SPS
		if err := sps.Unmarshal(spsData); err != nil {
			return videoParamSetFormat{}, false
		}
		w := sps.Width()
		h := sps.Height()
		if w <= 0 || h <= 0 {
			return videoParamSetFormat{}, false
		}
		return videoParamSetFormat{
			profile: h265ProfileFromSPS(sps),
			width:   w,
			height:  h,
		}, true
	default:
		return videoParamSetFormat{}, false
	}
}

func hashVideoFormat(codecID astiav.CodecID, profile astiav.Profile, width, height int) uint64 {
	h := fnv.New64a()
	h.Write([]byte{byte(codecID)})
	var attrs [12]byte
	binary.LittleEndian.PutUint32(attrs[0:4], uint32(width))
	binary.LittleEndian.PutUint32(attrs[4:8], uint32(height))
	binary.LittleEndian.PutUint32(attrs[8:12], uint32(int32(profile)))
	h.Write(attrs[:])
	return h.Sum64()
}

func updateCachedVideoParamSetPrefix(s *StreamState, codecID astiav.CodecID, prefix []byte) {
	if s == nil || len(prefix) == 0 {
		return
	}
	merged := mergeVideoParamSetPrefix(codecID, s.LastVideoParamSetPrefix, prefix, 0)
	if len(merged) == 0 {
		return
	}
	s.LastVideoParamSetPrefix = merged
	s.LastVideoParamSetCodecID = codecID
	s.LastVideoParamSetWidth = 0
	s.LastVideoParamSetHeight = 0
	s.LastVideoParamSetProfile = astiav.ProfileUnknown
	if fmt, ok := videoFormatFromParamSets(codecID, merged, 0); ok {
		s.LastVideoParamSetWidth = fmt.width
		s.LastVideoParamSetHeight = fmt.height
		s.LastVideoParamSetProfile = fmt.profile
		return
	}
	if s.InputStream != nil && s.InputStream.CodecParameters() != nil {
		cp := s.InputStream.CodecParameters()
		s.LastVideoParamSetWidth = cp.Width()
		s.LastVideoParamSetHeight = cp.Height()
		s.LastVideoParamSetProfile = cp.Profile()
	}
}

func cachedVideoParamPrefixMatchesStream(s *StreamState) bool {
	if s == nil {
		return false
	}
	if len(s.LastVideoParamSetPrefix) == 0 {
		return false
	}
	codecID := s.EffectiveCodecID()
	if codecID != astiav.CodecIDH264 && codecID != astiav.CodecIDHevc {
		return false
	}
	if s.LastVideoParamSetCodecID != 0 && s.LastVideoParamSetCodecID != codecID {
		return false
	}
	w, h := 0, 0
	profile := astiav.ProfileUnknown
	if s.InputStream != nil && s.InputStream.CodecParameters() != nil {
		w = s.InputStream.CodecParameters().Width()
		h = s.InputStream.CodecParameters().Height()
		profile = s.InputStream.CodecParameters().Profile()
	}
	if s.LastVideoParamSetProfile == astiav.ProfileUnknown && profile != astiav.ProfileUnknown {
		return false
	}
	if s.LastVideoParamSetProfile != astiav.ProfileUnknown && profile != astiav.ProfileUnknown && s.LastVideoParamSetProfile != profile {
		return false
	}
	if s.LastVideoParamSetWidth > 0 && w > 0 && s.LastVideoParamSetWidth != w {
		return false
	}
	if s.LastVideoParamSetHeight > 0 && h > 0 && s.LastVideoParamSetHeight != h {
		return false
	}
	return true
}

func buildBoundaryVideoParamSetPrefix(s *StreamState, data []byte) ([]byte, bool) {
	if s == nil {
		return nil, false
	}
	codecID := s.EffectiveCodecID()
	if codecID != astiav.CodecIDH264 && codecID != astiav.CodecIDHevc {
		return nil, false
	}
	existingPrefix := []byte(nil)
	if cachedVideoParamPrefixMatchesStream(s) {
		existingPrefix = s.LastVideoParamSetPrefix
	}
	prefix := mergeVideoParamSetPrefix(codecID, existingPrefix, data, s.NALULengthSize)
	if len(prefix) == 0 {
		return nil, false
	}
	if !packetHasCompleteParamSets(prefix, codecID, 0) {
		return nil, false
	}
	return prefix, true
}

func videoParamHashFromPacket(codecID astiav.CodecID, profile astiav.Profile, data []byte, width, height int, lengthSize int) (uint64, bool) {
	if len(data) == 0 && (width <= 0 || height <= 0) {
		return 0, false
	}

	if fmt, ok := videoFormatFromParamSets(codecID, data, lengthSize); ok {
		return hashVideoFormat(codecID, fmt.profile, fmt.width, fmt.height), true
	}

	// Use stable decoded format attributes when they are available. Raw SPS/PPS
	// bytes often change across refreshes without a meaningful format change and
	// must not force a discontinuity on their own.
	if width > 0 && height > 0 {
		return hashVideoFormat(codecID, profile, width, height), true
	}

	h := fnv.New64a()
	h.Write([]byte{byte(codecID)})
	found := false
	switch codecID {
	case astiav.CodecIDH264:
		for _, n := range utils.SplitNALUsForCodec(data, lengthSize, codecID) {
			if len(n) == 0 {
				continue
			}
			typ := n[0] & 0x1F
			if typ == 7 || typ == 8 {
				h.Write(n)
				found = true
			}
		}
	case astiav.CodecIDHevc:
		for _, n := range utils.SplitNALUsForCodec(data, lengthSize, codecID) {
			if len(n) == 0 {
				continue
			}
			typ := (n[0] >> 1) & 0x3F
			if typ == 32 || typ == 33 || typ == 34 {
				h.Write(n)
				found = true
			}
		}
	}
	if found {
		return h.Sum64(), true
	}
	return 0, false
}
