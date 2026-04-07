package packet

import (
	"fmt"
	"math"
	"time"

	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/mediaaudio"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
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

// writes a media packet to the appropriate HLS segment, handling rotation.
func WritePacket(pkt *astiav.Packet, s *StreamState, r Runtime) error {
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
	phase := hlswriter.RefreshLifecyclePhase(segState)
	r.LockHLSWrite()
	defer r.UnlockHLSWrite()

	if !r.IsRunning() {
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
			ApplyHLSDiscontinuityLocked(segState, sc, true, "audio resumed after temporary sync suppression")
			bufferPendingAudio(segState, s, pkt)
			return nil
		}
	}

	phase = hlswriter.RefreshLifecyclePhase(segState)
	if isVideo && phase == hlswriter.SegmentPhasePrimingAudio {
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
		phase = hlswriter.RefreshLifecyclePhase(segState)
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf("HLS startup fallback (uid:%s): forcing start without audio sync after %.1fs",
			uid, startupWaited.Seconds())
	}

	if !isVideo && hasVideo {
		phase = hlswriter.RefreshLifecyclePhase(segState)
		if phase == hlswriter.SegmentPhasePrimingAudio {
			bufferPendingAudio(segState, s, pkt)
			if !tryStartSegmentWithAudioSync(r, segState, streams, sc) {
				maybeLogStartupBlocked(segState, sc, now, "waiting for audio while syncing", startupWaited, false, hasAudio)
			}
			return nil
		}
		if phase == hlswriter.SegmentPhasePrimingKeyframe || phase == hlswriter.SegmentPhaseClosed || segState.Ctx == nil ||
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
			phase = hlswriter.RefreshLifecyclePhase(segState)
			if phase != hlswriter.SegmentPhasePrimingAudio {
				segState.PendingKeyPTS = keyPtsSec
				segState.WaitingForAudioSync = true
				segState.WaitingAudioSince = time.Now()
				segState.VideoTimeShiftSec = 0
				segState.WaitingForKeyframe = false
				segState.WaitingKeyframeSince = time.Time{}
				phase = hlswriter.RefreshLifecyclePhase(segState)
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
	if isCorrupt {
		hlswriter.MarkCorruptInputPacket(segState, sc, s.CachedMediaType, s.InputStream.Index())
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
		phase = hlswriter.RefreshLifecyclePhase(segState)
	}
	if needDiscontinuity && hasVideo && !isVideo && !(audioCodecChange || timingDiscontinuity) {
		needDiscontinuity = false
	}
	phase = hlswriter.RefreshLifecyclePhase(segState)
	if phase == hlswriter.SegmentPhasePrimingKeyframe && hasVideo {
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
		phase = hlswriter.RefreshLifecyclePhase(segState)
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
		ApplyHLSDiscontinuityLocked(segState, sc, hasVideo, reason)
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
					phase = hlswriter.RefreshLifecyclePhase(segState)
				}
			} else if hasVideo {
				segState.WaitingForKeyframe = true
				if segState.WaitingKeyframeSince.IsZero() {
					segState.WaitingKeyframeSince = time.Now()
				}
				phase = hlswriter.RefreshLifecyclePhase(segState)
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
		phase = hlswriter.RefreshLifecyclePhase(segState)

		err := hlswriter.StartNewSegment(segStart, inStreams, sc, segState)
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

	phase = hlswriter.RefreshLifecyclePhase(segState)
	if phase != hlswriter.SegmentPhaseRotating && sc != nil && isVideo && pts-segState.StartPTS >= float64(sc.SegmentDuration) {
		segState.RotationReq = true
		phase = hlswriter.RefreshLifecyclePhase(segState)
	}

	if phase == hlswriter.SegmentPhaseRotating && isVideo && isKey {
		newStart := segmentStartForPacket(pts, sc, hasVideo, isVideo, isKey)

		if newStart > segState.StartPTS {
			hlswriter.CloseCurrentSegment(segState, sc, newStart)
			if shouldDeferImmediateSegmentRestart(segState) {
				segState.RotationReq = false
				phase = hlswriter.RefreshLifecyclePhase(segState)
				return nil
			}

			inStreams := buildSegmentInputStreams(segState, streams, sc)
			if len(inStreams) == 0 {
				segState.RotationReq = false
				phase = hlswriter.RefreshLifecyclePhase(segState)
				return nil
			}
			if !transitionStartCandidateConsistent(segState, streams, sc) {
				segState.RotationReq = false
				phase = hlswriter.RefreshLifecyclePhase(segState)
				return nil
			}

			segState.VideoTimeShiftSec = 0
			segState.WaitingForAudioSync = false
			segState.WaitingAudioSince = time.Time{}
			segState.WaitingForKeyframe = false
			segState.WaitingKeyframeSince = time.Time{}
			segState.PendingKeyPTS = 0
			phase = hlswriter.RefreshLifecyclePhase(segState)

			if err := hlswriter.StartNewSegment(newStart, inStreams, sc, segState); err != nil {
				segState.StartPTS = newStart
				segState.RotationReq = false
				phase = hlswriter.RefreshLifecyclePhase(segState)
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
			phase = hlswriter.RefreshLifecyclePhase(segState)
		}
	}

	writePacketToMuxer(pkt, s, segState, sc, isVideo)
	if isVideo && segState.PendingAudio != nil {
		flushPendingAudio(segState, streams, sc)
	}
	return nil
}
