package packet

import (
	"time"

	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/mediaaudio"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
)

const (
	maxAVSkewSec            = 0.05
	discClearThreshold      = 50
	maxPendingAudioPackets  = 2048
	maxPendingVideoPackets  = 2048
	audioSyncWaitMin        = 4 * time.Second
	audioSyncWaitMax        = 12 * time.Second
	audioSyncSuppressMin    = 30 * time.Second
	audioSyncSuppressMax    = 2 * time.Minute
	keyframeWaitMin         = 10 * time.Second
	keyframeWaitMax         = 30 * time.Second
	startupWaitMin          = 12 * time.Second
	startupWaitMax          = 60 * time.Second
	audioSeenGraceMin       = 8 * time.Second
	audioSeenGraceMax       = 45 * time.Second
	audioSeenGraceDefault   = 20 * time.Second
	activeAudioLeadCloseSec = 0.75

	video_ts_correction_burst_limit      = int64(30)
	audio_ts_correction_burst_limit      = int64(60)
	ts_correction_discontinuity_cooldown = 10 * time.Second
)

func classifyCorruptInputSeverity(segState *hlswriter.SegmentState, pkt *astiav.Packet, s *StreamState) hlswriter.CorruptInputSeverity {
	if s == nil || s.CachedMediaType != astiav.MediaTypeVideo {
		return hlswriter.CorruptInputSeverityLow
	}
	if segState == nil || segState.Ctx == nil || segState.WaitingForAudioSync {
		return hlswriter.CorruptInputSeverityHigh
	}
	if isVideoBoundaryStartPacket(pkt, s) {
		return hlswriter.CorruptInputSeverityHigh
	}
	return hlswriter.CorruptInputSeverityMedium
}

// writes a media packet to the appropriate HLS segment, handling rotation.
func WritePacket(pkt *astiav.Packet, s *StreamState, r Runtime) error {
	if r == nil || pkt == nil || s == nil || s.InputStream == nil {
		return nil
	}
	if !r.IsRunning() {
		return nil
	}
	r.LockHLSWrite()
	defer r.UnlockHLSWrite()
	return WritePacketLocked(pkt, s, r)
}

// WritePacketLocked is equivalent to WritePacket but assumes the caller already
// holds the runtime HLS write lock.
func WritePacketLocked(pkt *astiav.Packet, s *StreamState, r Runtime) error {
	if r == nil || pkt == nil || s == nil || s.InputStream == nil {
		return nil
	}
	if !r.IsRunning() {
		return nil
	}
	segState := r.SegmentState()
	sc := r.Config()
	streams := r.Streams()

	if segState == nil {
		return nil
	}

	if !r.IsRunning() {
		return nil
	}

	isVideo := s.CachedMediaType == astiav.MediaTypeVideo
	isKey := false
	hasVideo := hasVideoInStreams(streams)
	hasAudio := hasMuxableAudioInStreams(segState, streams)
	isCorrupt := pkt.Flags().Has(astiav.PacketFlagCorrupt)
	needDiscontinuity := false
	audioCodecChange := false
	audioCodecFrom := astiav.CodecID(0)
	audioCodecTo := astiav.CodecID(0)
	now := time.Now()
	if isCorrupt {
		hlswriter.MarkCorruptInputPacketWithSeverity(
			segState,
			sc,
			s.CachedMediaType,
			s.InputStream.Index(),
			classifyCorruptInputSeverity(segState, pkt, s),
		)
		if isVideo {
			// Force re-entry through ingest boundary gating after corrupt video input.
			// This keeps HLS startup logic from resuming on the middle of a broken GOP.
			s.SetIngestNotReady("corrupt_video_packet")
		}
		if isVideo && segState != nil && (!segState.PendingDiscontinuity || !segState.WaitingForKeyframe) {
			prevCorruptStreak := segState.CorruptInputStreak
			prevCorruptAt := segState.LastCorruptInputAt
			prevCorruptLog := segState.LastCorruptInputLog
			prevCorruptSeverity := segState.LastCorruptInputSeverity
			prevCorruptMedia := segState.LastCorruptInputMedia
			prevCorruptStream := segState.LastCorruptInputStream
			prevNeedReconnect := segState.NeedInputReconnect
			prevNeedReconnectInfo := segState.NeedInputReconnectInfo

			ApplyHLSDiscontinuityLocked(segState, sc, hasVideo, "corrupt video packet")

			segState.CorruptInputStreak = prevCorruptStreak
			segState.LastCorruptInputAt = prevCorruptAt
			segState.LastCorruptInputLog = prevCorruptLog
			segState.LastCorruptInputSeverity = prevCorruptSeverity
			segState.LastCorruptInputMedia = prevCorruptMedia
			segState.LastCorruptInputStream = prevCorruptStream
			segState.NeedInputReconnect = prevNeedReconnect
			segState.NeedInputReconnectInfo = prevNeedReconnectInfo
		}
		return nil
	}
	forceStartup := false
	startupWaited := time.Duration(0)
	if handled, updatedHasAudio, updatedForceStartup, updatedStartupWaited := handleWritePacketStartupPhase(pkt, s, r, segState, sc, streams, isVideo, hasVideo, hasAudio, isCorrupt, now); handled {
		return nil
	} else {
		hasAudio = updatedHasAudio
		forceStartup = updatedForceStartup
		startupWaited = updatedStartupWaited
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
				if isAudioCodecFlapSuppressed(segState, now) {
					clearPendingObservedAudioCodec(s)
					goto afterAudioCodecProbe
				}
				if suppressRollbackCodecFlap(segState, s, expectedCodec, observedCodec) {
					// suppress rollback codec flap
					clearPendingObservedAudioCodec(s)
					goto afterAudioCodecProbe
				}
				if !confirmObservedAudioCodecSwitch(segState, s, observedCodec, now) {
					// Keep writing until the observed codec is stable enough to confirm a switch.
					// This avoids rapid AAC/MP2 flapping from transient or partial frames.
					goto afterAudioCodecProbe
				}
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
			} else if observedCodec == expectedCodec {
				clearPendingObservedAudioCodec(s)
			}
		}
	}
afterAudioCodecProbe:
	if audioCodecChange {
		hasAudio = hasMuxableAudioInStreams(segState, streams)
	}
	if !isVideo && !isCorrupt && !isMuxableAudioPacket(segState, s, pkt) {
		recordInvalidMuxableAudioPacket(segState, s)
		if needDiscontinuity && audioCodecChange {
			handleWritePacketDiscontinuityTransitionPolicy(
				pkt,
				s,
				segState,
				sc,
				hasVideo,
				hasAudio,
				false,
				false,
				true,
				true,
				audioCodecFrom,
				audioCodecTo,
				false,
				0,
				now,
			)
		}
		return nil
	}
	if !isVideo && !isCorrupt && handleAudioRejoinForActiveVideoOnlySegment(pkt, s, segState, sc, hasVideo, now) {
		return nil
	}

	if segState.Ctx == nil && hasVideo && isVideo && hasAudio && isVideoBoundaryStartPacket(pkt, s) && s.IsIngestReady() {
		if !videoConfigReadyForStartWithFallback(segState, s, sc, pkt) {
			maybeLogStartupBlocked(segState, sc, now, "waiting for video codec config", startupWaited, isKey, hasAudio)
			return nil
		}
		base := videoBaseTimestamp(pkt.Pts(), pkt.Dts())
		if base < 0 {
			maybeLogStartupBlocked(segState, sc, now, "video timestamp not ready for startup sync", startupWaited, isKey, hasAudio)
			return nil
		}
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

	units := int64(0)
	pts := 0.0
	timingDiscontinuity := false
	units, pts, timingDiscontinuity, needDiscontinuity = applyWritePacketAVSyncPolicy(
		pkt,
		s,
		segState,
		sc,
		isVideo,
		hasVideo,
		isCorrupt,
		num,
		den,
		now,
		needDiscontinuity,
	)
	if !isVideo && segState != nil && segState.Ctx != nil && hasSegmentStartPTS(segState) && pts < segState.StartPTS-1e-3 {
		return nil
	}
	if !isVideo && segState != nil && segState.Ctx != nil && hasVideo &&
		segState.SegmentVideoPkts > 0 &&
		audioAheadOfVideoTooFar(segState, pts) {
		return nil
	}
	if isVideo && segState != nil && segState.Ctx != nil && hasAudio &&
		segState.SegmentAudioPkts > 0 &&
		videoAheadOfAudioTooFar(segState, pts) {
		closeActiveSegmentForVideoAudioLead(segState, sc, pts, s, pkt)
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
			updateCachedVideoParamSetPrefix(s, codecID, buildVideoParamSetPrefixFromPacket(codecID, data, s.NALULengthSize))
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
				if videoSignaturesDifferentForTransition(outSig, inSig) {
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
				layout := mediaaudio.ChannelLayoutFromCount(ch)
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
				if asc := mediaaudio.BuildAACAudioSpecificConfig(sr, ch); len(asc) > 0 {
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
				layout := mediaaudio.ChannelLayoutFromCount(ch)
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
	if !isVideo && shouldValidateTransitionAudioPacket(segState) {
		validTransitionAudio := isTransitionAudioPacketValid(segState, s, pkt)
		recordTransitionAudioPacketValidation(segState, s.InputStream.Index(), validTransitionAudio)
		if !validTransitionAudio {
			segState.SegmentAudioTimingDiscontinuity = true
			return nil
		}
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
			maybeReconnectOnKeyframeTimeout(r, segState, sc)
			return nil
		}
		segState.WaitingForKeyframe = false
		segState.WaitingKeyframeSince = time.Time{}
	}
	if segState.Ctx == nil && hasVideo {
		if !isVideo || !isVideoBoundaryStartPacket(pkt, s) {
			if !isVideo {
				bufferPendingAudio(segState, s, pkt)
			}
			maybeLogStartupBlocked(segState, sc, now, "waiting for keyframe", startupWaited, isKey, hasAudio)
			maybeReconnectOnKeyframeTimeout(r, segState, sc)
			return nil
		}
		segState.WaitingKeyframeSince = time.Time{}
		if !s.IsIngestReady() {
			maybeLogStartupBlocked(segState, sc, now, "waiting for ingest readiness before segment start", startupWaited, isKey, hasAudio)
			maybeReconnectOnKeyframeTimeout(r, segState, sc)
			return nil
		}
		if !videoConfigReadyForStartWithFallback(segState, s, sc, pkt) {
			maybeLogStartupBlocked(segState, sc, now, "video config not ready before segment start", startupWaited, isKey, hasAudio)
			return nil
		}
		if videoBaseTimestamp(pkt.Pts(), pkt.Dts()) < 0 {
			maybeLogStartupBlocked(segState, sc, now, "video timestamp not ready before segment start", startupWaited, isKey, hasAudio)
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

	if segState.Ctx == nil && hasSegmentStartPTS(segState) && segState.StartPTS == segStart {
		segState.LastPTS = pts
		if segState.LastPtsUnits == nil {
			segState.LastPtsUnits = make(map[int]int64)
		}
		segState.LastPtsUnits[s.InputStream.Index()] = units
		return nil
	}

	if handleWritePacketDiscontinuityTransitionPolicy(
		pkt,
		s,
		segState,
		sc,
		hasVideo,
		hasAudio,
		isVideo,
		isKey,
		needDiscontinuity,
		audioCodecChange,
		audioCodecFrom,
		audioCodecTo,
		timingDiscontinuity,
		pts,
		now,
	) {
		return nil
	}

	return handleWritePacketSegmentLifecycleAndWrite(
		pkt,
		s,
		r,
		segState,
		sc,
		streams,
		isVideo,
		hasVideo,
		isKey,
		pts,
		units,
		segStart,
	)
}
