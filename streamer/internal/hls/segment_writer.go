package hls

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"videostream/internal/logging"

	"videostream/internal/config"

	"github.com/asticode/go-astiav"
)

func fileWriteFunc(f *os.File) func([]byte) (int, error) {
	return func(p []byte) (int, error) {
		return f.Write(p)
	}
}

func dirExists(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	return st.IsDir()
}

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

func rateLimitedLogForTmp(tmp string, msg string) {
	now := time.Now()
	tmpLastLogMu.Lock()
	defer tmpLastLogMu.Unlock()

	if t, ok := tmpLastLog[tmp]; ok {
		if now.Sub(t) < 5*time.Second {
			return
		}
	}
	tmpLastLog[tmp] = now
	// Keep map bounded in long-running processes with recurring path-specific errors.
	if len(tmpLastLog) > 4096 {
		cutoff := now.Add(-10 * time.Minute)
		for k, v := range tmpLastLog {
			if v.Before(cutoff) {
				delete(tmpLastLog, k)
			}
		}
	}
	logging.Warn(msg)
}

func segmentObservedMuxSpan(state *SegmentState) float64 {
	if state == nil {
		return 0
	}
	span := 0.0
	if state.SegmentVideoPkts > 0 {
		videoSpan := state.SegmentLastVideo - state.SegmentFirstVideo
		if videoSpan > span {
			span = videoSpan
		}
	}
	if state.SegmentAudioPkts > 0 {
		audioSpan := state.SegmentLastAudio - state.SegmentFirstAudio
		if audioSpan > span {
			span = audioSpan
		}
	}
	if span < 0 {
		return 0
	}
	return span
}

type segmentDurationDecision struct {
	value           float64
	source          string
	canSnapToTarget bool
	ptsSpan         float64
	wallSpan        float64
	muxSpan         float64
}

func deriveSegmentDuration(state *SegmentState, sc *config.StreamConfig, nextStartPts float64, dataSize int64, now time.Time) segmentDurationDecision {
	decision := segmentDurationDecision{
		value:  minSegmentDurationSec,
		source: "min_fallback",
	}
	if state == nil {
		return decision
	}

	targetDur := 0.0
	if sc != nil && sc.SegmentDuration > 0 {
		targetDur = float64(sc.SegmentDuration)
	}

	decision.ptsSpan = state.LastPTS - state.FirstPTS
	if dataSize > 0 && !state.SegmentStartTime.IsZero() && now.After(state.SegmentStartTime) {
		decision.wallSpan = now.Sub(state.SegmentStartTime).Seconds()
	}
	decision.muxSpan = segmentObservedMuxSpan(state)

	switch {
	case nextStartPts > state.FirstPTS+segmentPtsEpsilon:
		decision.value = nextStartPts - state.FirstPTS
		decision.source = "next_start_pts"
		decision.canSnapToTarget = true
	case decision.ptsSpan > segmentPtsEpsilon:
		decision.value = decision.ptsSpan
		decision.source = "pts_span"
	case decision.muxSpan > segmentPtsEpsilon:
		decision.value = decision.muxSpan
		decision.source = "mux_span"
	case decision.wallSpan > segmentPtsEpsilon:
		decision.value = decision.wallSpan
		decision.source = "wall_clock_no_pts"
	case targetDur > 0:
		decision.value = targetDur
		decision.source = "target_fallback"
	}

	if decision.muxSpan > segmentPtsEpsilon &&
		decision.value > segmentPtsEpsilon {
		ratio := decision.value / decision.muxSpan
		if ratio < 1 {
			ratio = 1 / ratio
		}
		if ratio >= 1.5 && math.Abs(decision.value-decision.muxSpan) >= 1.0 {
			prevSource := decision.source
			decision.value = decision.muxSpan
			decision.source = "mux_span_override_" + prevSource
			decision.canSnapToTarget = false
		}
	}

	if nextStartPts <= state.FirstPTS+segmentPtsEpsilon &&
		decision.wallSpan > segmentPtsEpsilon &&
		decision.value > segmentPtsEpsilon &&
		!strings.HasPrefix(decision.source, "mux_span") &&
		!state.PendingDiscontinuity &&
		!state.SegmentTransitionAudioSwitch &&
		!state.SegmentEndedByAudioSwitch {
		ratio := decision.value / decision.wallSpan
		if ratio < 1 {
			ratio = 1 / ratio
		}
		if ratio >= 1.5 && math.Abs(decision.value-decision.wallSpan) >= 1.0 {
			decision.value = decision.wallSpan
			decision.source = "wall_clock_override_no_next"
			decision.canSnapToTarget = false
		}
	}

	if decision.value <= 0 {
		if decision.wallSpan > segmentPtsEpsilon {
			decision.value = decision.wallSpan
			decision.source = "wall_clock_no_pts"
		} else if targetDur > 0 {
			decision.value = targetDur
			decision.source = "target_fallback"
		} else {
			decision.value = minSegmentDurationSec
			decision.source = "min_fallback"
		}
		decision.canSnapToTarget = false
	}

	return decision
}

func segmentCodecSignatureFromState(state *SegmentState) string {
	if state == nil || len(state.StreamMap) == 0 {
		return ""
	}
	inIdx := make([]int, 0, len(state.StreamMap))
	for idx := range state.StreamMap {
		inIdx = append(inIdx, idx)
	}
	sort.Ints(inIdx)

	parts := make([]string, 0, len(inIdx))
	for _, idx := range inIdx {
		out := state.StreamMap[idx]
		if out == nil || out.CodecParameters() == nil {
			continue
		}
		cp := out.CodecParameters()
		mt, ok := state.OutStreamMedia[out.Index()]
		if !ok {
			mt = cp.MediaType()
		}
		switch mt {
		case astiav.MediaTypeVideo:
			profile := cp.Profile()
			if profile != astiav.ProfileUnknown {
				parts = append(parts, fmt.Sprintf("v:%d:%d:%d:%d", cp.CodecID(), cp.Width(), cp.Height(), profile))
			} else {
				parts = append(parts, fmt.Sprintf("v:%d:%d:%d", cp.CodecID(), cp.Width(), cp.Height()))
			}
		case astiav.MediaTypeAudio:
			parts = append(parts, fmt.Sprintf("a:%d:%d:%d", cp.CodecID(), cp.SampleRate(), cp.ChannelLayout().Channels()))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

func shouldForceDiscontinuityByCodecSignature(state *SegmentState, currentSignature string) bool {
	if state == nil || state.PendingDiscontinuity {
		return false
	}
	if !state.HasLastPublishedCodecSignature || state.LastPublishedCodecSignature == "" || currentSignature == "" {
		return false
	}
	return state.LastPublishedCodecSignature != currentSignature
}

// opens a new MPEG-TS file and initializes the muxer context.
func StartNewSegment(startPts float64, inStreams map[int]*astiav.Stream, sc *config.StreamConfig, state *SegmentState) error {
	if sc == nil || state == nil {
		return fmt.Errorf("StartNewSegment: nil args")
	}

	if state.Ctx != nil {
		if state.Pb != nil {
			state.Pb.Free()
			state.Pb = nil
		}
		state.Ctx.Free()
		state.Ctx = nil
	}
	if state.File != nil {
		_ = state.File.Close()
		state.File = nil
	}

	ctx, err := astiav.AllocOutputFormatContext(nil, "mpegts", "")
	if err != nil {
		state.StartPTS = startPts
		rateLimitedLogForTmp("", fmt.Sprintf("StartNewSegment: alloc output ctx failed start=%.3f: %v", startPts, err))
		return fmt.Errorf("alloc output ctx: %w", err)
	}
	if ctx == nil {
		state.StartPTS = startPts
		rateLimitedLogForTmp("", fmt.Sprintf("StartNewSegment: output ctx is nil start=%.3f", startPts))
		return fmt.Errorf("output ctx is nil")
	}

	if state.BaseWallTime.IsZero() || (state.PendingDiscontinuity && !state.DiscontinuityResetDone) {
		state.BaseWallTime = time.Now()
		state.BasePTS = startPts
		if state.PendingDiscontinuity {
			ResetBitrateAt(sc.StreamUID, state.BaseWallTime)
			logging.Infof("HLS wall-clock base reset after discontinuity uid=%s start=%.3f", sc.StreamUID, startPts)
			state.DiscontinuityResetDone = true
		}
	}

	segWallTime := time.Now()
	if !state.LastWallTime.IsZero() && !segWallTime.After(state.LastWallTime) {
		segWallTime = state.LastWallTime.Add(time.Second)
	}
	state.LastWallTime = segWallTime
	state.CurrentHourRel = buildHourRel(segWallTime)

	if !dirExists(sc.OutputDir) {
		ctx.Free()
		state.StartPTS = startPts
		rateLimitedLogForTmp(sc.OutputDir, fmt.Sprintf("StartNewSegment: output dir missing for stream=%s dir=%s", sc.StreamUID, sc.OutputDir))
		return fmt.Errorf("StartNewSegment: output dir missing: %s", sc.OutputDir)
	}

	fullHourDir := filepath.Join(sc.OutputDir, state.CurrentHourRel)
	if err := os.MkdirAll(fullHourDir, 0755); err != nil {
		ctx.Free()
		state.StartPTS = startPts
		rateLimitedLogForTmp(fullHourDir, fmt.Sprintf("StartNewSegment: mkdir failed for %s start=%.3f: %v", fullHourDir, startPts, err))
		return fmt.Errorf("StartNewSegment: mkdir failed for %s: %w", fullHourDir, err)
	}

	name, _ := generateSegmentNameAt(fullHourDir, segWallTime, 999)
	tmpPath := filepath.Join(fullHourDir, name+tmpSuffix)

	f, err := os.Create(tmpPath)
	if err != nil {
		ctx.Free()
		state.StartPTS = startPts
		rateLimitedLogForTmp(tmpPath, fmt.Sprintf("StartNewSegment: create tmp file failed tmp=%s start=%.3f: %v", tmpPath, startPts, err))
		return fmt.Errorf("create tmp file: %w", err)
	}

	ioCtx, err := astiav.AllocIOContext(32*1024, true, nil, nil, fileWriteFunc(f))
	if err != nil {
		f.Close()
		ctx.Free()
		state.StartPTS = startPts
		rateLimitedLogForTmp(tmpPath, fmt.Sprintf("StartNewSegment: alloc io ctx failed tmp=%s start=%.3f: %v", tmpPath, startPts, err))
		return fmt.Errorf("alloc io ctx: %w", err)
	}
	ctx.SetPb(ioCtx)

	if state.LivePlaylist == nil {
		loadLivePlaylistIfExists(state, sc)
		if state.Resumed {
			if lastNonEmptyLine(state.LivePlaylist) != "#EXT-X-DISCONTINUITY" {
				state.PendingDiscontinuity = true
			}
		}
	}

	state.StreamMap = make(map[int]*astiav.Stream)

	orderedVideoIdx := make([]int, 0, len(inStreams))
	orderedAudioIdx := make([]int, 0, len(inStreams))
	for inIdx, inStream := range inStreams {
		if inStream == nil || inStream.CodecParameters() == nil {
			continue
		}
		switch inStream.CodecParameters().MediaType() {
		case astiav.MediaTypeVideo:
			orderedVideoIdx = append(orderedVideoIdx, inIdx)
		case astiav.MediaTypeAudio:
			orderedAudioIdx = append(orderedAudioIdx, inIdx)
		}
	}
	sort.Ints(orderedVideoIdx)
	sort.Ints(orderedAudioIdx)
	orderedInIdx := append(orderedVideoIdx, orderedAudioIdx...)
	state.OutStreamMedia = make(map[int]astiav.MediaType)

	for _, inIdx := range orderedInIdx {
		inStream := inStreams[inIdx]
		mt := inStream.CodecParameters().MediaType()
		if mt != astiav.MediaTypeVideo && mt != astiav.MediaTypeAudio {
			continue
		}

		targetCodecID := inStream.CodecParameters().CodecID()
		if state.CodecOverride != nil {
			if cid, ok := state.CodecOverride[inIdx]; ok && cid != 0 {
				targetCodecID = cid
			}
		}

		allowed := false
		if mt == astiav.MediaTypeVideo {
			switch targetCodecID {
			case astiav.CodecIDH264, astiav.CodecIDHevc, astiav.CodecIDMpeg2Video:
				allowed = true
			}
		} else {
			allowed = isSupportedHLSTSAudioCodec(targetCodecID)
		}

		if !allowed {
			logging.Debugf("StartNewSegment: skipping unsupported stream uid=%s index=%d media=%v inputCodec=%v targetCodec=%v",
				sc.StreamUID, inIdx, mt, inStream.CodecParameters().CodecID(), targetCodecID)
			continue
		}

		aacSampleRate := 0
		aacChannels := 0
		aacASC := []byte(nil)
		if mt == astiav.MediaTypeAudio && targetCodecID == astiav.CodecIDAac {
			sr, ch, asc, ok := resolveAACSegmentConfig(inIdx, inStream, state)
			if !ok {
				logging.Warnf("StartNewSegment: skipping AAC stream with unresolved config index=%d", inIdx)
				continue
			}
			aacSampleRate = sr
			aacChannels = ch
			aacASC = asc
		}

		outStream := ctx.NewStream(nil)
		if outStream == nil {
			ioCtx.Free()
			ctx.Free()
			f.Close()
			state.StartPTS = startPts
			rateLimitedLogForTmp(tmpPath, fmt.Sprintf("StartNewSegment: new stream nil start=%.3f", startPts))
			return fmt.Errorf("new stream nil")
		}
		if err := inStream.CodecParameters().Copy(outStream.CodecParameters()); err != nil {
			ioCtx.Free()
			ctx.Free()
			f.Close()
			state.StartPTS = startPts
			rateLimitedLogForTmp(tmpPath, fmt.Sprintf("StartNewSegment: copy codec params failed start=%.3f: %v", startPts, err))
			return fmt.Errorf("copy codec params: %w", err)
		}
		outStream.CodecParameters().SetCodecTag(0)

		if targetCodecID != 0 {
			outStream.CodecParameters().SetCodecID(targetCodecID)
		}
		if state.ExtraDataOverride != nil {
			if extra, ok := state.ExtraDataOverride[inIdx]; ok && len(extra) > 0 {
				if err := outStream.CodecParameters().SetExtraData(extra); err != nil {
					logging.Warnf("StartNewSegment: failed to set override extradata index=%d: %v", inIdx, err)
				}
			}
		}
		if mt == astiav.MediaTypeAudio {
			if state.AudioSampleRateOverride != nil {
				if sr, ok := state.AudioSampleRateOverride[inIdx]; ok && sr > 0 {
					outStream.CodecParameters().SetSampleRate(sr)
				}
			}
			if state.AudioChannelLayoutOverride != nil {
				if layout, ok := state.AudioChannelLayoutOverride[inIdx]; ok && layout.Channels() > 0 {
					outStream.CodecParameters().SetChannelLayout(layout)
				}
			}
		}
		if outStream.CodecParameters().CodecID() == astiav.CodecIDAac {
			if aacSampleRate > 0 {
				outStream.CodecParameters().SetSampleRate(aacSampleRate)
			}
			if layout := channelLayoutFromCount(aacChannels); layout.Channels() > 0 {
				outStream.CodecParameters().SetChannelLayout(layout)
			}
			if len(aacASC) > 0 {
				if err := outStream.CodecParameters().SetExtraData(aacASC); err != nil {
					logging.Warnf("StartNewSegment: failed to set AAC extradata index=%d sr=%d ch=%d: %v", inIdx, aacSampleRate, aacChannels, err)
				}
			}
		}

		tb := inStream.TimeBase()
		if !(tb.Num() == 0 && tb.Den() == 0) {
			outStream.SetTimeBase(tb)
		}

		state.StreamMap[inIdx] = outStream
		state.OutStreamMedia[outStream.Index()] = mt
	}

	dict := astiav.NewDictionary()
	if dict != nil {
		dict.Set("mpegts_flags", "resend_headers", 0)
	}

	if err := ctx.WriteHeader(dict); err != nil {
		if dict != nil {
			dict.Free()
		}
		ioCtx.Free()
		f.Close()
		ctx.Free()
		state.StartPTS = startPts
		rateLimitedLogForTmp(tmpPath, fmt.Sprintf("StartNewSegment: write header failed tmp=%s start=%.3f: %v", tmpPath, startPts, err))
		return fmt.Errorf("write header: %w", err)
	}
	if dict != nil {
		dict.Free()
	}

	state.Ctx = ctx
	state.Pb = ioCtx
	state.File = f
	state.TmpPath = tmpPath
	state.StartPTS = startPts
	state.FirstPTS = startPts
	state.LastPTS = startPts
	state.RotationReq = false
	state.LastPtsUnits = make(map[int]int64)
	state.LastMuxerDts = make(map[int]int64)

	now := time.Now()
	state.SegmentStartTime = now
	state.LastWriteTime = time.Time{} // Zero value means no data yet
	state.BytesWritten = 0
	state.SegmentVideoPkts = 0
	state.SegmentAudioPkts = 0
	state.SegmentFirstVideo = 0
	state.SegmentLastVideo = 0
	state.SegmentFirstAudio = 0
	state.SegmentLastAudio = 0
	state.SegmentFirstVideoWritten = false
	state.SegmentFirstVideoHasParamSets = false
	state.SegmentFirstVideoIsKey = false
	state.SegmentStartCodecSignature = segmentCodecSignatureFromState(state)
	state.SegmentStartSignatureChanged = state.HasLastPublishedCodecSignature &&
		state.LastPublishedCodecSignature != "" &&
		state.SegmentStartCodecSignature != "" &&
		state.LastPublishedCodecSignature != state.SegmentStartCodecSignature
	state.SegmentActiveVideoFormatChanged = false
	state.SegmentVideoTSCorrections = 0
	state.SegmentAudioTSCorrections = 0
	state.SegmentTransitionAudioSwitch = state.PendingAudioSwitchTransition
	state.SegmentTransitionRollback = state.PendingAudioSwitchRollback
	state.PendingAudioSwitchTransition = false
	state.PendingAudioSwitchRollback = false
	state.SegmentEndedByAudioSwitch = false
	state.SegmentAudioTimingDiscontinuity = false
	state.SegmentAudioValidPackets = make(map[int]int64)
	state.SegmentAudioInvalidPackets = make(map[int]int64)
	if state.SegmentTransitionAudioSwitch {
		ensureAudioTransitionTargetSignature(state)
	}
	state.StartupWaitSince = time.Time{}
	state.LastStartupWarn = time.Time{}
	state.MuxWriteErrStreak = 0
	state.LastMuxWriteErrLog = time.Time{}

	logging.Debugf("startNewSegment: start=%.3f hour=%s tmp=%s", state.StartPTS, state.CurrentHourRel, tmpPath)
	return nil
}

// finalizes and renames the current segment, updating the playlist.
func CloseCurrentSegment(state *SegmentState, sc *config.StreamConfig, nextStartPts float64) {
	if state == nil || state.Ctx == nil || sc == nil {
		return
	}
	defer resetSegmentTransitionRuntime(state)

	writeTrailerErr := state.Ctx.WriteTrailer()
	if writeTrailerErr != nil {
		rateLimitedLogForTmp(state.TmpPath, fmt.Sprintf("write trailer failed: %v", writeTrailerErr))
		if isNoSpaceErr(writeTrailerErr) {
			if state.TmpPath != "" {
				_ = os.Remove(state.TmpPath)
			}
		}
	}

	if state.Pb != nil {
		state.Pb.Free()
		state.Pb = nil
	} else {
		if pb := state.Ctx.Pb(); pb != nil {
			state.Ctx.SetPb(nil)
			pb.Free()
		}
	}

	if state.File != nil {
		_ = state.File.Sync()
		_ = state.File.Close()
	}

	hourRel := state.CurrentHourRel
	if hourRel == "" {
		hourRel = buildHourRel(time.Now())
		state.CurrentHourRel = hourRel
	}

	if !dirExists(sc.OutputDir) {
		if state.TmpPath != "" {
			_ = os.Remove(state.TmpPath)
		}
		state.Ctx.Free()
		state.Ctx = nil
		state.File = nil
		state.StreamMap = nil
		state.FirstPTS = 0
		state.LastPTS = 0
		state.LastPtsUnits = nil
		state.LastMuxerDts = nil
		return
	}

	fullDir := filepath.Join(sc.OutputDir, hourRel)
	if err := os.MkdirAll(fullDir, 0755); err != nil {
		rateLimitedLogForTmp(fullDir, fmt.Sprintf("CloseCurrentSegment: mkdir %s failed: %v", fullDir, err))
	}

	finalPath := strings.TrimSuffix(state.TmpPath, tmpSuffix)

	var dataSize int64
	if info, err := os.Stat(state.TmpPath); err == nil {
		dataSize = info.Size()
	}
	closeNow := time.Now()
	durationDecision := deriveSegmentDuration(state, sc, nextStartPts, dataSize, closeNow)
	dur := durationDecision.value
	if strings.Contains(durationDecision.source, "override") {
		logging.Warnf("CloseCurrentSegment: duration override uid=%s path=%s source=%s dur=%.3f dur_pts=%.3f dur_mux=%.3f dur_wall=%.3f",
			sc.StreamUID, state.TmpPath, durationDecision.source, dur, durationDecision.ptsSpan, durationDecision.muxSpan, durationDecision.wallSpan)
	}
	updateWallclockVideoTimestampPreference(state, sc, state.TmpPath, dur, dataSize, state.SegmentStartTime, closeNow)

	if dur <= 0 {
		if sc.SegmentDuration > 0 {
			dur = float64(sc.SegmentDuration)
		} else {
			dur = minSegmentDurationSec
		}
	}

	if dropTransition, dropReason := shouldDropTransitionSegment(state, sc, dur); dropTransition {
		waitForVideoBoundary := segmentRequiresVideoParamSets(state)
		// Transition codec flaps are handled in-place by discontinuity and segment
		// drop. Never escalate them into input reconnect.
		suppressReconnectForTransitionDrop(state)
		logging.Warnf("CloseCurrentSegment: dropping transition segment uid=%s path=%s dur=%.3fs reason=%s",
			sc.StreamUID, state.TmpPath, dur, dropReason)
		_ = os.Remove(state.TmpPath)
		state.Ctx.Free()
		state.Ctx = nil
		state.File = nil
		state.StreamMap = nil
		state.OutStreamMedia = nil
		state.StartPTS = 0
		state.FirstPTS = 0
		state.LastPTS = 0
		state.LastPtsUnits = nil
		state.LastMuxerDts = nil
		state.LastMuxerPts = nil
		state.LastVideoSec = 0
		state.LastAudioSec = 0
		state.WaitingForAudioSync = false
		state.WaitingAudioSince = time.Time{}
		state.WaitingForKeyframe = false
		state.WaitingKeyframeSince = time.Time{}
		state.PendingKeyPTS = 0
		state.VideoTimeShiftSec = 0
		state.VideoConfigWaitSince = time.Time{}
		state.StartupWaitSince = time.Time{}
		state.LastStartupWarn = time.Time{}
		state.MuxWriteErrStreak = 0
		state.LastMuxWriteErrLog = time.Time{}
		state.SegmentVideoPkts = 0
		state.SegmentAudioPkts = 0
		state.SegmentFirstVideo = 0
		state.SegmentLastVideo = 0
		state.SegmentFirstAudio = 0
		state.SegmentLastAudio = 0
		state.SegmentFirstVideoWritten = false
		state.SegmentFirstVideoHasParamSets = false
		state.SegmentFirstVideoIsKey = false
		state.PendingDiscontinuity = true
		state.PendingAudioSwitchTransition = true
		state.PendingAudioSwitchRollback = false
		state.DiscontinuityResetDone = false
		state.WaitingForKeyframe = waitForVideoBoundary
		if waitForVideoBoundary {
			state.WaitingKeyframeSince = time.Now()
		} else {
			state.WaitingKeyframeSince = time.Time{}
		}
		return
	}

	if dataSize == 0 {
		logging.Debugf("CloseCurrentSegment: skipping tiny/empty segment %s dur=%.3f bytes=%d (will NOT write)", state.TmpPath, dur, dataSize)
		_ = os.Remove(state.TmpPath)
		state.Ctx.Free()
		state.Ctx = nil
		state.File = nil
		state.StreamMap = nil
		state.OutStreamMedia = nil
		state.StartPTS = 0
		state.FirstPTS = 0
		state.LastPTS = 0
		state.LastPtsUnits = nil
		state.LastMuxerDts = nil
		state.LastMuxerPts = nil
		state.LastVideoSec = 0
		state.LastAudioSec = 0
		state.WaitingForAudioSync = false
		state.WaitingAudioSince = time.Time{}
		state.WaitingForKeyframe = false
		state.WaitingKeyframeSince = time.Time{}
		state.PendingKeyPTS = 0
		state.VideoTimeShiftSec = 0
		state.VideoConfigWaitSince = time.Time{}
		state.StartupWaitSince = time.Time{}
		state.LastStartupWarn = time.Time{}
		state.MuxWriteErrStreak = 0
		state.LastMuxWriteErrLog = time.Time{}
		state.SegmentVideoPkts = 0
		state.SegmentAudioPkts = 0
		state.SegmentFirstVideo = 0
		state.SegmentLastVideo = 0
		state.SegmentFirstAudio = 0
		state.SegmentLastAudio = 0
		return
	}

	if dur < minSegmentDurationSec {
		logging.Debugf("CloseCurrentSegment: skipping short segment %s dur=%.3f bytes=%d (will NOT write)", state.TmpPath, dur, dataSize)
		_ = os.Remove(state.TmpPath)
		state.Ctx.Free()
		state.Ctx = nil
		state.File = nil
		state.StreamMap = nil
		state.OutStreamMedia = nil
		state.StartPTS = 0
		state.FirstPTS = 0
		state.LastPTS = 0
		state.LastPtsUnits = nil
		state.LastMuxerDts = nil
		state.LastMuxerPts = nil
		state.LastVideoSec = 0
		state.LastAudioSec = 0
		state.WaitingForAudioSync = false
		state.WaitingAudioSince = time.Time{}
		state.WaitingForKeyframe = false
		state.WaitingKeyframeSince = time.Time{}
		state.PendingKeyPTS = 0
		state.VideoTimeShiftSec = 0
		state.VideoConfigWaitSince = time.Time{}
		state.StartupWaitSince = time.Time{}
		state.LastStartupWarn = time.Time{}
		state.MuxWriteErrStreak = 0
		state.LastMuxWriteErrLog = time.Time{}
		state.SegmentVideoPkts = 0
		state.SegmentAudioPkts = 0
		state.SegmentFirstVideo = 0
		state.SegmentLastVideo = 0
		state.SegmentFirstAudio = 0
		state.SegmentLastAudio = 0
		return
	}

	if sc.SegmentDuration > 0 {
		maxAllowedDur := float64(sc.SegmentDuration) * 4
		if maxAllowedDur < 20 {
			maxAllowedDur = 20
		}
		if dur > maxAllowedDur {
			reason := fmt.Sprintf("invalid segment duration (dur=%.3fs target=%ds)", dur, sc.SegmentDuration)
			markInvalidAVSegment(state, reason)
			logging.Warnf("CloseCurrentSegment: dropping segment with insane duration uid=%s path=%s dur=%.3fs target=%ds",
				sc.StreamUID, state.TmpPath, dur, sc.SegmentDuration)
			_ = os.Remove(state.TmpPath)
			state.Ctx.Free()
			state.Ctx = nil
			state.File = nil
			state.StreamMap = nil
			state.OutStreamMedia = nil
			state.StartPTS = 0
			state.FirstPTS = 0
			state.LastPTS = 0
			state.LastPtsUnits = nil
			state.LastMuxerDts = nil
			state.LastMuxerPts = nil
			state.LastVideoSec = 0
			state.LastAudioSec = 0
			state.WaitingForAudioSync = false
			state.WaitingAudioSince = time.Time{}
			state.WaitingForKeyframe = false
			state.WaitingKeyframeSince = time.Time{}
			state.PendingKeyPTS = 0
			state.VideoTimeShiftSec = 0
			state.StartupWaitSince = time.Time{}
			state.LastStartupWarn = time.Time{}
			state.MuxWriteErrStreak = 0
			state.LastMuxWriteErrLog = time.Time{}
			state.SegmentVideoPkts = 0
			state.SegmentAudioPkts = 0
			state.SegmentFirstVideo = 0
			state.SegmentLastVideo = 0
			state.SegmentFirstAudio = 0
			state.SegmentLastAudio = 0
			state.PendingDiscontinuity = true
			state.DiscontinuityResetDone = false
			return
		}
	}

	if len(state.OutStreamMedia) > 0 {
		hasVideo := false
		hasAudio := false
		for _, mt := range state.OutStreamMedia {
			if mt == astiav.MediaTypeVideo {
				hasVideo = true
			} else if mt == astiav.MediaTypeAudio {
				hasAudio = true
			}
		}
		if hasVideo && hasAudio {
			missingVideo := state.SegmentVideoPkts == 0
			missingAudio := state.SegmentAudioPkts == 0
			if missingVideo || missingAudio {
				if missingAudio && !missingVideo {
					suppressFor := audioSyncSuppressionDuration(sc)
					until := time.Now().Add(suppressFor)
					if until.After(state.AudioSyncSuppressedUntil) {
						state.AudioSyncSuppressedUntil = until
					}
					logging.Warnf("CloseCurrentSegment: audio missing, keeping video-only segment uid=%s path=%s video_pkts=%d audio_pkts=%d suppress_for=%s",
						sc.StreamUID, state.TmpPath, state.SegmentVideoPkts, state.SegmentAudioPkts, suppressFor)
				} else {
					reason := fmt.Sprintf("invalid av segment (video_pkts=%d audio_pkts=%d)", state.SegmentVideoPkts, state.SegmentAudioPkts)
					markInvalidAVSegment(state, reason)
					logging.Warnf("CloseCurrentSegment: dropping invalid A/V segment %s video_pkts=%d audio_pkts=%d",
						state.TmpPath, state.SegmentVideoPkts, state.SegmentAudioPkts)
					_ = os.Remove(state.TmpPath)
					state.Ctx.Free()
					state.Ctx = nil
					state.File = nil
					state.StreamMap = nil
					state.OutStreamMedia = nil
					state.FirstPTS = 0
					state.LastPTS = 0
					state.LastPtsUnits = nil
					state.LastMuxerDts = nil
					state.LastMuxerPts = nil
					state.LastVideoSec = 0
					state.LastAudioSec = 0
					state.WaitingForAudioSync = false
					state.WaitingAudioSince = time.Time{}
					state.WaitingForKeyframe = false
					state.WaitingKeyframeSince = time.Time{}
					state.PendingKeyPTS = 0
					state.VideoTimeShiftSec = 0
					state.StartupWaitSince = time.Time{}
					state.LastStartupWarn = time.Time{}
					state.MuxWriteErrStreak = 0
					state.LastMuxWriteErrLog = time.Time{}
					state.SegmentVideoPkts = 0
					state.SegmentAudioPkts = 0
					state.SegmentFirstVideo = 0
					state.SegmentLastVideo = 0
					state.SegmentFirstAudio = 0
					state.SegmentLastAudio = 0
					state.PendingDiscontinuity = true
					state.DiscontinuityResetDone = false
					return
				}
			}
			if !missingVideo && !missingAudio {
				startSkew := state.SegmentFirstVideo - state.SegmentFirstAudio
				if startSkew < 0 {
					startSkew = -startSkew
				}
				endSkew := state.SegmentLastVideo - state.SegmentLastAudio
				if endSkew < 0 {
					endSkew = -endSkew
				}
				if startSkew > 0.75 || endSkew > 0.75 {
					reason := fmt.Sprintf("invalid av skew segment (start=%.3fs end=%.3fs)", startSkew, endSkew)
					markInvalidAVSegment(state, reason)
					logging.Warnf("CloseCurrentSegment: dropping segment with A/V desync uid=%s path=%s start_skew=%.3fs end_skew=%.3fs",
						sc.StreamUID, state.TmpPath, startSkew, endSkew)
					_ = os.Remove(state.TmpPath)
					state.Ctx.Free()
					state.Ctx = nil
					state.File = nil
					state.StreamMap = nil
					state.OutStreamMedia = nil
					state.FirstPTS = 0
					state.LastPTS = 0
					state.LastPtsUnits = nil
					state.LastMuxerDts = nil
					state.LastMuxerPts = nil
					state.LastVideoSec = 0
					state.LastAudioSec = 0
					state.WaitingForAudioSync = false
					state.WaitingAudioSince = time.Time{}
					state.WaitingForKeyframe = false
					state.WaitingKeyframeSince = time.Time{}
					state.PendingKeyPTS = 0
					state.VideoTimeShiftSec = 0
					state.StartupWaitSince = time.Time{}
					state.LastStartupWarn = time.Time{}
					state.MuxWriteErrStreak = 0
					state.LastMuxWriteErrLog = time.Time{}
					state.SegmentVideoPkts = 0
					state.SegmentAudioPkts = 0
					state.SegmentFirstVideo = 0
					state.SegmentLastVideo = 0
					state.SegmentFirstAudio = 0
					state.SegmentLastAudio = 0
					state.PendingDiscontinuity = true
					state.DiscontinuityResetDone = false
					return
				}
			}
		}
	}
	if sc.SegmentDuration > 0 && dur > 0 {
		targetDur := float64(sc.SegmentDuration)
		diff := dur - targetDur
		if diff < 0 {
			diff = -diff
		}
		if durationDecision.canSnapToTarget && diff <= 0.75 {
			dur = targetDur
		}
	}

	if err := os.Rename(state.TmpPath, finalPath); err != nil {
		rateLimitedLogForTmp(state.TmpPath, fmt.Sprintf("write segment rename failed: %v", err))
		_ = os.Remove(state.TmpPath)
		if isNoSpaceErr(err) {
		}
	} else {
		relPath := filepath.ToSlash(filepath.Join(hourRel, filepath.Base(finalPath)))
		clearInvalidAVSegmentState(state)
		logging.Debugf("wrote %s (%d bytes) dur=%.3f", finalPath, dataSize, dur)
		state.CompletedSegments++
		state.LastCompletedAt = time.Now()
		AddBitrateSampleAt(sc.StreamUID, dataSize, dur, time.Now())

		currentSignature := segmentCodecSignatureFromState(state)
		signatureChanged := shouldForceDiscontinuityByCodecSignature(state, currentSignature)
		if signatureChanged {
			logging.Warnf("CloseCurrentSegment: forcing discontinuity due published codec signature change uid=%s path=%s prev=%s current=%s",
				sc.StreamUID, finalPath, state.LastPublishedCodecSignature, currentSignature)
		}

		wasPending := state.PendingDiscontinuity || signatureChanged
		if wasPending {
			state.LivePlaylist = append(state.LivePlaylist, "#EXT-X-DISCONTINUITY")
			state.PendingDiscontinuity = false
		}
		state.DiscontinuityResetDone = false
		state.LivePlaylist = append(state.LivePlaylist, fmt.Sprintf("#EXTINF:%.3f,", dur), relPath)
		state.LivePlaylist = trimLivePlaylist(state, sc.SegmentDuration)
		WriteLivePlaylist(state, sc)

		newEntry := ArchiveEntry{
			Duration:      dur,
			Filename:      filepath.Base(finalPath),
			Discontinuity: wasPending,
		}
		if err := AppendHourArchive(fullDir, newEntry); err != nil {
			logging.Warnf("append hour archive failed: %v", err)
		}
		if currentSignature != "" {
			state.LastPublishedCodecSignature = currentSignature
			state.HasLastPublishedCodecSignature = true
		}
		if !state.SegmentTransitionAudioSwitch && !state.SegmentEndedByAudioSwitch {
			clearAudioTransitionSequence(state)
		}
		state.StartPTS = 0
	}

	state.Ctx.Free()
	state.Ctx = nil
	state.File = nil
	state.StreamMap = nil
	state.OutStreamMedia = nil
	state.FirstPTS = 0
	state.LastPTS = 0
	state.LastPtsUnits = nil
	state.LastMuxerDts = nil
	state.LastMuxerPts = nil
	state.LastVideoSec = 0
	state.LastAudioSec = 0
	state.AVSyncOffsetSec = 0
	state.AVSyncReady = false
	state.WaitingForAudioSync = false
	state.WaitingAudioSince = time.Time{}
	state.WaitingForKeyframe = false
	state.WaitingKeyframeSince = time.Time{}
	state.PendingKeyPTS = 0
	state.VideoTimeShiftSec = 0
	state.VideoConfigWaitSince = time.Time{}
	state.StartupWaitSince = time.Time{}
	state.LastStartupWarn = time.Time{}
	state.MuxWriteErrStreak = 0
	state.LastMuxWriteErrLog = time.Time{}
	state.SegmentVideoPkts = 0
	state.SegmentAudioPkts = 0
	state.SegmentFirstVideo = 0
	state.SegmentLastVideo = 0
	state.SegmentFirstAudio = 0
	state.SegmentLastAudio = 0
	state.SegmentFirstVideoWritten = false
	state.SegmentFirstVideoHasParamSets = false
	state.SegmentFirstVideoIsKey = false
}

func updateWallclockVideoTimestampPreference(state *SegmentState, sc *config.StreamConfig, path string, dur float64, dataSize int64, segmentStart time.Time, now time.Time) {
	if state == nil || dataSize <= 0 || dur <= 0 || segmentStart.IsZero() || !now.After(segmentStart) {
		return
	}
	wallDur := now.Sub(segmentStart).Seconds()
	if wallDur <= 0 {
		return
	}

	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}

	mismatch := wallDur > dur+1.0 && wallDur/dur >= 1.2
	if mismatch {
		if !state.PreferWallclockVideoTS {
			state.PreferWallclockVideoTS = true
			logging.Warnf("CloseCurrentSegment: enabling wall-clock video timestamps uid=%s path=%s pts_dur=%.3f wall_dur=%.3f", uid, path, dur, wallDur)
		}
		return
	}
}

// stops the current segment without adding it to the playlist.
func AbortCurrentSegment(state *SegmentState) {
	if state == nil {
		return
	}
	defer resetSegmentTransitionRuntime(state)

	if state.Ctx != nil {
		if state.Pb != nil {
			state.Pb.Free()
			state.Pb = nil
		} else {
			if pb := state.Ctx.Pb(); pb != nil {
				state.Ctx.SetPb(nil)
				pb.Free()
			}
		}
		state.Ctx.Free()
		state.Ctx = nil
	}

	if state.File != nil {
		_ = state.File.Close()
		state.File = nil
	}

	if state.TmpPath != "" {
		logging.Warnf("AbortCurrentSegment: removing aborted segment %s", state.TmpPath)
		_ = os.Remove(state.TmpPath)
		state.TmpPath = ""
	}

	state.StreamMap = nil
	state.OutStreamMedia = nil
	state.FirstPTS = 0
	state.LastPTS = 0
	state.LastPtsUnits = nil
	state.LastMuxerDts = nil
	state.LastMuxerPts = nil
	state.LastParamHash = nil
	MarkTimelineDiscontinuity(state)
	state.LastVideoSec = 0
	state.LastAudioSec = 0
	state.AVSyncOffsetSec = 0
	state.AVSyncReady = false
	state.WaitingForAudioSync = false
	state.WaitingAudioSince = time.Time{}
	state.WaitingForKeyframe = false
	state.WaitingKeyframeSince = time.Time{}
	state.PendingKeyPTS = 0
	state.VideoTimeShiftSec = 0
	state.VideoConfigWaitSince = time.Time{}
	state.StartupWaitSince = time.Time{}
	state.LastStartupWarn = time.Time{}
	state.MuxWriteErrStreak = 0
	state.LastMuxWriteErrLog = time.Time{}
	state.SegmentVideoPkts = 0
	state.SegmentAudioPkts = 0
	state.SegmentFirstVideo = 0
	state.SegmentLastVideo = 0
	state.SegmentFirstAudio = 0
	state.SegmentLastAudio = 0
	if state.PendingAudio != nil {
		for _, list := range state.PendingAudio {
			for _, p := range list {
				if p != nil {
					p.Unref()
					p.Free()
				}
			}
		}
	}
	state.PendingAudio = nil
	state.PendingAudioTB = nil
	if state.PendingVideo != nil {
		for _, list := range state.PendingVideo {
			for _, p := range list {
				if p != nil {
					p.Unref()
					p.Free()
				}
			}
		}
	}
	state.PendingVideo = nil
	state.PendingVideoTB = nil
	state.PendingVideoAt = nil
	state.PendingVideoSignature = nil
	state.AudioPacketSeenAt = nil
	state.NoTSVideoLastWall = nil
	state.NoTSVideoLastBase = nil
	state.NoTSVideoLastLog = nil
	clearAudioTransitionSequence(state)

	clearInvalidAVSegmentState(state)
	MarkTimelineDiscontinuity(state)
	state.PendingDiscontinuity = true
}
