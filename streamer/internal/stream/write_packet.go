package stream

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"videostream/internal/logging"

	"videostream/internal/config"
	"videostream/internal/hls"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
)

const (
	maxAVSkewSec           = 0.05
	discClearThreshold     = 50
	maxPendingAudioPackets = 2048
	maxPendingVideoPackets = 2048
	audioSyncWaitMin       = 4 * time.Second
	audioSyncWaitMax       = 12 * time.Second
	audioSyncSuppressMin   = 30 * time.Second
	audioSyncSuppressMax   = 2 * time.Minute
	keyframeWaitMin        = 10 * time.Second
	keyframeWaitMax        = 30 * time.Second
	startupWaitMin         = 12 * time.Second
	startupWaitMax         = 60 * time.Second
	audioSeenGraceMin      = 8 * time.Second
	audioSeenGraceMax      = 45 * time.Second
	audioSeenGraceDefault  = 20 * time.Second
)

// returns true if the error indicates a full disk or write failure.
func isNoSpaceErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ENOSPC) {
		return true
	}
	le := strings.ToLower(err.Error())
	if strings.Contains(le, "no space") || strings.Contains(le, "enospc") {
		return true
	}
	return false
}

// attempts to remove a file and ignores any errors.
func osRemoveSafe(path string) {
	if path == "" {
		return
	}
	_ = os.Remove(path)
}

// calculates the stable start time for a segment based on its PTS.
func canonicalStartForPTS(pts float64, segDur int) float64 {
	if segDur <= 0 {
		return pts
	}
	seg := float64(segDur)
	return math.Floor(pts/seg) * seg
}

func segmentStartForPacket(pts float64, sc *config.StreamConfig, hasVideo bool, isVideo bool, isKey bool) float64 {
	if sc == nil || sc.SegmentDuration <= 0 {
		return pts
	}
	if hasVideo && isVideo && isKey {
		return pts
	}
	return canonicalStartForPTS(pts, sc.SegmentDuration)
}

func videoBaseTimestamp(origPts, origDts int64) int64 {
	if origDts >= 0 {
		return origDts
	}
	if origPts >= 0 {
		return origPts
	}
	return -1
}

func ensureNoTSVideoState(segState *hls.SegmentState) {
	if segState == nil {
		return
	}
	if segState.NoTSVideoLastWall == nil {
		segState.NoTSVideoLastWall = make(map[int]time.Time)
	}
	if segState.NoTSVideoLastBase == nil {
		segState.NoTSVideoLastBase = make(map[int]int64)
	}
	if segState.NoTSVideoLastLog == nil {
		segState.NoTSVideoLastLog = make(map[int]time.Time)
	}
}

func clearNoTSVideoState(segState *hls.SegmentState, streamIdx int) {
	if segState == nil {
		return
	}
	if segState.NoTSVideoLastWall != nil {
		delete(segState.NoTSVideoLastWall, streamIdx)
	}
	if segState.NoTSVideoLastBase != nil {
		delete(segState.NoTSVideoLastBase, streamIdx)
	}
	if segState.NoTSVideoLastLog != nil {
		delete(segState.NoTSVideoLastLog, streamIdx)
	}
}

func synthesizeVideoBaseFromWall(segState *hls.SegmentState, sc *config.StreamConfig, streamIdx int, num, den int64, now time.Time, fallbackStep int64) int64 {
	if segState == nil {
		return -1
	}
	if num == 0 {
		num = 1
	}
	if den == 0 {
		den = 1
	}
	ensureNoTSVideoState(segState)

	prevBase, hasBase := segState.NoTSVideoLastBase[streamIdx]
	prevWall, hasWall := segState.NoTSVideoLastWall[streamIdx]
	if !hasBase {
		if tl := getTimelineState(segState, streamIdx); tl != nil && tl.Init {
			prevBase = tl.LastInPts
		} else {
			prevBase = 0
		}
	}

	step := fallbackStep
	if step <= 0 {
		step = 1
	}
	if hasWall {
		elapsed := now.Sub(prevWall)
		if elapsed > 0 {
			wallStep := int64(math.Round(elapsed.Seconds() * float64(den) / float64(num)))
			if wallStep > 0 {
				step = wallStep
			}
		}
	}

	base := prevBase
	if hasBase || hasWall {
		base = prevBase + step
	}
	segState.NoTSVideoLastBase[streamIdx] = base
	segState.NoTSVideoLastWall[streamIdx] = now
	if segState.PreferWallclockVideoTS {
		return base
	}
	if lastLog, ok := segState.NoTSVideoLastLog[streamIdx]; !ok || now.Sub(lastLog) >= 30*time.Second {
		segState.NoTSVideoLastLog[streamIdx] = now
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf("HLS video packet without DTS/PTS (uid:%s idx:%d): synthesizing timestamps from wall clock", uid, streamIdx)
	}
	return base
}

func sanitizeExpectedDeltaUnits(delta int64, mediaType astiav.MediaType, num, den int64) int64 {
	if delta <= 0 {
		return 0
	}
	if num <= 0 || den <= 0 {
		return delta
	}

	unitsPerSec := float64(den) / float64(num)
	if unitsPerSec <= 0 || math.IsNaN(unitsPerSec) || math.IsInf(unitsPerSec, 0) {
		return delta
	}

	maxSec := 2.0
	if mediaType == astiav.MediaTypeAudio {
		maxSec = 0.25
	}

	maxUnits := int64(math.Round(unitsPerSec * maxSec))
	if maxUnits < 1 {
		maxUnits = 1
	}
	if delta > maxUnits {
		return 0
	}
	return delta
}

func channelLayoutFromCount(ch int) astiav.ChannelLayout {
	switch ch {
	case 1:
		return astiav.ChannelLayoutMono
	case 2:
		return astiav.ChannelLayoutStereo
	case 3:
		return astiav.ChannelLayoutSurround
	case 4:
		return astiav.ChannelLayoutQuad
	case 5:
		return astiav.ChannelLayout5Point0
	case 6:
		return astiav.ChannelLayout5Point1
	case 7:
		return astiav.ChannelLayout6Point1
	case 8:
		return astiav.ChannelLayout7Point1
	default:
		return astiav.ChannelLayout{}
	}
}

func setExtraDataOverride(segState *hls.SegmentState, idx int, data []byte) bool {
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

func timingGapLimit(num, den, expectedDelta int64, isAudio bool) int64 {
	if num == 0 {
		num = 1
	}
	if den == 0 {
		den = 1
	}
	unitsPerSec := den / num
	if unitsPerSec <= 0 {
		unitsPerSec = 1
	}
	var gapLimit int64
	if isAudio {
		gapLimit = unitsPerSec / 2 // 0.5s default for audio
		if gapLimit <= 0 {
			gapLimit = 1
		}
	} else {
		gapLimit = unitsPerSec * 2 // 2s default for video
	}
	if expectedDelta > 0 {
		ed := expectedDelta * 50
		if ed > gapLimit {
			gapLimit = ed
		}
	}
	if gapLimit <= 0 {
		gapLimit = 1
	}
	return gapLimit
}

func detectTimingDiscontinuity(tl *hls.TimelineState, base int64, expectedDelta int64, num, den int64, isAudio bool) (bool, int64, int64) {
	if tl == nil || !tl.Init {
		return false, 0, 0
	}
	if base < 0 {
		return false, 0, 0
	}
	prevIn := tl.LastInPts
	inDelta := base - prevIn
	limit := timingGapLimit(num, den, expectedDelta, isAudio)
	if inDelta > limit || inDelta < -limit {
		return true, inDelta, limit
	}
	return false, inDelta, limit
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

func videoConfigReadyForStart(segState *hls.SegmentState, s *StreamState, pkt *astiav.Packet) bool {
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

func videoConfigReadyForStartWithFallback(segState *hls.SegmentState, s *StreamState, sc *config.StreamConfig, pkt *astiav.Packet) bool {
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

func getTimelineState(segState *hls.SegmentState, idx int) *hls.TimelineState {
	if segState == nil {
		return nil
	}
	if segState.Timeline == nil {
		segState.Timeline = make(map[int]*hls.TimelineState)
	}
	if ts := segState.Timeline[idx]; ts != nil {
		return ts
	}
	ts := &hls.TimelineState{}
	segState.Timeline[idx] = ts
	return ts
}

func expectedDeltaForPacket(pkt *astiav.Packet, s *StreamState, num, den int64) int64 {
	if pkt == nil || s == nil {
		return 0
	}
	if d := pkt.Duration(); d > 0 {
		return sanitizeExpectedDeltaUnits(d, s.CachedMediaType, num, den)
	}
	if s.InputStream == nil {
		return 0
	}
	if s.CachedMediaType == astiav.MediaTypeAudio {
		cp := s.InputStream.CodecParameters()
		if cp == nil {
			return 0
		}
		sr := int64(cp.SampleRate())
		if sr <= 0 && cp.CodecID() == astiav.CodecIDAac {
			if psr, _, ok := utils.ParseADTSHeader(pkt.Data()); ok {
				sr = int64(psr)
			}
		}
		if sr <= 0 && cp.CodecID() == astiav.CodecIDOpus {
			sr = 48000
		}
		if sr <= 0 {
			return 0
		}
		samples := int64(audioSamplesPerFrame(cp.CodecID()))
		if samples <= 0 {
			return 0
		}
		if num == 0 || den == 0 {
			return 0
		}
		unitsPerSec := float64(den) / float64(num)
		step := unitsPerSec * float64(samples) / float64(sr)
		if step <= 0 || math.IsNaN(step) || math.IsInf(step, 0) {
			return 0
		}
		return sanitizeExpectedDeltaUnits(int64(math.Round(step)), s.CachedMediaType, num, den)
	}
	if s.CachedMediaType != astiav.MediaTypeVideo {
		return 0
	}
	fr := s.InputStream.AvgFrameRate()
	if fr.Num() == 0 || fr.Den() == 0 {
		fr = s.InputStream.RFrameRate()
	}
	fps := float64(fr.Num()) / float64(fr.Den())
	if fps <= 0 || fps > 240 || math.IsNaN(fps) || math.IsInf(fps, 0) {
		return 0
	}
	if num == 0 || den == 0 {
		return 0
	}
	unitsPerSec := float64(den) / float64(num)
	return sanitizeExpectedDeltaUnits(int64(math.Round(unitsPerSec/fps)), s.CachedMediaType, num, den)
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

func applyAudioAVSync(units int64, oldUnits int64, prevOut int64, tl *hls.TimelineState, segState *hls.SegmentState, num, den int64, expectedDelta int64) int64 {
	if segState == nil || segState.LastVideoSec <= 0 {
		return units
	}
	if num == 0 {
		num = 1
	}
	if den == 0 {
		den = 1
	}
	step := expectedDelta
	if step <= 0 && tl != nil && tl.LastOutDelta > 0 {
		step = tl.LastOutDelta
	}
	forced := false
	if segState.StartPTS > 0 && segState.LastAudioSec < segState.StartPTS-1e-3 && segState.LastVideoSec > 0 {
		targetUnits := int64(math.Round(segState.StartPTS * float64(den) / float64(num)))
		if step > 0 && prevOut > 0 && targetUnits <= prevOut {
			targetUnits = prevOut + step
		}
		units = targetUnits
		segState.AVSyncOffsetSec = 0
		segState.AVSyncReady = false
		forced = true
	}
	if !forced {
		ptsSec := float64(units) * float64(num) / float64(den)
		maxSkew := maxAVSkewSec
		if segState.StartPTS > 0 && math.Abs(segState.LastVideoSec-segState.StartPTS) <= 1e-3 {
			maxSkew = 0
		}
		if !segState.AVSyncReady {
			diff := ptsSec - segState.LastVideoSec
			if diff > maxSkew {
				diff = maxSkew
			} else if diff < -maxSkew {
				diff = -maxSkew
			}
			segState.AVSyncOffsetSec = ptsSec - (segState.LastVideoSec + diff)
			segState.AVSyncReady = true
		}
		adj := ptsSec - segState.AVSyncOffsetSec
		units = int64(math.Round(adj * float64(den) / float64(num)))
		if tl != nil && tl.LastOutDelta > 0 {
			minUnits := prevOut + 1
			if units < minUnits {
				units = minUnits
			}
		}
		if step > 0 && prevOut > 0 {
			delta := units - prevOut
			minDelta := step / 2
			if minDelta < 1 {
				minDelta = 1
			}
			if delta < minDelta {
				units = prevOut + minDelta
				delta = units - prevOut
			}
			if delta > step*3 {
				units = prevOut + step
			}
		}
	}
	if tl != nil {
		deltaUnits := units - oldUnits
		if deltaUnits != 0 {
			tl.PtsOffset += deltaUnits
		}
		tl.LastOutPts = units
		if prevOut > 0 {
			tl.LastOutDelta = units - prevOut
		} else if step > 0 {
			tl.LastOutDelta = step
		}
	}
	return units
}

func normalizeTimeline(base int64, tl *hls.TimelineState, num, den int64, expectedDelta int64) int64 {
	if tl == nil {
		return 0
	}
	if num == 0 {
		num = 1
	}
	if den == 0 {
		den = 1
	}

	orig := base
	if orig < 0 {
		if tl.Init {
			step := tl.LastOutDelta
			if expectedDelta > 0 {
				step = expectedDelta
			}
			if step <= 0 {
				step = 1
			}
			out := tl.LastOutPts + step
			tl.LastOutDelta = step
			tl.LastOutPts = out
			return out
		}
		orig = 0
	}

	tbChanged := tl.Init && (tl.TimeBaseNum != num || tl.TimeBaseDen != den)
	if !tl.Init {
		tl.Init = true
		tl.TimeBaseNum = num
		tl.TimeBaseDen = den
		tl.PtsOffset = 0
		tl.LastInPts = orig
		tl.LastOutPts = orig
		tl.LastOutDelta = 0
		return orig
	}
	if tbChanged {
		oldNum := tl.TimeBaseNum
		oldDen := tl.TimeBaseDen
		if oldNum == 0 {
			oldNum = 1
		}
		if oldDen == 0 {
			oldDen = 1
		}

		prevOutSec := float64(tl.LastOutPts) * float64(oldNum) / float64(oldDen)
		prevOutNew := int64(math.Round(prevOutSec * float64(den) / float64(num)))

		step := expectedDelta
		if step <= 0 && tl.LastOutDelta > 0 {
			lastDeltaSec := float64(tl.LastOutDelta) * float64(oldNum) / float64(oldDen)
			step = int64(math.Round(lastDeltaSec * float64(den) / float64(num)))
		}
		if step <= 0 {
			step = 1
		}

		out := prevOutNew + step
		if orig > out {
			out = orig
		}

		tl.Init = true
		tl.TimeBaseNum = num
		tl.TimeBaseDen = den
		tl.PtsOffset = out - orig
		tl.LastInPts = orig
		tl.LastOutPts = out
		tl.LastOutDelta = out - prevOutNew
		return out
	}

	prevIn := tl.LastInPts
	prevOut := tl.LastOutPts
	out := orig + tl.PtsOffset
	step := expectedDelta
	if step <= 0 {
		step = tl.LastOutDelta
	}
	if step <= 0 {
		step = 1
	}

	unitsPerSec := den / num
	if unitsPerSec <= 0 {
		unitsPerSec = 1
	}
	jumpLimit := unitsPerSec * 10
	if expectedDelta > 0 && expectedDelta*10 > jumpLimit {
		jumpLimit = expectedDelta * 10
	}
	if jumpLimit <= 0 {
		jumpLimit = unitsPerSec
	}

	inDelta := orig - prevIn
	badDelta := false
	if expectedDelta > 0 {
		if inDelta <= 0 || inDelta > expectedDelta*8 || inDelta < expectedDelta/2 {
			badDelta = true
		}
	}

	if orig < prevIn || inDelta > jumpLimit || badDelta {
		out = prevOut + step
		tl.PtsOffset = out - orig
	}

	if out <= prevOut {
		out = prevOut + step
		tl.PtsOffset = out - orig
	}

	tl.LastOutDelta = out - prevOut
	tl.LastOutPts = out
	tl.LastInPts = orig

	return out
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

// writes a media packet to the appropriate HLS segment, handling rotation.
func writePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) error {
	if r == nil || pkt == nil || s == nil || s.InputStream == nil {
		return nil
	}
	if atomic.LoadInt32(&r.State) != StateRunning {
		return nil
	}

	segState := r.SegState
	sc := r.SC
	streams := r.Streams

	if segState == nil {
		return nil
	}
	r.HLSWriteMu.Lock()
	defer r.HLSWriteMu.Unlock()

	if atomic.LoadInt32(&r.State) != StateRunning {
		return nil
	}

	isVideo := s.CachedMediaType == astiav.MediaTypeVideo
	isKey := false
	hasVideo := hasVideoInStreams(streams)
	hasAudio := hasMuxableAudioInStreams(segState, streams)
	isCorrupt := pkt.Flags()&astiav.PacketFlags(2) != 0
	needDiscontinuity := false
	audioCodecChange := false
	audioCodecFrom := astiav.CodecID(0)
	audioCodecTo := astiav.CodecID(0)
	now := time.Now()
	if !isVideo && !isCorrupt {
		markAudioPacketSeen(segState, s.InputStream.Index(), now)
	}

	if segState.Ctx == nil {
		if segState.StartupWaitSince.IsZero() {
			segState.StartupWaitSince = now
		}
	} else {
		segState.StartupWaitSince = time.Time{}
		segState.LastStartupWarn = time.Time{}
	}

	forceStartup := false
	startupWaited := time.Duration(0)
	if segState.Ctx == nil {
		forceStartup, startupWaited = startupForceAllowed(segState, s, sc, now)
	}

	if !isVideo && hasVideo && isAudioSyncSuppressed(segState, now) {
		segState.AudioSyncSuppressedUntil = time.Time{}
		hasAudio = hasMuxableAudioInStreams(segState, streams)
		if segState.Ctx != nil {
			applyHLSDiscontinuityLocked(segState, sc, true, "audio resumed after temporary sync suppression")
			bufferPendingAudio(segState, s, pkt)
			return nil
		}
	}

	if isVideo && segState.WaitingForAudioSync {
		bufferPendingVideo(segState, s, pkt)
		if tryStartSegmentWithAudioSync(r, segState, streams, sc) {
			return nil
		}
		forceStartup, startupWaited = startupForceAllowed(segState, s, sc, now)
		if !forceStartup {
			maybeLogStartupBlocked(segState, sc, now, "waiting for audio sync", startupWaited, false, hasAudio)
			return nil
		}
		dropLatestPendingVideo(segState, s.InputStream.Index())
		segState.WaitingForAudioSync = false
		segState.WaitingAudioSince = time.Time{}
		segState.PendingKeyPTS = 0
		segState.AudioSyncSuppressedUntil = now.Add(audioSyncSuppressionDuration(sc))
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf("HLS startup fallback (uid:%s): forcing start without audio sync after %.1fs",
			uid, startupWaited.Seconds())
	}

	if !isVideo && hasVideo {
		if segState.WaitingForAudioSync {
			bufferPendingAudio(segState, s, pkt)
			if !tryStartSegmentWithAudioSync(r, segState, streams, sc) {
				maybeLogStartupBlocked(segState, sc, now, "waiting for audio while syncing", startupWaited, false, hasAudio)
			}
			return nil
		}
		if segState.WaitingForKeyframe || segState.Ctx == nil ||
			segState.LastVideoSec <= 0 || (segState.StartPTS > 0 && segState.LastVideoSec < segState.StartPTS-1e-3) {
			bufferPendingAudio(segState, s, pkt)
			if !forceStartup {
				maybeReconnectOnKeyframeTimeout(r, segState, sc)
			}
			return nil
		}
	}

	tb := s.CachedTimeBase
	num := int64(tb.Num())
	den := int64(tb.Den())
	if num == 0 && den == 0 {
		num = 1
		den = 90000
	}
	if den == 0 {
		den = 1
	}

	if isVideo {
		isKey = isVideoKeyPacket(pkt, s)
	}
	if !isVideo && !isCorrupt {
		expectedCodec := s.EffectiveCodecID()
		if expectedCodec == astiav.CodecIDAac || expectedCodec == astiav.CodecIDMp2 || expectedCodec == astiav.CodecIDMp3 {
			observedCodec := observedAudioCodecFromPacket(expectedCodec, pkt.Data())
			if observedCodec != 0 && observedCodec != expectedCodec {
				uid := ""
				if sc != nil {
					uid = sc.StreamUID
				}
				logging.Warnf("HLS audio payload codec mismatch (uid:%s idx:%d expected:%v observed:%v) - forcing discontinuity",
					uid, s.InputStream.Index(), expectedCodec, observedCodec)
				needDiscontinuity = true
				audioCodecChange = true
				audioCodecFrom = expectedCodec
				audioCodecTo = observedCodec
				s.CachedCodecID = observedCodec
				resetStreamRuntimeState(s)
			}
		}
	}
	if segState.Ctx == nil && hasVideo && isVideo && isKey && hasAudio {
		if !videoConfigReadyForStartWithFallback(segState, s, sc, pkt) && !forceStartup {
			maybeLogStartupBlocked(segState, sc, now, "waiting for video codec config", startupWaited, isKey, hasAudio)
			return nil
		}
		base := pkt.Pts()
		if pkt.Dts() >= 0 {
			base = pkt.Dts()
		} else if base < 0 {
			base = pkt.Dts()
		}
		if base >= 0 {
			expectedDelta := expectedDeltaForPacket(pkt, s, num, den)
			keyPtsSec := float64(base) * float64(num) / float64(den)
			if projectedSec, ok := projectedPacketSecForSegmentStart(segState, s.InputStream.Index(), base, expectedDelta, num, den, false); ok {
				keyPtsSec = projectedSec
			}
			if !segState.WaitingForAudioSync {
				segState.PendingKeyPTS = keyPtsSec
				segState.WaitingForAudioSync = true
				segState.WaitingAudioSince = time.Now()
				segState.VideoTimeShiftSec = 0
				segState.WaitingForKeyframe = false
				segState.WaitingKeyframeSince = time.Time{}
			}
			bufferPendingVideo(segState, s, pkt)
			tryStartSegmentWithAudioSync(r, segState, streams, sc)
			return nil
		}
	}

	expectedDelta := expectedDeltaForPacket(pkt, s, num, den)
	tl := getTimelineState(segState, s.InputStream.Index())
	origPts := pkt.Pts()
	origDts := pkt.Dts()
	useWallClockVideoTS := isVideo && segState != nil && segState.PreferWallclockVideoTS
	if isVideo && segState != nil && segState.VideoTimeShiftSec != 0 {
		shiftUnits := int64(math.Round(segState.VideoTimeShiftSec * float64(den) / float64(num)))
		if origPts >= 0 {
			origPts += shiftUnits
		}
		if origDts >= 0 {
			origDts += shiftUnits
		}
	}
	if useWallClockVideoTS {
		origPts = -1
		origDts = -1
	}
	base := origPts
	if isVideo {
		if useWallClockVideoTS {
			base = synthesizeVideoBaseFromWall(segState, sc, s.InputStream.Index(), num, den, now, expectedDelta)
		} else {
			base = videoBaseTimestamp(origPts, origDts)
			if base < 0 {
				base = synthesizeVideoBaseFromWall(segState, sc, s.InputStream.Index(), num, den, now, expectedDelta)
			} else {
				clearNoTSVideoState(segState, s.InputStream.Index())
			}
		}
	} else if base < 0 {
		base = origDts
	}
	timingDiscontinuity := false
	origBase := base
	step := expectedDelta
	if step <= 0 && tl != nil {
		step = tl.LastOutDelta
	}
	if step <= 0 {
		step = 1
	}

	offsetLimit := timingGapLimit(num, den, expectedDelta, !isVideo)
	offsetReady := false
	offset := int64(0)
	if tl != nil && tl.Init && origBase >= 0 {
		offset = origBase - tl.LastInPts
		offsetReady = true
	}

	if tl != nil && tl.DiscActive {
		if offsetReady {
			if offset <= offsetLimit && offset >= -offsetLimit {
				tl.DiscClearCount++
				if tl.DiscClearCount >= discClearThreshold {
					tl.DiscActive = false
					tl.DiscClearCount = 0
					uid := ""
					if sc != nil {
						uid = sc.StreamUID
					}
					logging.Infof("HLS timing recovered (uid:%s idx:%d media:%v)", uid, s.InputStream.Index(), s.CachedMediaType)
				}
			} else {
				tl.DiscClearCount = 0
			}
		}
		if tl.Init {
			base = tl.LastInPts + step
		}
	} else if gap, inDelta, limit := detectTimingDiscontinuity(tl, base, expectedDelta, num, den, !isVideo); gap {
		timingDiscontinuity = true
		if tl != nil {
			tl.DiscActive = true
			tl.DiscClearCount = 0
		}
		if tl != nil && tl.Init {
			base = tl.LastInPts + step
		}
		deltaSec := float64(inDelta) * float64(num) / float64(den)
		limitSec := float64(limit) * float64(num) / float64(den)
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf("HLS timing discontinuity detected (uid:%s idx:%d media:%v delta=%.3fs limit=%.3fs)",
			uid, s.InputStream.Index(), s.CachedMediaType, deltaSec, limitSec)
		absDelta := inDelta
		if absDelta < 0 {
			absDelta = -absDelta
		}
		majorLimit := limit * 8
		if majorLimit <= 0 {
			majorLimit = limit
		}
		if absDelta > majorLimit && (isVideo || !hasVideo) {
			needDiscontinuity = true
		}
	}
	if !isVideo && segState.SegmentTransitionAudioSwitch && timingDiscontinuity {
		segState.SegmentAudioTimingDiscontinuity = true
	}

	units := normalizeTimeline(base, tl, num, den, expectedDelta)
	videoPtsUnits := units
	oldUnits := units
	prevOut := int64(0)
	if tl != nil && tl.LastOutDelta > 0 {
		prevOut = oldUnits - tl.LastOutDelta
	}

	if !isVideo && segState != nil && !isCorrupt {
		units = applyAudioAVSync(units, oldUnits, prevOut, tl, segState, num, den, expectedDelta)
	}

	if isVideo {
		dts := units
		pts := dts
		if !useWallClockVideoTS && origPts >= 0 && origDts >= 0 {
			delta := origPts - origDts
			if expectedDelta > 0 {
				if delta < -expectedDelta*4 || delta > expectedDelta*4 {
					delta = 0
				}
			}
			pts = dts + delta
		}
		videoPtsUnits = pts
		pkt.SetDts(dts)
		pkt.SetPts(pts)
		if segState != nil && segState.AVSyncReady {
			segState.AVSyncOffsetSec = 0
			segState.AVSyncReady = false
		}
	} else {
		pkt.SetPts(units)
		pkt.SetDts(units)
	}

	pts := float64(units) * float64(num) / float64(den)
	if isVideo {
		pts = float64(videoPtsUnits) * float64(num) / float64(den)
	}
	if !isVideo && segState != nil && segState.Ctx != nil && segState.StartPTS > 0 && pts < segState.StartPTS-1e-3 {
		return nil
	}
	if segState != nil && !isCorrupt {
		if isVideo {
			segState.LastVideoSec = pts
		} else {
			segState.LastAudioSec = pts
		}
	}
	if isVideo {
		codecID := s.EffectiveCodecID()
		data := pkt.Data()
		hasParamSets := packetHasParamSets(data, codecID, s.NALULengthSize)
		if hasParamSets {
			if prefix := buildVideoParamSetPrefixFromPacket(codecID, data, s.NALULengthSize); len(prefix) > 0 {
				cached := make([]byte, len(prefix))
				copy(cached, prefix)
				s.LastVideoParamSetPrefix = cached
				s.LastVideoParamSetCodecID = codecID
				s.LastVideoParamSetWidth = 0
				s.LastVideoParamSetHeight = 0
				s.LastVideoParamSetProfile = astiav.ProfileUnknown
				if s.InputStream != nil && s.InputStream.CodecParameters() != nil {
					s.LastVideoParamSetWidth = s.InputStream.CodecParameters().Width()
					s.LastVideoParamSetHeight = s.InputStream.CodecParameters().Height()
					s.LastVideoParamSetProfile = s.InputStream.CodecParameters().Profile()
				}
			}
		}
		if isKey || hasParamSets {
			cp := s.InputStream.CodecParameters()
			w := 0
			h := 0
			if cp != nil {
				w = cp.Width()
				h = cp.Height()
			}
			profile := astiav.ProfileUnknown
			if cp != nil {
				profile = cp.Profile()
			}
			if hash, ok := videoParamHashFromPacket(codecID, profile, data, w, h, s.NALULengthSize); ok {
				if segState.LastParamHash == nil {
					segState.LastParamHash = make(map[int]uint64)
				}
				last := segState.LastParamHash[s.InputStream.Index()]
				if last != 0 && last != hash && segState != nil && segState.BytesWritten > 0 {
					needDiscontinuity = true
				}
				segState.LastParamHash[s.InputStream.Index()] = hash
			}
		}
	}
	if segState.Ctx != nil && segState.StreamMap != nil {
		if out, ok := segState.StreamMap[s.InputStream.Index()]; ok && out != nil {
			outCP := out.CodecParameters()
			if outCP == nil {
				return nil
			}
			outID := outCP.CodecID()
			inID := s.EffectiveCodecID()
			if inID != 0 && outID != inID {
				uid := ""
				if sc != nil {
					uid = sc.StreamUID
				}
				logging.Warnf("HLS: stream codec changed in active segment (uid:%s idx:%d %v->%v) - scheduling discontinuity",
					uid, s.InputStream.Index(), outID, inID)
				needDiscontinuity = true
				if s.CachedMediaType == astiav.MediaTypeAudio {
					audioCodecChange = true
					audioCodecFrom = outID
					audioCodecTo = inID
				}
			}
			if isVideo && activeVideoFormatChangeTrackingEnabled(segState, s) {
				outSig := videoCodecSignatureFromCodecParameters(outCP)
				inSig := videoActiveSegmentInputSignature(s)
				if outSig != "" && inSig != "" && outSig != inSig {
					uid := ""
					if sc != nil {
						uid = sc.StreamUID
					}
					logging.Warnf("HLS: video format changed in active segment (uid:%s idx:%d %s->%s) - scheduling discontinuity",
						uid, s.InputStream.Index(), outSig, inSig)
					needDiscontinuity = true
					segState.SegmentActiveVideoFormatChanged = true
					if segState.SegmentTransitionAudioSwitch ||
						segState.AudioTransitionTargetAudioSignature != "" ||
						segState.AudioTransitionBaseAudioSignature != "" {
						segState.PendingAudioSwitchTransition = true
						segState.PendingAudioSwitchRollback = segState.PendingAudioSwitchRollback || segState.SegmentTransitionRollback
					}
				}
			}
		}
	}
	if !isVideo && segState != nil {
		codecID := s.EffectiveCodecID()
		if codecID == astiav.CodecIDAac {
			sr := 0
			ch := 0
			if s.UseTranscode {
				if s.TranscodeSampleRate > 0 {
					sr = s.TranscodeSampleRate
				}
				if s.TranscodeChannelLayout.Channels() > 0 {
					ch = int(s.TranscodeChannelLayout.Channels())
				}
			}
			if sr <= 0 || ch <= 0 {
				cp := s.InputStream.CodecParameters()
				if cp != nil {
					if sr <= 0 {
						sr = int(cp.SampleRate())
					}
					if ch <= 0 {
						ch = int(cp.ChannelLayout().Channels())
					}
				}
			}
			if psr, pch, ok := utils.ParseADTSHeader(pkt.Data()); ok {
				if sr <= 0 || ch <= 0 || sr != psr || ch != pch {
					sr = psr
					ch = pch
				}
			}
			if (sr <= 0 || ch <= 0) && len(s.TranscodeExtraData) > 0 {
				if psr, pch, ok := parseAACASC(s.TranscodeExtraData); ok {
					sr = psr
					ch = pch
				}
			}
			if sr <= 0 || ch <= 0 {
				if cp := s.InputStream.CodecParameters(); cp != nil {
					if psr, pch, ok := parseAACASC(cp.ExtraData()); ok {
						sr = psr
						ch = pch
					}
				}
			}
			idx := s.InputStream.Index()
			if sr > 0 {
				if segState.AudioSampleRateOverride == nil {
					segState.AudioSampleRateOverride = make(map[int]int)
				}
				cur, ok := segState.AudioSampleRateOverride[idx]
				if !ok || cur <= 0 || segState.Ctx == nil {
					segState.AudioSampleRateOverride[idx] = sr
				}
			}
			if ch > 0 {
				layout := channelLayoutFromCount(ch)
				if layout.Channels() > 0 {
					if segState.AudioChannelLayoutOverride == nil {
						segState.AudioChannelLayoutOverride = make(map[int]astiav.ChannelLayout)
					}
					cur, ok := segState.AudioChannelLayoutOverride[idx]
					if !ok || cur.Channels() <= 0 || segState.Ctx == nil {
						segState.AudioChannelLayoutOverride[idx] = layout
					}
				}
			}
			if sr > 0 && ch > 0 {
				if asc := buildAACAudioSpecificConfig(sr, ch); len(asc) > 0 {
					cur := []byte(nil)
					if segState.ExtraDataOverride != nil {
						cur = segState.ExtraDataOverride[idx]
					}
					if len(cur) == 0 || segState.Ctx == nil {
						setExtraDataOverride(segState, idx, asc)
					}
				}
			}
		} else if codecID == astiav.CodecIDMp2 || codecID == astiav.CodecIDMp3 {
			sr := 0
			ch := 0
			if s.UseTranscode {
				if s.TranscodeSampleRate > 0 {
					sr = s.TranscodeSampleRate
				}
				if s.TranscodeChannelLayout.Channels() > 0 {
					ch = int(s.TranscodeChannelLayout.Channels())
				}
			}
			if sr <= 0 || ch <= 0 {
				cp := s.InputStream.CodecParameters()
				if cp != nil {
					if sr <= 0 {
						sr = int(cp.SampleRate())
					}
					if ch <= 0 {
						ch = int(cp.ChannelLayout().Channels())
					}
				}
			}
			if psr, pch, ok := utils.ParseMPEGAudioHeader(pkt.Data()); ok {
				if sr <= 0 || ch <= 0 || sr != psr || ch != pch {
					sr = psr
					ch = pch
				}
			}
			idx := s.InputStream.Index()
			if sr > 0 {
				if segState.AudioSampleRateOverride == nil {
					segState.AudioSampleRateOverride = make(map[int]int)
				}
				cur, ok := segState.AudioSampleRateOverride[idx]
				if !ok || cur <= 0 || segState.Ctx == nil {
					segState.AudioSampleRateOverride[idx] = sr
				}
			}
			if ch > 0 {
				layout := channelLayoutFromCount(ch)
				if layout.Channels() > 0 {
					if segState.AudioChannelLayoutOverride == nil {
						segState.AudioChannelLayoutOverride = make(map[int]astiav.ChannelLayout)
					}
					cur, ok := segState.AudioChannelLayoutOverride[idx]
					if !ok || cur.Channels() <= 0 || segState.Ctx == nil {
						segState.AudioChannelLayoutOverride[idx] = layout
					}
				}
			}
		}
	}
	if !isVideo && segState.SegmentTransitionAudioSwitch {
		validTransitionAudio := isTransitionAudioPacketValid(segState, s, pkt)
		recordTransitionAudioPacketValidation(segState, s.InputStream.Index(), validTransitionAudio)
		if !validTransitionAudio {
			segState.SegmentAudioTimingDiscontinuity = true
			return nil
		}
	}
	if isCorrupt {
		hls.MarkCorruptInputPacket(segState, sc, s.CachedMediaType, s.InputStream.Index())
		return nil
	}
	if isVideo && segState.Ctx != nil && hasVideo &&
		segState.SegmentTransitionAudioSwitch &&
		segState.SegmentVideoPkts == 0 &&
		!isVideoBoundaryStartPacket(pkt, s) {
		segState.WaitingForKeyframe = true
		if segState.WaitingKeyframeSince.IsZero() {
			segState.WaitingKeyframeSince = time.Now()
		}
	}
	if needDiscontinuity && hasVideo && !isVideo && !(audioCodecChange || timingDiscontinuity) {
		needDiscontinuity = false
	}
	if segState.WaitingForKeyframe && hasVideo {
		if !isVideo || !isVideoBoundaryStartPacket(pkt, s) {
			if !isVideo {
				bufferPendingAudio(segState, s, pkt)
			}
			if !forceStartup {
				maybeReconnectOnKeyframeTimeout(r, segState, sc)
			}
			return nil
		}
		segState.WaitingForKeyframe = false
		segState.WaitingKeyframeSince = time.Time{}
	}
	if segState.Ctx == nil && hasVideo {
		if !isVideo || !isKey {
			if !isVideo {
				bufferPendingAudio(segState, s, pkt)
			}
			allowNoKeyStartup := forceStartup && isVideo && !segState.PendingDiscontinuity
			if !allowNoKeyStartup {
				if !forceStartup {
					maybeLogStartupBlocked(segState, sc, now, "waiting for keyframe", startupWaited, isKey, hasAudio)
				}
				maybeReconnectOnKeyframeTimeout(r, segState, sc)
				return nil
			}
			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}
			logging.Warnf("HLS startup fallback (uid:%s): starting without keyframe after %.1fs",
				uid, startupWaited.Seconds())
		}
		segState.WaitingKeyframeSince = time.Time{}
		if !videoConfigReadyForStartWithFallback(segState, s, sc, pkt) && !forceStartup {
			maybeLogStartupBlocked(segState, sc, now, "video config not ready before segment start", startupWaited, isKey, hasAudio)
			return nil
		}
		if !audioConfigReady(segState, streams) {
			if !forceStartup {
				if !isVideo {
					bufferPendingAudio(segState, s, pkt)
				}
				maybeLogStartupBlocked(segState, sc, now, "audio config not ready before segment start", startupWaited, isKey, hasAudio)
				return nil
			}
			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}
			segState.AudioSyncSuppressedUntil = now.Add(audioSyncSuppressionDuration(sc))
			logging.Warnf("HLS startup fallback (uid:%s): forcing video-only startup after %.1fs (audio config unavailable)",
				uid, startupWaited.Seconds())
		}
	}

	segStart := segmentStartForPacket(pts, sc, hasVideo, isVideo, isKey)

	if segState.Ctx == nil && segState.StartPTS == segStart {
		segState.LastPTS = pts
		if segState.LastPtsUnits == nil {
			segState.LastPtsUnits = make(map[int]int64)
		}
		segState.LastPtsUnits[s.InputStream.Index()] = units
		return nil
	}

	if needDiscontinuity && segState != nil {
		reason := "timing discontinuity"
		if audioCodecChange {
			reason = fmt.Sprintf("audio codec changed idx:%d", s.InputStream.Index())
			fromCodec := audioCodecFrom
			toCodec := audioCodecTo
			if fromCodec == 0 && segState.StreamMap != nil {
				if out, ok := segState.StreamMap[s.InputStream.Index()]; ok && out != nil && out.CodecParameters() != nil {
					fromCodec = out.CodecParameters().CodecID()
				}
			}
			if toCodec == 0 {
				toCodec = s.EffectiveCodecID()
			}
			markAudioCodecSwitchTransition(segState, s.InputStream.Index(), fromCodec, toCodec, now)
			if segState.Ctx != nil {
				segState.SegmentEndedByAudioSwitch = true
				if timingDiscontinuity {
					segState.SegmentAudioTimingDiscontinuity = true
				}
			}
		} else if isVideo && s.InputStream != nil && segState.StreamMap != nil {
			reason = fmt.Sprintf("video format changed idx:%d", s.InputStream.Index())
		}
		applyHLSDiscontinuityLocked(segState, sc, hasVideo, reason)
		if audioCodecChange {
			idx := s.InputStream.Index()
			if segState.ExtraDataOverride != nil {
				delete(segState.ExtraDataOverride, idx)
			}
			if segState.AudioSampleRateOverride != nil {
				delete(segState.AudioSampleRateOverride, idx)
			}
			if segState.AudioChannelLayoutOverride != nil {
				delete(segState.AudioChannelLayoutOverride, idx)
			}
		}
		// Preserve the boundary packet for the next segment after discontinuity.
		// Preserve only clean boundary packets. Non-key video packets at
		// discontinuity commonly poison the next segment start.
		if isVideo {
			if isVideoBoundaryStartPacket(pkt, s) {
				bufferPendingVideo(segState, s, pkt)
				if hasAudio && isKey {
					segState.PendingKeyPTS = pts
					segState.WaitingForAudioSync = true
					segState.WaitingAudioSince = time.Now()
					segState.VideoTimeShiftSec = 0
					segState.WaitingForKeyframe = false
					segState.WaitingKeyframeSince = time.Time{}
				}
			} else if hasVideo {
				segState.WaitingForKeyframe = true
				if segState.WaitingKeyframeSince.IsZero() {
					segState.WaitingKeyframeSince = time.Now()
				}
			}
		} else {
			bufferPendingAudio(segState, s, pkt)
		}
		return nil
	}

	applyStaticOverrides(segState, streams, sc)
	applyTranscodeOverride(segState, s)

	if segState.Ctx == nil {
		if segState.StartPTS == segStart {
			segState.LastPTS = pts
			if segState.LastPtsUnits == nil {
				segState.LastPtsUnits = make(map[int]int64)
			}
			segState.LastPtsUnits[s.InputStream.Index()] = units
			return nil
		}

		inStreams := buildSegmentInputStreams(segState, streams, sc)
		if len(inStreams) == 0 {
			return nil
		}
		if !transitionStartCandidateConsistent(segState, streams, sc) {
			return nil
		}

		segState.VideoTimeShiftSec = 0
		segState.WaitingForAudioSync = false
		segState.WaitingAudioSince = time.Time{}
		segState.WaitingForKeyframe = false
		segState.WaitingKeyframeSince = time.Time{}
		segState.PendingKeyPTS = 0

		err := hls.StartNewSegment(segStart, inStreams, sc, segState)
		if err != nil {
			segState.StartPTS = segStart
			osRemoveSafe(segState.TmpPath)
			reportStartSegmentFailure(r, segState, sc, segStart, "initial", err)
			return nil
		}
		clearStartSegmentFailure(segState)

		segState.FirstPTS = segState.StartPTS
		segState.LastPTS = segState.StartPTS
		segState.VideoConfigWaitSince = time.Time{}
		segState.StartupWaitSince = time.Time{}
		segState.LastStartupWarn = time.Time{}
		segState.MuxWriteErrStreak = 0
		segState.LastMuxWriteErrLog = time.Time{}
	}

	if hasVideo && isVideo && pts+1e-3 < segState.StartPTS {
		return nil
	}

	segState.LastPTS = pts
	if segState.LastPtsUnits == nil {
		segState.LastPtsUnits = make(map[int]int64)
	}
	segState.LastPtsUnits[s.InputStream.Index()] = units

	if !segState.RotationReq && sc != nil && isVideo && pts-segState.StartPTS >= float64(sc.SegmentDuration) {
		segState.RotationReq = true
	}

	if segState.RotationReq && isVideo && isKey {
		newStart := segmentStartForPacket(pts, sc, hasVideo, isVideo, isKey)

		if newStart > segState.StartPTS {
			hls.CloseCurrentSegment(segState, sc, newStart)
			if shouldDeferImmediateSegmentRestart(segState) {
				segState.RotationReq = false
				return nil
			}

			inStreams := buildSegmentInputStreams(segState, streams, sc)
			if len(inStreams) == 0 {
				segState.RotationReq = false
				return nil
			}
			if !transitionStartCandidateConsistent(segState, streams, sc) {
				segState.RotationReq = false
				return nil
			}

			segState.VideoTimeShiftSec = 0
			segState.WaitingForAudioSync = false
			segState.WaitingAudioSince = time.Time{}
			segState.WaitingForKeyframe = false
			segState.WaitingKeyframeSince = time.Time{}
			segState.PendingKeyPTS = 0

			if err := hls.StartNewSegment(newStart, inStreams, sc, segState); err != nil {
				segState.StartPTS = newStart
				segState.RotationReq = false
				osRemoveSafe(segState.TmpPath)
				reportStartSegmentFailure(r, segState, sc, newStart, "rotation", err)
				return nil
			}
			clearStartSegmentFailure(segState)
			segState.FirstPTS = segState.StartPTS
			segState.LastPTS = segState.StartPTS
			segState.VideoConfigWaitSince = time.Time{}
			segState.StartupWaitSince = time.Time{}
			segState.LastStartupWarn = time.Time{}
			segState.MuxWriteErrStreak = 0
			segState.LastMuxWriteErrLog = time.Time{}
			segState.RotationReq = false
		}
	}

	writePacketToMuxer(pkt, s, segState, sc, isVideo)
	if isVideo && segState.PendingAudio != nil {
		flushPendingAudio(segState, streams, sc)
	}
	return nil
}
