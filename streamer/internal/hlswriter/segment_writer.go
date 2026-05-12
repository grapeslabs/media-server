package hlswriter

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlsbitrate"
	"videostream/internal/logging"
	"videostream/internal/mediaaudio"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
)

var writeSegmentHeader = func(ctx *astiav.FormatContext, dict *astiav.Dictionary) error {
	return ctx.WriteHeader(dict)
}

var writeSegmentTrailer = func(ctx *astiav.FormatContext) error {
	return ctx.WriteTrailer()
}

var syncSegmentFile = func(f *os.File) error {
	return f.Sync()
}

var closeSegmentFile = func(f *os.File) error {
	return f.Close()
}

var (
	durabilityFallbackLastLog   = make(map[string]time.Time)
	durabilityFallbackLastLogMu sync.Mutex
	durabilityFallbackLastClean time.Time
	durabilityFallbackNow       = time.Now
)

const (
	durabilityFallbackLogInterval   = 30 * time.Second
	durabilityFallbackEntryTTL      = 30 * time.Minute
	durabilityFallbackCleanupPeriod = 2 * time.Minute
	durabilityFallbackMaxEntries    = 4096
)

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
		state.HasStartPTS = true
		rateLimitedLogForTmp("", fmt.Sprintf("StartNewSegment: alloc output ctx failed start=%.3f: %v", startPts, err))
		return fmt.Errorf("alloc output ctx: %w", err)
	}
	if ctx == nil {
		state.StartPTS = startPts
		state.HasStartPTS = true
		rateLimitedLogForTmp("", fmt.Sprintf("StartNewSegment: output ctx is nil start=%.3f", startPts))
		return fmt.Errorf("output ctx is nil")
	}

	if state.BaseWallTime.IsZero() || (state.PendingDiscontinuity && !state.DiscontinuityResetDone) {
		state.BaseWallTime = time.Now()
		state.BasePTS = startPts
		if state.PendingDiscontinuity {
			hlsbitrate.ResetBitrateAt(sc.StreamUID, state.BaseWallTime)
			logging.Debugf("HLS wall-clock base reset after discontinuity uid=%s start=%.3f", sc.StreamUID, startPts)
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
		state.HasStartPTS = true
		rateLimitedLogForTmp(sc.OutputDir, fmt.Sprintf("StartNewSegment: output dir missing for stream=%s dir=%s", sc.StreamUID, sc.OutputDir))
		return fmt.Errorf("StartNewSegment: output dir missing: %s", sc.OutputDir)
	}

	fullHourDir := filepath.Join(sc.OutputDir, state.CurrentHourRel)
	if err := os.MkdirAll(fullHourDir, 0755); err != nil {
		ctx.Free()
		state.StartPTS = startPts
		state.HasStartPTS = true
		rateLimitedLogForTmp(fullHourDir, fmt.Sprintf("StartNewSegment: mkdir failed for %s start=%.3f: %v", fullHourDir, startPts, err))
		return fmt.Errorf("StartNewSegment: mkdir failed for %s: %w", fullHourDir, err)
	}

	name, _ := generateSegmentNameAt(fullHourDir, segWallTime, 999)
	tmpPath := filepath.Join(fullHourDir, name+tmpSuffix)
	cleanupTmpOnFailure := false
	cleanupTmpPath := ""
	defer func() {
		if cleanupTmpOnFailure && cleanupTmpPath != "" {
			_ = os.Remove(cleanupTmpPath)
		}
	}()

	f, err := os.Create(tmpPath)
	if err != nil {
		ctx.Free()
		state.StartPTS = startPts
		state.HasStartPTS = true
		rateLimitedLogForTmp(tmpPath, fmt.Sprintf("StartNewSegment: create tmp file failed tmp=%s start=%.3f: %v", tmpPath, startPts, err))
		return fmt.Errorf("create tmp file: %w", err)
	}
	cleanupTmpOnFailure = true
	cleanupTmpPath = tmpPath

	ioCtx, err := astiav.AllocIOContext(32*1024, true, nil, nil, fileWriteFunc(f))
	if err != nil {
		f.Close()
		ctx.Free()
		state.StartPTS = startPts
		state.HasStartPTS = true
		rateLimitedLogForTmp(tmpPath, fmt.Sprintf("StartNewSegment: alloc io ctx failed tmp=%s start=%.3f: %v", tmpPath, startPts, err))
		return fmt.Errorf("alloc io ctx: %w", err)
	}
	ctx.SetPb(ioCtx)

	if state.LivePlaylist == nil {
		bootstrapLivePlaylistStateLocked(state, sc)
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
			state.HasStartPTS = true
			rateLimitedLogForTmp(tmpPath, fmt.Sprintf("StartNewSegment: new stream nil start=%.3f", startPts))
			return fmt.Errorf("new stream nil")
		}
		if err := inStream.CodecParameters().Copy(outStream.CodecParameters()); err != nil {
			ioCtx.Free()
			ctx.Free()
			f.Close()
			state.StartPTS = startPts
			state.HasStartPTS = true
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
			if layout := mediaaudio.ChannelLayoutFromCount(aacChannels); layout.Channels() > 0 {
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
		// Mark each segment as an independent discontinuous TS sequence.
		// This prevents continuity-counter carryover assumptions across files.
		dict.Set("mpegts_flags", "resend_headers+initial_discontinuity", 0)
	}

	if err := writeSegmentHeader(ctx, dict); err != nil {
		if dict != nil {
			dict.Free()
		}
		ioCtx.Free()
		f.Close()
		ctx.Free()
		state.StartPTS = startPts
		state.HasStartPTS = true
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
	state.HasStartPTS = true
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
	state.SegmentVideoMaxGap = 0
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
	state.SegmentWriteFailed = false
	state.SegmentWriteFailReason = ""
	state.SegmentTransitionAudioSwitch = state.PendingAudioSwitchTransition
	state.SegmentTransitionRollback = state.PendingAudioSwitchRollback
	state.PendingAudioSwitchTransition = false
	state.PendingAudioSwitchRollback = false
	state.SegmentEndedByAudioSwitch = false
	state.SegmentEndedByAVSplit = false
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
	RefreshLifecyclePhase(state)
	cleanupTmpOnFailure = false

	logging.Debugf("startNewSegment: start=%.3f hour=%s tmp=%s", state.StartPTS, state.CurrentHourRel, tmpPath)
	return nil
}

// bootstrapLivePlaylistStateLocked initializes playlist state for a new segment.
// Caller must hold the stream-level HLS writer lock.
func bootstrapLivePlaylistStateLocked(state *SegmentState, sc *config.StreamConfig) {
	if state == nil || sc == nil || state.LivePlaylist != nil {
		return
	}

	loadLivePlaylistIfExists(state, sc)
	if sc.ArchiveDisabled {
		cleanupLiveOnlyStorage(sc, state)
	}
	if state.Resumed && lastNonEmptyLine(state.LivePlaylist) != "#EXT-X-DISCONTINUITY" {
		state.PendingDiscontinuity = true
	}
}

func segmentRequiresAudioAtPublish(state *SegmentState) bool {
	if state == nil || len(state.SegmentAudioExpectation) == 0 {
		return false
	}
	for _, expectation := range state.SegmentAudioExpectation {
		if expectation == SegmentAudioExpectationRequired {
			return true
		}
	}
	return false
}

func segmentBlocksVideoOnlyFallback(state *SegmentState) bool {
	return state != nil && state.SegmentVideoOnlyFallbackBlocked
}

func segmentAudioSuppressedAtPublish(state *SegmentState, segmentStart time.Time) bool {
	if state == nil || state.AudioSyncSuppressedUntil.IsZero() {
		return false
	}
	if segmentStart.IsZero() {
		return state.AudioSyncSuppressedUntil.After(time.Now())
	}
	return state.AudioSyncSuppressedUntil.After(segmentStart)
}

func segmentCanEnterVideoOnlyRecovery(state *SegmentState, sc *config.StreamConfig, segmentStart time.Time, now time.Time) bool {
	if state == nil {
		return false
	}
	if state.PendingDiscontinuity ||
		state.SegmentTransitionAudioSwitch ||
		state.SegmentTransitionRollback ||
		state.SegmentEndedByAudioSwitch {
		return true
	}
	if audioSwitchRecoveryActive(state, now) {
		return true
	}
	return segmentInDirtyRecoveryWindow(state, segmentStart, now)
}

func suppressAudioForVideoOnlyRecovery(state *SegmentState, sc *config.StreamConfig, now time.Time) time.Duration {
	if state == nil {
		return 0
	}
	suppressFor := audioSyncSuppressionDuration(sc)
	until := now.Add(suppressFor)
	if until.After(state.AudioSyncSuppressedUntil) {
		state.AudioSyncSuppressedUntil = until
	}
	return suppressFor
}

func logInvalidAVDrop(state *SegmentState, sc *config.StreamConfig, path string, reason string) {
	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}
	streak := 0
	if state != nil {
		streak = state.InvalidAVDropStreak
		now := time.Now()
		if streak >= 3 && (state.LastInvalidAVDropLog.IsZero() || now.Sub(state.LastInvalidAVDropLog) >= 30*time.Second) {
			state.LastInvalidAVDropLog = now
			logging.Warnf("CloseCurrentSegment: dropping invalid A/V segment uid=%s path=%s streak=%d reason=%s",
				uid, path, streak, reason)
			return
		}
	}
	logging.Debugf("CloseCurrentSegment: dropping invalid A/V segment uid=%s path=%s streak=%d reason=%s",
		uid, path, streak, reason)
}

func invalidAVDropStreak(state *SegmentState) int {
	if state == nil {
		return 0
	}
	return state.InvalidAVDropStreak
}

func noteRepeatedSegmentDrop(state *SegmentState, sc *config.StreamConfig, reason string, now time.Time) {
	if state == nil {
		return
	}
	if state.LastRepeatedSegmentDrop.IsZero() || now.Sub(state.LastRepeatedSegmentDrop) > invalidAVDropWindow {
		state.RepeatedSegmentDropStreak = 0
		state.RepeatedSegmentDropSince = now
	}
	if state.RepeatedSegmentDropSince.IsZero() {
		state.RepeatedSegmentDropSince = now
	}
	state.RepeatedSegmentDropStreak++
	state.LastRepeatedSegmentDrop = now

	stalledSince := state.RepeatedSegmentDropSince
	if !state.LastCompletedAt.IsZero() && state.LastCompletedAt.Before(stalledSince) {
		stalledSince = state.LastCompletedAt
	}
	window := publishedProgressTimeoutForState(state, sc, now)
	if state.RepeatedSegmentDropStreak >= transitionDropReconnectAfter {
		state.NeedInputHardReconnect = true
		state.NeedInputHardReconnectInfo = fmt.Sprintf(
			"repeated unpublished segment drops: reason=%s streak=%d limit=%d",
			reason,
			state.RepeatedSegmentDropStreak,
			transitionDropReconnectAfter,
		)
		return
	}
	if !stalledSince.IsZero() && now.Sub(stalledSince) > window {
		state.NeedInputHardReconnect = true
		state.NeedInputHardReconnectInfo = fmt.Sprintf(
			"segment publication stalled during repeated drops: reason=%s no published segment for %.1fs (limit %.1fs)",
			reason,
			now.Sub(stalledSince).Seconds(),
			window.Seconds(),
		)
	}
}

// NoteRepeatedUnpublishedSegmentDrop records repeated unpublished segment loss
// across close and abort recovery paths.
func NoteRepeatedUnpublishedSegmentDrop(state *SegmentState, sc *config.StreamConfig, reason string, now time.Time) {
	noteRepeatedSegmentDrop(state, sc, reason, now)
}

func shortDirtyRecoveryTailReason(state *SegmentState, segmentStart time.Time, now time.Time) string {
	if state == nil {
		return ""
	}
	if !state.LastCorruptInputAt.IsZero() && now.Sub(state.LastCorruptInputAt) <= corruptInputWindow {
		return fmt.Sprintf("recent corrupt input %.3fs ago", now.Sub(state.LastCorruptInputAt).Seconds())
	}
	if state.SegmentAudioTimingDiscontinuity {
		return "audio timing discontinuity during short recovery tail"
	}
	if state.SegmentVideoTSCorrections > 0 || state.SegmentAudioTSCorrections > 0 {
		return fmt.Sprintf(
			"timestamp corrections on short recovery tail (video=%d audio=%d)",
			state.SegmentVideoTSCorrections,
			state.SegmentAudioTSCorrections,
		)
	}
	if !state.LastTSCorrectionDiscontinuityAt.IsZero() && now.Sub(state.LastTSCorrectionDiscontinuityAt) <= corruptInputWindowLow {
		return fmt.Sprintf("recent timestamp discontinuity %.3fs ago", now.Sub(state.LastTSCorrectionDiscontinuityAt).Seconds())
	}
	if state.SegmentEndedByAVSplit && state.SegmentVideoPkts > 0 && state.SegmentAudioPkts > 0 {
		return "A/V split during short recovery tail"
	}
	if (state.SegmentTransitionAudioSwitch || state.SegmentTransitionRollback) &&
		!state.AudioSyncSuppressedUntil.IsZero() &&
		state.AudioSyncSuppressedUntil.After(segmentStart) {
		return "transition recovery still inside audio sync suppression"
	}
	return ""
}

// finalizes and renames the current segment, updating the playlist.
func CloseCurrentSegment(state *SegmentState, sc *config.StreamConfig, nextStartPts float64) {
	if state == nil || state.Ctx == nil || sc == nil {
		return
	}
	defer resetSegmentTransitionRuntime(state)

	writeTrailerErr := writeSegmentTrailer(state.Ctx)
	if writeTrailerErr != nil {
		rateLimitedLogForTmp(state.TmpPath, fmt.Sprintf("write trailer failed: %v", writeTrailerErr))
		if utils.IsNoSpaceErr(writeTrailerErr) {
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
		if !useBatchDurabilitySync(sc, state) {
			logDurabilitySyncFallback(sc, state)
			recordAlwaysSync(syncSegmentFile(state.File))
		}
		_ = closeSegmentFile(state.File)
	}

	if writeTrailerErr != nil {
		logging.Warnf("CloseCurrentSegment: dropping trailer-failed segment uid=%s path=%s err=%v",
			sc.StreamUID, state.TmpPath, writeTrailerErr)
		discardCurrentSegment(state, sc, true, false, true, fmt.Sprintf("trailer failed: %v", writeTrailerErr))
		return
	}

	if state.SegmentWriteFailed {
		reason := state.SegmentWriteFailReason
		if reason == "" {
			reason = "unknown mux write failure"
		}
		logging.Warnf("CloseCurrentSegment: dropping mux-failed segment uid=%s path=%s reason=%s",
			sc.StreamUID, state.TmpPath, reason)
		discardCurrentSegment(state, sc, true, false, true, reason)
		return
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

	finalPath := strings.TrimSuffix(state.TmpPath, tmpSuffix)

	var dataSize int64
	if info, err := os.Stat(state.TmpPath); err == nil {
		dataSize = info.Size()
	}
	closeNow := time.Now()
	durationDecision := deriveSegmentDuration(state, sc, nextStartPts, dataSize, closeNow)
	dur := durationDecision.value
	if strings.Contains(durationDecision.source, "override") {
		logging.Debugf("CloseCurrentSegment: duration override uid=%s path=%s source=%s dur=%.3f dur_pts=%.3f dur_mux=%.3f dur_wall=%.3f",
			sc.StreamUID, state.TmpPath, durationDecision.source, dur, durationDecision.ptsSpan, durationDecision.muxSpan, durationDecision.wallSpan)
	}
	if updateWallclockVideoTimestampPreference(state, sc, state.TmpPath, dur, dataSize, state.SegmentStartTime, closeNow) {
		discardCurrentSegment(state, sc, false, false, true, "wall-clock timestamp preference changed")
		return
	}

	if dur <= 0 {
		if sc.SegmentDuration > 0 {
			dur = float64(sc.SegmentDuration)
		} else {
			dur = minSegmentDurationSec
		}
	}

	if dropTransition, dropReason := shouldDropTransitionSegment(state, sc, dur); dropTransition {
		dropNow := time.Now()
		noteTransitionDrop(state, dropNow)
		reconnectReason := transitionDropReconnectReason(state, sc, dropNow)
		transitionReconnectReason := strings.ToLower(strings.TrimSpace(state.NeedInputReconnectInfo))
		softReconnectReason := transitionReconnectReason == "" ||
			strings.Contains(transitionReconnectReason, "transition") ||
			strings.Contains(transitionReconnectReason, "codec")
		keepSoftRecovery := !state.NeedInputReconnect || softReconnectReason
		if reconnectReason != "" {
			state.NeedInputHardReconnect = true
			state.NeedInputHardReconnectInfo = reconnectReason
			keepSoftRecovery = false
		}
		waitForVideoBoundary := segmentRequiresVideoParamSets(state)
		if keepSoftRecovery {
			suppressReconnectForTransitionDrop(state)
		}
		if reconnectReason != "" {
			logging.Debugf("CloseCurrentSegment: dropping transition segment uid=%s path=%s dur=%.3fs reason=%s soft_recovery=%t reconnect_suppressed_reason=%s",
				sc.StreamUID, state.TmpPath, dur, dropReason, keepSoftRecovery, reconnectReason)
		} else {
			logging.Debugf("CloseCurrentSegment: dropping transition segment uid=%s path=%s dur=%.3fs reason=%s",
				sc.StreamUID, state.TmpPath, dur, dropReason)
		}
		finalizeTransitionDrop(state, sc, waitForVideoBoundary, keepSoftRecovery)
		return
	}

	if segmentRequiresVideoParamSets(state) && state.SegmentVideoPkts > 0 {
		if !state.SegmentFirstVideoWritten || !state.SegmentFirstVideoIsKey || !state.SegmentFirstVideoHasParamSets {
			reasonPrefix := "invalid video start boundary"
			if segmentHasVideoCodec(state, astiav.CodecIDHevc) {
				reasonPrefix = "invalid video start boundary: incomplete HEVC decoder init chain"
			}
			reason := fmt.Sprintf(
				"%s (written=%t key=%t param_sets=%t video_pkts=%d audio_pkts=%d)",
				reasonPrefix,
				state.SegmentFirstVideoWritten,
				state.SegmentFirstVideoIsKey,
				state.SegmentFirstVideoHasParamSets,
				state.SegmentVideoPkts,
				state.SegmentAudioPkts,
			)
			markInvalidAVSegment(state, reason)
			logInvalidAVDrop(state, sc, state.TmpPath, reason)
			discardCurrentSegment(state, sc, true, false, true, reason)
			return
		}
	}

	if dataSize == 0 {
		logging.Debugf("CloseCurrentSegment: skipping tiny/empty segment %s dur=%.3f bytes=%d (will NOT write)", state.TmpPath, dur, dataSize)
		discardCurrentSegment(state, sc, true, false, false, "empty segment")
		return
	}

	if dur < minSegmentDurationSec {
		hasMediaPackets := state.SegmentVideoPkts > 0 || state.SegmentAudioPkts > 0
		if !hasMediaPackets {
			logging.Debugf("CloseCurrentSegment: skipping short segment without media packets %s dur=%.3f bytes=%d (will NOT write)", state.TmpPath, dur, dataSize)
			discardCurrentSegment(state, sc, true, false, false, "short segment without media packets")
			return
		}
		if reason := shortDirtyRecoveryTailReason(state, state.SegmentStartTime, closeNow); reason != "" {
			logging.Debugf("CloseCurrentSegment: dropping short dirty recovery tail uid=%s path=%s dur=%.3f bytes=%d reason=%s video_pkts=%d audio_pkts=%d",
				sc.StreamUID, state.TmpPath, dur, dataSize, reason, state.SegmentVideoPkts, state.SegmentAudioPkts)
			discardCurrentSegment(state, sc, false, false, true, reason)
			return
		}
		logging.Warnf("CloseCurrentSegment: dropping short non-empty segment uid=%s path=%s dur=%.3f bytes=%d video_pkts=%d audio_pkts=%d",
			sc.StreamUID, state.TmpPath, dur, dataSize, state.SegmentVideoPkts, state.SegmentAudioPkts)
		noteRepeatedSegmentDrop(state, sc, "short non-empty segment", closeNow)
		discardCurrentSegment(state, sc, false, false, true, "short non-empty segment")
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
			logInvalidAVDrop(state, sc, state.TmpPath, reason)
			discardCurrentSegment(state, sc, true, false, true, reason)
			return
		}
	}

	if len(state.OutStreamMedia) > 0 {
		hasVideo := false
		hasAudio := false
		audioRequired := segmentRequiresAudioAtPublish(state)
		strictRecoveryGuard := state.PostMismatchRecoveryGuard
		videoOnlyFallbackBlocked := segmentBlocksVideoOnlyFallback(state)
		for _, mt := range state.OutStreamMedia {
			if mt == astiav.MediaTypeVideo {
				hasVideo = true
			} else if mt == astiav.MediaTypeAudio {
				hasAudio = true
			}
		}
		if hasVideo && (hasAudio || audioRequired || strictRecoveryGuard || videoOnlyFallbackBlocked) {
			missingVideo := state.SegmentVideoPkts == 0
			missingAudio := state.SegmentAudioPkts == 0
			if missingVideo || missingAudio {
				canPublishVideoOnly := missingAudio && !missingVideo
				if canPublishVideoOnly {
					logging.Debugf("CloseCurrentSegment: audio missing, keeping video-only segment uid=%s path=%s video_pkts=%d audio_pkts=%d",
						sc.StreamUID, state.TmpPath, state.SegmentVideoPkts, state.SegmentAudioPkts)
				} else {
					reason := fmt.Sprintf(
						"invalid av segment (video_pkts=%d audio_pkts=%d audio_required=%t)",
						state.SegmentVideoPkts,
						state.SegmentAudioPkts,
						audioRequired,
					)
					if missingAudio && !missingVideo && (audioRequired || strictRecoveryGuard || videoOnlyFallbackBlocked) {
						reason = fmt.Sprintf("%s strict_recovery=%t fallback_blocked=%t",
							reason, strictRecoveryGuard, videoOnlyFallbackBlocked)
					}
					markInvalidAVSegment(state, reason)
					logInvalidAVDrop(state, sc, state.TmpPath, reason)
					discardCurrentSegment(state, sc, false, false, true, reason)
					return
				}
			}
			if !missingVideo && !missingAudio {
				if state.SegmentVideoMaxGap > 1.0 {
					reason := fmt.Sprintf("invalid video gap segment (gap=%.3fs)", state.SegmentVideoMaxGap)
					markInvalidAVSegment(state, reason)
					logInvalidAVDrop(state, sc, state.TmpPath, reason)
					discardCurrentSegment(state, sc, false, false, true, reason)
					return
				}
				startSkew := state.SegmentFirstVideo - state.SegmentFirstAudio
				if startSkew < 0 {
					startSkew = -startSkew
				}
				endSkew := state.SegmentLastVideo - state.SegmentLastAudio
				if endSkew < 0 {
					endSkew = -endSkew
				}
				if endSkew > 0.75 {
					logging.Debugf("CloseCurrentSegment: publishing segment with bounded A/V end skew uid=%s path=%s start_skew=%.3fs end_skew=%.3fs dur=%.3fs",
						sc.StreamUID, state.TmpPath, startSkew, endSkew, dur)
				}
			}
		}
	}
	if segmentDurationCanSnapVideoOnlyTarget(state, sc, durationDecision, dur) {
		dur = float64(sc.SegmentDuration)
	}
	if err := os.Rename(state.TmpPath, finalPath); err != nil {
		rateLimitedLogForTmp(state.TmpPath, fmt.Sprintf("write segment rename failed: %v", err))
		_ = os.Remove(state.TmpPath)
		if utils.IsNoSpaceErr(err) {
		}
		resetFinalizedSegmentState(state, false)
		return
	}
	if useBatchDurabilitySync(sc, state) {
		state.DurabilitySync.Enqueue(finalPath)
	}

	finalizePublishedSegment(state, sc, hourRel, finalPath, dur, dataSize)
}

func useBatchDurabilitySync(sc *config.StreamConfig, state *SegmentState) bool {
	if sc == nil || state == nil {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(sc.HLSDurabilitySyncMode))
	if mode == "" {
		mode = config.HLSDurabilitySyncModeAlways
	}
	if mode != config.HLSDurabilitySyncModeBatch {
		return false
	}
	if state.DurabilitySync == nil {
		state.DurabilitySync = NewDurabilitySyncer(sc)
	}
	return state.DurabilitySync != nil
}

func logDurabilitySyncFallback(sc *config.StreamConfig, state *SegmentState) {
	if sc == nil {
		return
	}

	mode := strings.ToLower(strings.TrimSpace(sc.HLSDurabilitySyncMode))
	if mode == "" {
		mode = config.HLSDurabilitySyncModeAlways
	}
	if mode != config.HLSDurabilitySyncModeBatch {
		// "always" mode performs per-segment fsync by design and should not be warned.
		return
	}

	now := durabilityFallbackNow()
	uid := strings.TrimSpace(sc.StreamUID)
	if uid == "" {
		uid = "<empty>"
	}

	durabilityFallbackLastLogMu.Lock()
	cleanupDurabilityFallbackCacheLocked(now)
	last, ok := durabilityFallbackLastLog[uid]
	if ok && now.Sub(last) < durabilityFallbackLogInterval {
		durabilityFallbackLastLogMu.Unlock()
		return
	}
	durabilityFallbackLastLog[uid] = now
	if len(durabilityFallbackLastLog) > durabilityFallbackMaxEntries {
		trimDurabilityFallbackCacheToLimitLocked(durabilityFallbackMaxEntries)
	}
	durabilityFallbackLastLogMu.Unlock()

	sinkNil := state == nil || state.DurabilitySync == nil

	logging.Warnf(
		"hls.durability.sync_fallback uid=%s mode=%s sink_nil=%t output_dir=%s",
		uid,
		mode,
		sinkNil,
		sc.OutputDir,
	)
}

func cleanupDurabilityFallbackCacheLocked(now time.Time) {
	if now.Sub(durabilityFallbackLastClean) < durabilityFallbackCleanupPeriod &&
		len(durabilityFallbackLastLog) <= durabilityFallbackMaxEntries {
		return
	}
	cutoff := now.Add(-durabilityFallbackEntryTTL)
	for uid, last := range durabilityFallbackLastLog {
		if last.Before(cutoff) {
			delete(durabilityFallbackLastLog, uid)
		}
	}
	trimDurabilityFallbackCacheToLimitLocked(durabilityFallbackMaxEntries)
	durabilityFallbackLastClean = now
}

func trimDurabilityFallbackCacheToLimitLocked(limit int) {
	if limit <= 0 || len(durabilityFallbackLastLog) <= limit {
		return
	}
	type logEntry struct {
		uid  string
		time time.Time
	}
	entries := make([]logEntry, 0, len(durabilityFallbackLastLog))
	for uid, ts := range durabilityFallbackLastLog {
		entries = append(entries, logEntry{uid: uid, time: ts})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].time.Before(entries[j].time)
	})
	excess := len(entries) - limit
	for i := 0; i < excess; i++ {
		delete(durabilityFallbackLastLog, entries[i].uid)
	}
}

func resetDurabilityFallbackCacheForTests() {
	durabilityFallbackLastLogMu.Lock()
	defer durabilityFallbackLastLogMu.Unlock()
	durabilityFallbackLastLog = make(map[string]time.Time)
	durabilityFallbackLastClean = time.Time{}
}

// stops the current segment without adding it to the playlist.
func AbortCurrentSegment(state *SegmentState) {
	AbortCurrentSegmentWithConfig(state, nil)
}

// AbortCurrentSegmentWithConfig stops the current segment and keeps discard logs stream-scoped.
func AbortCurrentSegmentWithConfig(state *SegmentState, sc *config.StreamConfig) {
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

	finalizeAbortedSegment(state, sc)
}
