package packet

import (
	"bytes"
	"encoding/binary"
	"hash/fnv"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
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

func videoConfigReadyForStart(segState *hlswriter.SegmentState, s *StreamState, pkt *astiav.Packet) bool {
	if s == nil || s.InputStream == nil {
		return false
	}
	codecID := s.EffectiveCodecID()
	cp := s.InputStream.CodecParameters()
	transcodeExtraReady := false
	if s.UseTranscode && len(s.TranscodeExtraData) > 0 {
		transcodeExtraReady = true
	}
	if segState != nil && segState.ExtraDataOverride != nil {
		if extra, ok := segState.ExtraDataOverride[s.InputStream.Index()]; ok && len(extra) > 0 {
			transcodeExtraReady = true
		}
	}
	switch codecID {
	case astiav.CodecIDH264, astiav.CodecIDHevc:
		hasParamSets := pkt != nil && packetHasParamSets(pkt.Data(), codecID, s.NALULengthSize)
		if hasParamSets {
			return true
		}
		if segState != nil && (segState.PendingAudioSwitchTransition ||
			segState.SegmentTransitionAudioSwitch ||
			segState.SegmentEndedByAudioSwitch) {
			return false
		}
		if hasUsableCachedVideoParamPrefix(s) {
			return true
		}
		// Strict startup: first segment after process start waits for in-band
		// SPS/PPS (or VPS/SPS/PPS for HEVC), not just a "key" flag.
		if segState != nil && segState.Ctx == nil && segState.LastWriteTime.IsZero() {
			return transcodeExtraReady
		}
		// During discontinuity/reconnect, prefer in-band param sets, but allow
		// transcoder-provided codec config if available.
		if segState != nil && segState.PendingDiscontinuity {
			return transcodeExtraReady || hasUsableCachedVideoParamPrefix(s)
		}
		return videoCodecParamsUsable(cp, codecID)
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

	if segState == nil || s == nil || !s.UseTranscode || s.CachedMediaType != astiav.MediaTypeVideo {
		if segState != nil && segState.VideoConfigWaitSince.IsZero() {
			segState.VideoConfigWaitSince = time.Now()
		}
		return false
	}

	now := time.Now()
	if segState.VideoConfigWaitSince.IsZero() {
		segState.VideoConfigWaitSince = now
		return false
	}

	waited := now.Sub(segState.VideoConfigWaitSince)
	fallbackAfter := 6 * time.Second
	if sc != nil && sc.SegmentDuration > 0 {
		candidate := time.Duration(sc.SegmentDuration) * time.Second
		if candidate > fallbackAfter {
			fallbackAfter = candidate
		}
		if fallbackAfter > 20*time.Second {
			fallbackAfter = 20 * time.Second
		}
	}

	if waited < fallbackAfter {
		return false
	}

	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}
	streamIdx := -1
	if s.InputStream != nil {
		streamIdx = s.InputStream.Index()
	}
	logging.Warnf("HLS startup: bypassing video-config gate for transcode stream (uid:%s idx:%d waited=%.1fs codec=%v)",
		uid, streamIdx, waited.Seconds(), s.EffectiveCodecID())
	segState.VideoConfigWaitSince = time.Time{}
	return true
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
	if len(data) == 0 {
		return false
	}
	switch codecID {
	case astiav.CodecIDH264:
		for _, n := range utils.SplitNALUsForCodec(data, lengthSize, codecID) {
			if len(n) == 0 {
				continue
			}
			typ := n[0] & 0x1F
			if typ == 7 || typ == 8 {
				return true
			}
		}
	case astiav.CodecIDHevc:
		for _, n := range utils.SplitNALUsForCodec(data, lengthSize, codecID) {
			if len(n) == 0 {
				continue
			}
			typ := (n[0] >> 1) & 0x3F
			if typ == 32 || typ == 33 || typ == 34 {
				return true
			}
		}
	}
	return false
}

func videoParamHashFromPacket(codecID astiav.CodecID, profile astiav.Profile, data []byte, width, height int, lengthSize int) (uint64, bool) {
	if len(data) == 0 && (width <= 0 || height <= 0) {
		return 0, false
	}

	// Use stable decoded format attributes when they are available. Raw SPS/PPS
	// bytes often change across refreshes without a meaningful format change and
	// must not force a discontinuity on their own.
	if width > 0 && height > 0 {
		h := fnv.New64a()
		h.Write([]byte{byte(codecID)})
		var attrs [12]byte
		binary.LittleEndian.PutUint32(attrs[0:4], uint32(width))
		binary.LittleEndian.PutUint32(attrs[4:8], uint32(height))
		binary.LittleEndian.PutUint32(attrs[8:12], uint32(int32(profile)))
		h.Write(attrs[:])
		return h.Sum64(), true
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
