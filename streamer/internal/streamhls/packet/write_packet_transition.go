package packet

import (
	"fmt"
	"sort"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
)

// HasVideoInStreams reports whether any video streams exist in the map.
func HasVideoInStreams(streams map[int]*StreamState) bool {
	return hasVideoInStreams(streams)
}

func hasVideoInStreams(streams map[int]*StreamState) bool {
	for _, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			return true
		}
	}
	return false
}

func hasAudioInStreams(streams map[int]*StreamState) bool {
	for _, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeAudio {
			return true
		}
	}
	return false
}

func isHLSSyncableAudioCodec(codecID astiav.CodecID) bool {
	switch codecID {
	case astiav.CodecIDAac,
		astiav.CodecIDMp2,
		astiav.CodecIDMp3,
		astiav.CodecIDAc3,
		astiav.CodecIDEac3:
		return true
	default:
		return false
	}
}

func isAudioSyncSuppressed(segState *hlswriter.SegmentState, now time.Time) bool {
	if segState == nil {
		return false
	}
	if segState.AudioSyncSuppressedUntil.IsZero() {
		return false
	}
	return now.Before(segState.AudioSyncSuppressedUntil)
}

func audioSyncSuppressionDuration(sc *config.StreamConfig) time.Duration {
	timeout := audioSyncSuppressMin
	if sc != nil && sc.SegmentDuration > 0 {
		candidate := time.Duration(sc.SegmentDuration*3) * time.Second
		if candidate > timeout {
			timeout = candidate
		}
	}
	if timeout > audioSyncSuppressMax {
		timeout = audioSyncSuppressMax
	}
	return timeout
}

func audioSeenGrace(sc *config.StreamConfig) time.Duration {
	grace := audioSeenGraceDefault
	if sc != nil && sc.SegmentDuration > 0 {
		grace = time.Duration(sc.SegmentDuration*2) * time.Second
	}
	if grace < audioSeenGraceMin {
		return audioSeenGraceMin
	}
	if grace > audioSeenGraceMax {
		return audioSeenGraceMax
	}
	return grace
}

func markAudioPacketSeen(segState *hlswriter.SegmentState, streamIdx int, now time.Time) {
	if segState == nil || streamIdx < 0 {
		return
	}
	if segState.AudioPacketSeenAt == nil {
		segState.AudioPacketSeenAt = make(map[int]time.Time)
	}
	segState.AudioPacketSeenAt[streamIdx] = now
}

func audioPacketSeenRecently(segState *hlswriter.SegmentState, streamIdx int, now time.Time, sc *config.StreamConfig) bool {
	if segState == nil || streamIdx < 0 {
		return false
	}
	if segState.PendingAudio != nil {
		if queued := segState.PendingAudio[streamIdx]; len(queued) > 0 {
			return true
		}
	}
	if segState.AudioPacketSeenAt == nil {
		return false
	}
	seenAt, ok := segState.AudioPacketSeenAt[streamIdx]
	if !ok || seenAt.IsZero() {
		return false
	}
	return now.Sub(seenAt) <= audioSeenGrace(sc)
}

func hasObservedRealAudio(segState *hlswriter.SegmentState, streamIdx int) bool {
	if segState == nil || streamIdx < 0 {
		return false
	}
	if segState.PendingAudio != nil {
		if queued := segState.PendingAudio[streamIdx]; len(queued) > 0 {
			return true
		}
	}
	if segState.AudioPacketSeenAt == nil {
		return false
	}
	seenAt, ok := segState.AudioPacketSeenAt[streamIdx]
	return ok && !seenAt.IsZero()
}

func shouldKeepAudioRequiredDuringRecovery(segState *hlswriter.SegmentState, ss *StreamState, now time.Time) bool {
	if segState == nil || ss == nil || ss.InputStream == nil {
		return false
	}
	streamIdx := ss.InputStream.Index()
	if !hasObservedRealAudio(segState, streamIdx) {
		return false
	}

	recoveryActive := segState.PendingAudioSwitchTransition ||
		segState.PendingAudioSwitchRollback ||
		segState.SegmentTransitionAudioSwitch ||
		segState.SegmentTransitionRollback ||
		segState.SegmentEndedByAudioSwitch ||
		segState.PostMismatchRecoveryGuard ||
		segState.WaitingForAudioSync ||
		hasAudioTransitionSequence(segState) ||
		isAudioSyncSuppressed(segState, now)
	if !recoveryActive && !segState.LastAudioCodecSwitchAt.IsZero() &&
		now.Sub(segState.LastAudioCodecSwitchAt) <= audioCodecFlapSuppressWindow {
		recoveryActive = true
	}
	if !recoveryActive {
		return false
	}

	if segState.AudioPacketSeenAt == nil {
		return true
	}
	seenAt := segState.AudioPacketSeenAt[streamIdx]
	if seenAt.IsZero() {
		return true
	}
	return now.Sub(seenAt) <= audioSeenGraceMax+audioSyncSuppressMax
}

func hasMuxableAudioInStreams(segState *hlswriter.SegmentState, streams map[int]*StreamState) bool {
	if isAudioSyncSuppressed(segState, time.Now()) {
		return false
	}
	for _, ss := range streams {
		if ss == nil || ss.CachedMediaType != astiav.MediaTypeAudio {
			continue
		}
		target := resolveTargetCodecForAudio(segState, ss)
		if isHLSSyncableAudioCodec(target) {
			return true
		}
	}
	return false
}

func setSegmentAudioExpectation(segState *hlswriter.SegmentState, streamIdx int, expectation hlswriter.SegmentAudioExpectation) {
	if segState == nil || streamIdx < 0 {
		return
	}
	if segState.SegmentAudioExpectation == nil {
		segState.SegmentAudioExpectation = make(map[int]hlswriter.SegmentAudioExpectation)
	}
	if expectation == hlswriter.SegmentAudioExpectationUnknown {
		delete(segState.SegmentAudioExpectation, streamIdx)
		return
	}
	segState.SegmentAudioExpectation[streamIdx] = expectation
}

func runtimeAudioExpectationForStream(segState *hlswriter.SegmentState, ss *StreamState, now time.Time, sc *config.StreamConfig) hlswriter.SegmentAudioExpectation {
	if ss == nil || ss.InputStream == nil || ss.CachedMediaType != astiav.MediaTypeAudio {
		return hlswriter.SegmentAudioExpectationUnknown
	}
	target := resolveTargetCodecForAudio(segState, ss)
	if !isHLSSyncableAudioCodec(target) {
		return hlswriter.SegmentAudioExpectationUnknown
	}
	if audioPacketSeenRecently(segState, ss.InputStream.Index(), now, sc) ||
		shouldKeepAudioRequiredDuringRecovery(segState, ss, now) {
		return hlswriter.SegmentAudioExpectationRequired
	}
	return hlswriter.SegmentAudioExpectationOptional
}

func buildSegmentInputStreams(segState *hlswriter.SegmentState, streams map[int]*StreamState, sc *config.StreamConfig) map[int]*astiav.Stream {
	inStreams := make(map[int]*astiav.Stream, len(streams))
	now := time.Now()
	suppressAudio := isAudioSyncSuppressed(segState, now)
	for idx, ss := range streams {
		if ss == nil || ss.InputStream == nil {
			continue
		}
		if ss.CachedMediaType == astiav.MediaTypeAudio {
			expectation := runtimeAudioExpectationForStream(segState, ss, now, sc)
			setSegmentAudioExpectation(segState, idx, expectation)
			target := resolveTargetCodecForAudio(segState, ss)
			if isHLSSyncableAudioCodec(target) {
				if suppressAudio {
					continue
				}
				if expectation != hlswriter.SegmentAudioExpectationRequired {
					if segState != nil {
						until := now.Add(audioSyncSuppressionDuration(sc))
						if until.After(segState.AudioSyncSuppressedUntil) {
							segState.AudioSyncSuppressedUntil = until
						}
					}
					continue
				}
			}
		}
		inStreams[idx] = ss.InputStream
	}
	return inStreams
}

func hasAudioTransitionSequence(segState *hlswriter.SegmentState) bool {
	if segState == nil {
		return false
	}
	return segState.AudioTransitionBaseAudioSignature != "" ||
		segState.AudioTransitionBaseVideoSignature != "" ||
		segState.AudioTransitionTargetAudioSignature != "" ||
		segState.AudioTransitionTargetVideoSignature != ""
}

func currentSegmentCandidateSignatures(segState *hlswriter.SegmentState, streams map[int]*StreamState, sc *config.StreamConfig) (audioSig, videoSig string) {
	now := time.Now()
	suppressAudio := isAudioSyncSuppressed(segState, now)
	inIdx := make([]int, 0, len(streams))
	for idx := range streams {
		inIdx = append(inIdx, idx)
	}
	sort.Ints(inIdx)

	for _, idx := range inIdx {
		ss := streams[idx]
		if ss == nil || ss.InputStream == nil {
			continue
		}
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			if videoSig == "" && segState != nil && segState.PendingVideoSignature != nil {
				if sigs := segState.PendingVideoSignature[idx]; len(sigs) > 0 {
					for _, sig := range sigs {
						if sig != "" {
							videoSig = sig
							break
						}
					}
				}
			}
			if videoSig == "" && ss.InputStream.CodecParameters() != nil {
				videoSig = videoCodecSignatureFromCodecParameters(ss.InputStream.CodecParameters())
			}
		case astiav.MediaTypeAudio:
			target := resolveTargetCodecForAudio(segState, ss)
			if !isHLSSyncableAudioCodec(target) {
				continue
			}
			if suppressAudio || !audioPacketSeenRecently(segState, idx, now, sc) {
				continue
			}
			sr, ch := resolveAudioParamsForStream(segState, ss)
			if sr <= 0 || ch <= 0 {
				continue
			}
			audioSig = fmt.Sprintf("a:%d:%d:%d", target, sr, ch)
		}
	}

	return audioSig, videoSig
}

func transitionCandidateViolatesSequence(segState *hlswriter.SegmentState, audioSig, videoSig string) (bool, string) {
	if segState == nil || audioSig == "" || videoSig == "" {
		return false, ""
	}

	baseAudioSig := segState.AudioTransitionBaseAudioSignature
	baseVideoSig := segState.AudioTransitionBaseVideoSignature
	targetAudioSig := segState.AudioTransitionTargetAudioSignature
	targetVideoSig := segState.AudioTransitionTargetVideoSignature

	if targetAudioSig != "" && audioSig == targetAudioSig {
		if targetVideoSig != "" {
			if videoSig != targetVideoSig {
				return true, fmt.Sprintf("mixed transition candidate (audio target=%s video=%s target_video=%s)",
					targetAudioSig, videoSig, targetVideoSig)
			}
		} else if baseVideoSig != "" && videoSig == baseVideoSig {
			return true, fmt.Sprintf("mixed transition candidate (audio target=%s video still base=%s)",
				targetAudioSig, baseVideoSig)
		}
	}

	if baseAudioSig != "" && audioSig == baseAudioSig {
		if baseVideoSig != "" && videoSig != baseVideoSig {
			return true, fmt.Sprintf("mixed rollback candidate (audio base=%s video=%s base_video=%s)",
				baseAudioSig, videoSig, baseVideoSig)
		}
		if targetVideoSig != "" && videoSig == targetVideoSig {
			return true, fmt.Sprintf("mixed rollback candidate (audio base=%s video still target=%s)",
				baseAudioSig, targetVideoSig)
		}
	}

	return false, ""
}

func transitionStartCandidateConsistent(segState *hlswriter.SegmentState, streams map[int]*StreamState, sc *config.StreamConfig) bool {
	if !hasAudioTransitionSequence(segState) {
		return true
	}
	audioSig, videoSig := currentSegmentCandidateSignatures(segState, streams, sc)
	violates, _ := transitionCandidateViolatesSequence(segState, audioSig, videoSig)
	return !violates
}

func shouldValidateTransitionAudioPacket(segState *hlswriter.SegmentState) bool {
	if segState == nil {
		return false
	}
	if segState.SegmentTransitionAudioSwitch ||
		segState.SegmentEndedByAudioSwitch ||
		segState.PendingAudioSwitchTransition ||
		segState.SegmentStartSignatureChanged ||
		segState.SegmentActiveVideoFormatChanged {
		return true
	}
	return segState.AudioTransitionBaseAudioSignature != "" ||
		segState.AudioTransitionBaseVideoSignature != "" ||
		segState.AudioTransitionTargetAudioSignature != "" ||
		segState.AudioTransitionTargetVideoSignature != ""
}

func activeVideoFormatChangeTrackingEnabled(segState *hlswriter.SegmentState, s *StreamState) bool {
	if segState == nil || s == nil || s.InputStream == nil || s.InputStream.CodecParameters() == nil {
		return false
	}
	if !(segState.PendingAudioSwitchTransition ||
		segState.SegmentTransitionAudioSwitch ||
		segState.SegmentEndedByAudioSwitch ||
		hasAudioTransitionSequence(segState)) {
		return false
	}
	cp := s.InputStream.CodecParameters()
	if s.UseTranscode && s.TranscodeCodecID != 0 && s.TranscodeCodecID != cp.CodecID() {
		return false
	}
	return true
}

func videoSignaturesDifferentForTransition(outSignature, inSignature string) bool {
	if outSignature == "" || inSignature == "" {
		return false
	}
	return !hlswriter.VideoSignaturesEquivalent(outSignature, inSignature)
}

func videoActiveSegmentInputSignature(s *StreamState) string {
	if s == nil || s.InputStream == nil || s.InputStream.CodecParameters() == nil {
		return ""
	}
	cp := s.InputStream.CodecParameters()
	if cp.MediaType() != astiav.MediaTypeVideo {
		return ""
	}
	codecID := s.EffectiveCodecID()
	if codecID == 0 {
		return ""
	}
	if s.UseTranscode && s.TranscodeCodecID != 0 && s.TranscodeCodecID != cp.CodecID() {
		return ""
	}
	profile := cp.Profile()
	if profile != astiav.ProfileUnknown {
		return fmt.Sprintf("v:%d:%d:%d:%d", codecID, cp.Width(), cp.Height(), profile)
	}
	return fmt.Sprintf("v:%d:%d:%d", codecID, cp.Width(), cp.Height())
}

func parseMPEGAudioFrameHeader(data []byte) (sampleRate int, channels int, frameLen int, ok bool) {
	if len(data) < 4 {
		return 0, 0, 0, false
	}

	layer1Bitrates := [...]int{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448, 0}
	layer2BitratesMpeg1 := [...]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 0}
	layer3BitratesMpeg1 := [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	layer1BitratesMpeg2 := [...]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256, 0}
	layer23BitratesMpeg2 := [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
	mpeg1SampleRates := [...]int{44100, 48000, 32000}
	mpeg2SampleRates := [...]int{22050, 24000, 16000}
	mpeg25SampleRates := [...]int{11025, 12000, 8000}

	for i := 0; i == 0 && i+4 <= len(data); i++ {
		if data[i] != 0xFF || (data[i+1]&0xE0) != 0xE0 {
			continue
		}

		versionID := (data[i+1] >> 3) & 0x03
		layerBits := (data[i+1] >> 1) & 0x03
		if versionID == 0x01 || layerBits == 0x00 {
			continue
		}

		bitrateIdx := (data[i+2] >> 4) & 0x0F
		srIdx := (data[i+2] >> 2) & 0x03
		padding := int((data[i+2] >> 1) & 0x01)
		if bitrateIdx == 0 || bitrateIdx == 0x0F || srIdx == 0x03 {
			continue
		}

		switch versionID {
		case 0x03:
			sampleRate = mpeg1SampleRates[srIdx]
		case 0x02:
			sampleRate = mpeg2SampleRates[srIdx]
		case 0x00:
			sampleRate = mpeg25SampleRates[srIdx]
		default:
			continue
		}
		if sampleRate <= 0 {
			continue
		}

		mode := (data[i+3] >> 6) & 0x03
		channels = 2
		if mode == 0x03 {
			channels = 1
		}

		bitrateKbps := 0
		switch layerBits {
		case 0x03:
			if versionID == 0x03 {
				bitrateKbps = layer1Bitrates[bitrateIdx]
			} else {
				bitrateKbps = layer1BitratesMpeg2[bitrateIdx]
			}
		case 0x02:
			if versionID == 0x03 {
				bitrateKbps = layer2BitratesMpeg1[bitrateIdx]
			} else {
				bitrateKbps = layer23BitratesMpeg2[bitrateIdx]
			}
		case 0x01:
			if versionID == 0x03 {
				bitrateKbps = layer3BitratesMpeg1[bitrateIdx]
			} else {
				bitrateKbps = layer23BitratesMpeg2[bitrateIdx]
			}
		}
		if bitrateKbps <= 0 {
			continue
		}

		switch layerBits {
		case 0x03:
			frameLen = ((12*bitrateKbps*1000)/sampleRate + padding) * 4
		case 0x02:
			frameLen = (144*bitrateKbps*1000)/sampleRate + padding
		case 0x01:
			if versionID == 0x03 {
				frameLen = (144*bitrateKbps*1000)/sampleRate + padding
			} else {
				frameLen = (72*bitrateKbps*1000)/sampleRate + padding
			}
		}
		if frameLen <= 4 || i+frameLen > len(data) {
			continue
		}
		return sampleRate, channels, frameLen, true
	}

	return 0, 0, 0, false
}

func videoCodecSignatureFromCodecParameters(cp *astiav.CodecParameters) string {
	if cp == nil || cp.MediaType() != astiav.MediaTypeVideo || cp.CodecID() == 0 {
		return ""
	}
	profile := cp.Profile()
	if profile != astiav.ProfileUnknown {
		return fmt.Sprintf("v:%d:%d:%d:%d", cp.CodecID(), cp.Width(), cp.Height(), profile)
	}
	return fmt.Sprintf("v:%d:%d:%d", cp.CodecID(), cp.Width(), cp.Height())
}

func applyTranscodeOverride(segState *hlswriter.SegmentState, s *StreamState) {
	if segState == nil || s == nil || s.InputStream == nil {
		return
	}
	if !s.UseTranscode || s.TranscodeCodecID == 0 {
		return
	}

	idx := s.InputStream.Index()
	if segState.CodecOverride == nil {
		segState.CodecOverride = make(map[int]astiav.CodecID)
	}
	segState.CodecOverride[idx] = s.TranscodeCodecID
	if s.CachedMediaType == astiav.MediaTypeAudio {
		if s.TranscodeSampleRate > 0 {
			if segState.AudioSampleRateOverride == nil {
				segState.AudioSampleRateOverride = make(map[int]int)
			}
			segState.AudioSampleRateOverride[idx] = s.TranscodeSampleRate
		}
		if s.TranscodeChannelLayout.Channels() > 0 {
			if segState.AudioChannelLayoutOverride == nil {
				segState.AudioChannelLayoutOverride = make(map[int]astiav.ChannelLayout)
			}
			segState.AudioChannelLayoutOverride[idx] = s.TranscodeChannelLayout
		}
	}

	if len(s.TranscodeExtraData) > 0 {
		if segState.ExtraDataOverride == nil {
			segState.ExtraDataOverride = make(map[int][]byte)
		}
		extra := make([]byte, len(s.TranscodeExtraData))
		copy(extra, s.TranscodeExtraData)
		segState.ExtraDataOverride[idx] = extra
	}
}

func applyStaticOverrides(segState *hlswriter.SegmentState, streams map[int]*StreamState, sc *config.StreamConfig) {
	if segState == nil || sc == nil {
		return
	}
	for idx, ss := range streams {
		if ss == nil {
			continue
		}
		target := ss.TranscodeCodecID
		if target == 0 {
			continue
		}
		if segState.CodecOverride == nil {
			segState.CodecOverride = make(map[int]astiav.CodecID)
		}
		segState.CodecOverride[idx] = target
		if ss.CachedMediaType == astiav.MediaTypeAudio {
			if ss.TranscodeSampleRate > 0 {
				if segState.AudioSampleRateOverride == nil {
					segState.AudioSampleRateOverride = make(map[int]int)
				}
				segState.AudioSampleRateOverride[idx] = ss.TranscodeSampleRate
			}
			if ss.TranscodeChannelLayout.Channels() > 0 {
				if segState.AudioChannelLayoutOverride == nil {
					segState.AudioChannelLayoutOverride = make(map[int]astiav.ChannelLayout)
				}
				segState.AudioChannelLayoutOverride[idx] = ss.TranscodeChannelLayout
			}
		}
		if len(ss.TranscodeExtraData) > 0 {
			if segState.ExtraDataOverride == nil {
				segState.ExtraDataOverride = make(map[int][]byte)
			}
			extra := make([]byte, len(ss.TranscodeExtraData))
			copy(extra, ss.TranscodeExtraData)
			segState.ExtraDataOverride[idx] = extra
		}
	}
}

func resolveTargetCodecForAudio(segState *hlswriter.SegmentState, ss *StreamState) astiav.CodecID {
	if ss == nil {
		return 0
	}
	target := ss.EffectiveCodecID()
	if ss.TranscodeCodecID != 0 {
		target = ss.TranscodeCodecID
	}
	if segState != nil && segState.CodecOverride != nil && ss.InputStream != nil {
		if cid, ok := segState.CodecOverride[ss.InputStream.Index()]; ok && cid != 0 {
			target = cid
		}
	}
	return target
}

func resolveAudioParamsForStream(segState *hlswriter.SegmentState, ss *StreamState) (int, int) {
	if ss == nil || ss.InputStream == nil {
		return 0, 0
	}
	idx := ss.InputStream.Index()
	sr := 0
	ch := 0
	if segState != nil {
		if segState.AudioSampleRateOverride != nil {
			sr = segState.AudioSampleRateOverride[idx]
		}
		if segState.AudioChannelLayoutOverride != nil {
			if layout, ok := segState.AudioChannelLayoutOverride[idx]; ok && layout.Channels() > 0 {
				ch = int(layout.Channels())
			}
		}
	}
	if sr <= 0 && ss.TranscodeSampleRate > 0 {
		sr = ss.TranscodeSampleRate
	}
	if ch <= 0 && ss.TranscodeChannelLayout.Channels() > 0 {
		ch = int(ss.TranscodeChannelLayout.Channels())
	}
	if sr <= 0 || ch <= 0 {
		cp := ss.InputStream.CodecParameters()
		if cp != nil {
			if sr <= 0 {
				sr = int(cp.SampleRate())
			}
			if ch <= 0 {
				ch = int(cp.ChannelLayout().Channels())
			}
		}
	}
	return sr, ch
}

func recordTransitionAudioPacketValidation(segState *hlswriter.SegmentState, streamIdx int, valid bool) {
	if segState == nil || streamIdx < 0 {
		return
	}
	if valid {
		if segState.SegmentAudioValidPackets == nil {
			segState.SegmentAudioValidPackets = make(map[int]int64)
		}
		segState.SegmentAudioValidPackets[streamIdx]++
		return
	}
	if segState.SegmentAudioInvalidPackets == nil {
		segState.SegmentAudioInvalidPackets = make(map[int]int64)
	}
	segState.SegmentAudioInvalidPackets[streamIdx]++
}

func isTransitionAudioPacketValid(segState *hlswriter.SegmentState, s *StreamState, pkt *astiav.Packet) bool {
	if s == nil || pkt == nil {
		return false
	}
	codecID := s.EffectiveCodecID()
	sr, ch := resolveAudioParamsForStream(segState, s)
	switch codecID {
	case astiav.CodecIDAac:
		if psr, pch, ok := utils.ParseADTSHeader(pkt.Data()); ok {
			return psr > 0 && pch > 0
		}
		if len(s.TranscodeExtraData) > 0 {
			if psr, pch, ok := parseAACASC(s.TranscodeExtraData); ok {
				return psr > 0 && pch > 0
			}
		}
		if s.InputStream != nil && s.InputStream.CodecParameters() != nil {
			if psr, pch, ok := parseAACASC(s.InputStream.CodecParameters().ExtraData()); ok {
				return psr > 0 && pch > 0
			}
		}
		return sr > 0 && ch > 0
	case astiav.CodecIDMp2, astiav.CodecIDMp3:
		if psr, pch, _, ok := parseMPEGAudioFrameHeader(pkt.Data()); ok {
			return psr > 0 && pch > 0
		}
		return false
	default:
		return sr > 0 && ch > 0
	}
}

func audioConfigReady(segState *hlswriter.SegmentState, streams map[int]*StreamState) bool {
	for _, ss := range streams {
		if ss == nil || ss.CachedMediaType != astiav.MediaTypeAudio {
			continue
		}
		target := resolveTargetCodecForAudio(segState, ss)
		switch target {
		case astiav.CodecIDAac, astiav.CodecIDMp2, astiav.CodecIDMp3:
			sr, ch := resolveAudioParamsForStream(segState, ss)
			if sr <= 0 || ch <= 0 {
				return false
			}
		default:
			continue
		}
	}
	return true
}

func suppressRollbackCodecFlap(segState *hlswriter.SegmentState, s *StreamState, expectedCodec, observedCodec astiav.CodecID) bool {
	if segState == nil || s == nil || s.InputStream == nil {
		return false
	}
	if !segState.PendingAudioSwitchTransition &&
		!segState.SegmentTransitionAudioSwitch &&
		!segState.SegmentEndedByAudioSwitch {
		return false
	}
	if segState.LastAudioCodecSwitchStream != s.InputStream.Index() {
		return false
	}
	// During an active audio-switch transition, suppress immediate reverse
	// codec flaps (AAC<->MP2 oscillation) so we do not re-arm discontinuity
	// every few packets before the transition settles.
	return segState.LastAudioCodecSwitchTo == expectedCodec &&
		segState.LastAudioCodecSwitchFrom == observedCodec
}

func isAudioCodecFlapSuppressed(segState *hlswriter.SegmentState, now time.Time) bool {
	if segState == nil || segState.AudioCodecFlapSuppressUntil.IsZero() {
		return false
	}
	return now.Before(segState.AudioCodecFlapSuppressUntil)
}

func observedAudioCodecFromPacket(expected astiav.CodecID, data []byte) astiav.CodecID {
	if len(data) == 0 {
		return 0
	}
	if _, _, ok := utils.ParseADTSHeader(data); ok {
		return astiav.CodecIDAac
	}
	if _, _, ok := utils.ParseMPEGAudioHeader(data); ok {
		if expected == astiav.CodecIDMp3 {
			return astiav.CodecIDMp3
		}
		return astiav.CodecIDMp2
	}
	return 0
}

func clearPendingObservedAudioCodec(s *StreamState) {
	if s == nil {
		return
	}
	if s.PendingAudioCodecID == 0 {
		return
	}
	s.PendingAudioCodecID = 0
	s.PendingAudioCodecSince = time.Time{}
}

func confirmObservedAudioCodecSwitch(segState *hlswriter.SegmentState, s *StreamState, observed astiav.CodecID, now time.Time) bool {
	if s == nil || observed == 0 {
		return true
	}
	if s.PendingAudioCodecID != observed {
		s.PendingAudioCodecID = observed
		s.PendingAudioCodecSince = now
		return false
	}
	minHold := stablePendingTransitionAudioMinDuration
	if segState != nil &&
		!segState.LastAudioCodecSwitchAt.IsZero() &&
		now.Sub(segState.LastAudioCodecSwitchAt) <= audioCodecSwitchRollbackWindow &&
		segState.LastAudioCodecSwitchFrom == observed {
		minHold = audioCodecSwitchRollbackWindow
	}
	if now.Sub(s.PendingAudioCodecSince) < minHold {
		return false
	}
	s.PendingAudioCodecID = 0
	s.PendingAudioCodecSince = time.Time{}
	return true
}
