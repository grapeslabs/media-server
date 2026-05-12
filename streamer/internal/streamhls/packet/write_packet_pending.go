package packet

import (
	"fmt"
	"math"
	"sort"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
)

func bufferPendingAudio(segState *hlswriter.SegmentState, s *StreamState, pkt *astiav.Packet) {
	if segState == nil || s == nil || pkt == nil || s.InputStream == nil {
		return
	}
	if s.CachedMediaType == astiav.MediaTypeAudio &&
		!isHLSSyncableAudioCodec(resolveTargetCodecForAudio(segState, s)) {
		return
	}
	idx := s.InputStream.Index()
	clone := astiav.AllocPacket()
	if clone == nil {
		return
	}
	if err := clone.Ref(pkt); err != nil {
		clone.Free()
		return
	}
	if segState.PendingAudio == nil {
		segState.PendingAudio = make(map[int][]*astiav.Packet)
	}
	segState.PendingAudio[idx] = append(segState.PendingAudio[idx], clone)
	if segState.PendingAudioTB == nil {
		segState.PendingAudioTB = make(map[int]astiav.Rational)
	}
	tb := s.CachedTimeBase
	if tb.Num() == 0 && tb.Den() == 0 {
		tb = astiav.NewRational(1, 90000)
	}
	segState.PendingAudioTB[idx] = tb

	if len(segState.PendingAudio[idx]) > maxPendingAudioPackets {
		drop := segState.PendingAudio[idx][0]
		segState.PendingAudio[idx] = segState.PendingAudio[idx][1:]
		if drop != nil {
			drop.Free()
		}
	}
}

func bufferPendingVideo(segState *hlswriter.SegmentState, s *StreamState, pkt *astiav.Packet) {
	if segState == nil || s == nil || pkt == nil || s.InputStream == nil {
		return
	}
	if isCorruptPacket(pkt) {
		return
	}
	idx := s.InputStream.Index()
	clone := astiav.AllocPacket()
	if clone == nil {
		return
	}
	if err := clone.Ref(pkt); err != nil {
		clone.Free()
		return
	}
	if segState.PendingVideo == nil {
		segState.PendingVideo = make(map[int][]*astiav.Packet)
	}
	if segState.PendingVideoAt == nil {
		segState.PendingVideoAt = make(map[int][]time.Time)
	}
	if segState.PendingVideoSignature == nil {
		segState.PendingVideoSignature = make(map[int][]string)
	}
	segState.PendingVideo[idx] = append(segState.PendingVideo[idx], clone)
	segState.PendingVideoAt[idx] = append(segState.PendingVideoAt[idx], time.Now())
	segState.PendingVideoSignature[idx] = append(segState.PendingVideoSignature[idx], videoActiveSegmentInputSignature(s))
	if segState.PendingVideoTB == nil {
		segState.PendingVideoTB = make(map[int]astiav.Rational)
	}
	tb := s.CachedTimeBase
	if tb.Num() == 0 && tb.Den() == 0 {
		tb = astiav.NewRational(1, 90000)
	}
	segState.PendingVideoTB[idx] = tb

	if len(segState.PendingVideo[idx]) > maxPendingVideoPackets {
		drop := segState.PendingVideo[idx][0]
		segState.PendingVideo[idx] = segState.PendingVideo[idx][1:]
		if ts := segState.PendingVideoAt[idx]; len(ts) > 0 {
			segState.PendingVideoAt[idx] = ts[1:]
		}
		if sigs := segState.PendingVideoSignature[idx]; len(sigs) > 0 {
			segState.PendingVideoSignature[idx] = sigs[1:]
		}
		if drop != nil {
			drop.Free()
		}
	}
}

func dropLatestPendingVideo(segState *hlswriter.SegmentState, streamIdx int) {
	if segState == nil || segState.PendingVideo == nil {
		return
	}
	list := segState.PendingVideo[streamIdx]
	if len(list) == 0 {
		return
	}
	last := list[len(list)-1]
	segState.PendingVideo[streamIdx] = list[:len(list)-1]
	if segState.PendingVideoAt != nil {
		if ts := segState.PendingVideoAt[streamIdx]; len(ts) > 0 {
			segState.PendingVideoAt[streamIdx] = ts[:len(ts)-1]
		}
	}
	if segState.PendingVideoSignature != nil {
		if sigs := segState.PendingVideoSignature[streamIdx]; len(sigs) > 0 {
			segState.PendingVideoSignature[streamIdx] = sigs[:len(sigs)-1]
		}
	}
	if last != nil {
		last.Free()
	}
	if len(segState.PendingVideo[streamIdx]) == 0 {
		delete(segState.PendingVideo, streamIdx)
		if segState.PendingVideoTB != nil {
			delete(segState.PendingVideoTB, streamIdx)
		}
		if segState.PendingVideoAt != nil {
			delete(segState.PendingVideoAt, streamIdx)
		}
		if segState.PendingVideoSignature != nil {
			delete(segState.PendingVideoSignature, streamIdx)
		}
	}
}

func isVideoKeyPacket(pkt *astiav.Packet, s *StreamState) bool {
	if pkt == nil || s == nil {
		return false
	}
	codecID := s.EffectiveCodecID()
	return utils.IsBoundaryStartPacket(pkt.Data(), codecID, pkt.Flags()&1 != 0)
}

func isVideoBoundaryStartPacket(pkt *astiav.Packet, s *StreamState) bool {
	if !isVideoKeyPacket(pkt, s) {
		return false
	}
	if pkt == nil || s == nil {
		return false
	}
	codecID := s.EffectiveCodecID()
	switch codecID {
	case astiav.CodecIDH264, astiav.CodecIDHevc:
		syncVideoParamSetStateForCodec(s, codecID)
		if len(s.InitNALUs) > 0 {
			s.MarkObservedVideoParamSetsFromNALUs(codecID, s.InitNALUs)
			updateCachedVideoParamSetPrefix(s, codecID, buildVideoParamSetPrefixFromNALUs(codecID, s.InitNALUs))
		}
		if s.UseTranscode && len(s.TranscodeExtraData) > 0 {
			observeVideoParamSetsFromExtraData(s, codecID, s.TranscodeExtraData)
			updateCachedVideoParamSetPrefix(s, codecID, buildVideoParamSetPrefixFromExtraData(codecID, s.TranscodeExtraData))
		}
		if s.InputStream != nil && s.InputStream.CodecParameters() != nil {
			updateCachedVideoParamSetPrefix(s, codecID, buildVideoParamSetPrefixFromExtraData(codecID, s.InputStream.CodecParameters().ExtraData()))
		}
		observeVideoParamSetsFromPacketData(s, codecID, pkt.Data())
		if packetHasCompleteParamSets(pkt.Data(), codecID, s.NALULengthSize) {
			return true
		}
		_, ok := buildBoundaryVideoParamSetPrefix(s, pkt.Data())
		return ok
	default:
		return true
	}
}

func dropLeadingPendingVideoUntilBoundary(segState *hlswriter.SegmentState, streamIdx int, s *StreamState, list []*astiav.Packet) []*astiav.Packet {
	if segState == nil || s == nil || len(list) == 0 {
		return list
	}
	firstKeep := -1
	for i, pkt := range list {
		if isVideoBoundaryStartPacket(pkt, s) {
			firstKeep = i
			break
		}
	}

	dropUpTo := len(list)
	if firstKeep >= 0 {
		dropUpTo = firstKeep
	}
	for i := 0; i < dropUpTo; i++ {
		if list[i] != nil {
			list[i].Free()
		}
	}

	if segState.PendingVideoAt != nil {
		ts := segState.PendingVideoAt[streamIdx]
		if firstKeep < 0 || firstKeep >= len(ts) {
			segState.PendingVideoAt[streamIdx] = nil
		} else {
			segState.PendingVideoAt[streamIdx] = ts[firstKeep:]
		}
	}
	if segState.PendingVideoSignature != nil {
		sigs := segState.PendingVideoSignature[streamIdx]
		if firstKeep < 0 || firstKeep >= len(sigs) {
			segState.PendingVideoSignature[streamIdx] = nil
		} else {
			segState.PendingVideoSignature[streamIdx] = sigs[firstKeep:]
		}
	}

	if firstKeep < 0 || firstKeep >= len(list) {
		return nil
	}
	return list[firstKeep:]
}

func isCorruptPacket(pkt *astiav.Packet) bool {
	return pkt != nil && pkt.Flags().Has(astiav.PacketFlagCorrupt)
}

func audioAheadOfVideoTooFar(segState *hlswriter.SegmentState, ptsSec float64) bool {
	if segState == nil || segState.SegmentVideoPkts == 0 || segState.SegmentLastVideo <= 0 {
		return false
	}
	return ptsSec-segState.SegmentLastVideo > activeAudioLeadCloseSec
}

func shouldBufferRotatingAudioForNextSegment(segState *hlswriter.SegmentState, s *StreamState, pkt *astiav.Packet, num int64, den int64) bool {
	if segState == nil || s == nil || pkt == nil || s.InputStream == nil {
		return false
	}
	if !segState.RotationReq || segState.Ctx == nil || s.CachedMediaType != astiav.MediaTypeAudio {
		return false
	}
	base := pkt.Pts()
	if base < 0 {
		base = pkt.Dts()
	}
	if base < 0 {
		return false
	}
	expectedDelta := expectedDeltaForPacket(pkt, s, num, den)
	ptsSec, ok := projectedPacketSecForSegmentStart(segState, s.InputStream.Index(), base, expectedDelta, num, den, true)
	if !ok {
		return false
	}
	return audioAheadOfVideoTooFar(segState, ptsSec)
}

func videoAheadOfAudioTooFar(segState *hlswriter.SegmentState, ptsSec float64) bool {
	if segState == nil || segState.SegmentAudioPkts == 0 || segState.SegmentLastAudio <= 0 {
		return false
	}
	return ptsSec-segState.SegmentLastAudio > activeAudioLeadCloseSec
}

func closeActiveSegmentForVideoAudioLead(segState *hlswriter.SegmentState, sc *config.StreamConfig, ptsSec float64, s *StreamState, pkt *astiav.Packet) {
	if segState == nil || segState.Ctx == nil {
		return
	}
	lead := ptsSec - segState.SegmentLastAudio
	if lead < 0 {
		lead = 0
	}
	suppressFor := audioSyncSuppressionDuration(sc)
	now := time.Now()
	until := now.Add(suppressFor)
	if until.After(segState.AudioSyncSuppressedUntil) {
		segState.AudioSyncSuppressedUntil = until
	}
	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}
	logging.Warnf("HLS A/V active segment split (uid:%s): video leads audio by %.3fs, closing synced segment and suppressing audio for %s",
		uid, lead, suppressFor)
	segState.SegmentEndedByAVSplit = true
	hlswriter.CloseCurrentSegment(segState, sc, 0)
	segState.PendingDiscontinuity = true
	segState.DiscontinuityResetDone = false
	hlswriter.MarkTimelineDiscontinuity(segState)
	if s != nil && isVideoBoundaryStartPacket(pkt, s) {
		bufferPendingVideo(segState, s, pkt)
	}
	segState.WaitingForKeyframe = true
	if segState.WaitingKeyframeSince.IsZero() {
		segState.WaitingKeyframeSince = now
	}
	segState.WaitingForAudioSync = false
	segState.WaitingAudioSince = time.Time{}
	segState.PendingKeyPTS = 0
}

func logVideoAudioLead(segState *hlswriter.SegmentState, sc *config.StreamConfig, ptsSec float64) {
	if segState == nil {
		return
	}
	lead := ptsSec - segState.SegmentLastAudio
	if lead < 0 {
		lead = 0
	}
	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}
	logging.Debugf("HLS A/V lead observed (uid:%s): video leads audio by %.3fs", uid, lead)
}

func activeSegmentHasOutputStream(segState *hlswriter.SegmentState, s *StreamState) bool {
	if segState == nil || s == nil || s.InputStream == nil || segState.Ctx == nil || segState.StreamMap == nil {
		return false
	}
	_, ok := segState.StreamMap[s.InputStream.Index()]
	return ok
}

func activeVideoOnlySegmentCanPublishBeforeAudioRejoin(segState *hlswriter.SegmentState, sc *config.StreamConfig) bool {
	if segState == nil || segState.Ctx == nil || segState.SegmentVideoPkts == 0 {
		return false
	}
	dur := segState.SegmentLastVideo - segState.StartPTS
	if sc == nil || sc.SegmentDuration <= 0 {
		return dur >= 1.0
	}
	return dur >= float64(sc.SegmentDuration)
}

func handleAudioRejoinForActiveVideoOnlySegment(
	pkt *astiav.Packet,
	s *StreamState,
	segState *hlswriter.SegmentState,
	sc *config.StreamConfig,
	hasVideo bool,
	now time.Time,
) bool {
	if segState == nil || s == nil || pkt == nil || s.InputStream == nil || s.CachedMediaType != astiav.MediaTypeAudio {
		return false
	}
	if segState.Ctx == nil || activeSegmentHasOutputStream(segState, s) {
		return false
	}
	if !hasVideo || segState.SegmentVideoPkts == 0 {
		return true
	}
	if !isMuxableAudioPacket(segState, s, pkt) {
		return true
	}

	uid := ""
	if sc != nil {
		uid = sc.StreamUID
	}
	if !activeVideoOnlySegmentCanPublishBeforeAudioRejoin(segState, sc) {
		logging.Infof("HLS audio rejoin (uid:%s idx:%d): aborting short video-only segment before audio-synced restart",
			uid, s.InputStream.Index())
		segState.AudioSyncSuppressedUntil = time.Time{}
		hlswriter.AbortCurrentSegmentWithConfig(segState, sc)
		hlswriter.NoteRepeatedUnpublishedSegmentDrop(segState, sc, "short video-only audio rejoin", now)
		bufferPendingAudio(segState, s, pkt)
		segState.WaitingForKeyframe = true
		segState.WaitingKeyframeSince = now
		segState.WaitingForAudioSync = false
		segState.WaitingAudioSince = time.Time{}
		segState.PendingKeyPTS = 0
		return true
	}
	logging.Infof("HLS audio rejoin (uid:%s idx:%d): closing video-only segment before adding audio stream",
		uid, s.InputStream.Index())
	segState.AudioSyncSuppressedUntil = time.Time{}
	hlswriter.CloseCurrentSegment(segState, sc, 0)
	segState.PendingDiscontinuity = true
	segState.DiscontinuityResetDone = false
	hlswriter.MarkTimelineDiscontinuity(segState)
	bufferPendingAudio(segState, s, pkt)
	segState.WaitingForKeyframe = true
	segState.WaitingKeyframeSince = now
	segState.WaitingForAudioSync = false
	segState.WaitingAudioSince = time.Time{}
	segState.PendingKeyPTS = 0
	return true
}

func dropCorruptPendingVideo(segState *hlswriter.SegmentState, streamIdx int, list []*astiav.Packet) []*astiav.Packet {
	if segState == nil || len(list) == 0 {
		return list
	}

	var ts []time.Time
	if segState.PendingVideoAt != nil {
		ts = segState.PendingVideoAt[streamIdx]
	}
	var sigs []string
	if segState.PendingVideoSignature != nil {
		sigs = segState.PendingVideoSignature[streamIdx]
	}

	kept := make([]*astiav.Packet, 0, len(list))
	keptTS := make([]time.Time, 0, len(list))
	keptSigs := make([]string, 0, len(list))
	for i, pkt := range list {
		if isCorruptPacket(pkt) {
			pkt.Free()
			continue
		}
		kept = append(kept, pkt)
		if len(ts) > i {
			keptTS = append(keptTS, ts[i])
		}
		if len(sigs) > i {
			keptSigs = append(keptSigs, sigs[i])
		}
	}

	if segState.PendingVideoAt != nil {
		if len(keptTS) == 0 {
			segState.PendingVideoAt[streamIdx] = nil
		} else {
			segState.PendingVideoAt[streamIdx] = keptTS
		}
	}
	if segState.PendingVideoSignature != nil {
		if len(keptSigs) == 0 {
			segState.PendingVideoSignature[streamIdx] = nil
		} else {
			segState.PendingVideoSignature[streamIdx] = keptSigs
		}
	}

	return kept
}

func isTransitionPendingVideoStartPacket(segState *hlswriter.SegmentState, s *StreamState, pkt *astiav.Packet) bool {
	if pkt == nil || s == nil {
		return false
	}
	if !isVideoBoundaryStartPacket(pkt, s) {
		return false
	}
	return videoConfigReadyForStart(segState, s, pkt)
}

func preparePendingTransitionVideoForStart(segState *hlswriter.SegmentState, streams map[int]*StreamState) (float64, bool) {
	if segState == nil || !segState.PendingAudioSwitchTransition {
		return 0, true
	}

	videoIdx := make([]int, 0, len(streams))
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			videoIdx = append(videoIdx, idx)
		}
	}
	if len(videoIdx) == 0 {
		return 0, true
	}
	sort.Ints(videoIdx)

	maxStartSec := 0.0
	for _, idx := range videoIdx {
		ss := streams[idx]
		list := segState.PendingVideo[idx]
		if len(list) == 0 {
			return 0, false
		}

		firstKeep := -1
		startSec := 0.0
		for i, pkt := range list {
			if !isTransitionPendingVideoStartPacket(segState, ss, pkt) {
				continue
			}
			firstKeep = i

			tb := ss.CachedTimeBase
			if segState.PendingVideoTB != nil {
				if v, ok := segState.PendingVideoTB[idx]; ok {
					tb = v
				}
			}
			num := int64(tb.Num())
			den := int64(tb.Den())
			if num == 0 && den == 0 {
				num = 1
				den = 90000
			}
			if den == 0 {
				den = 1
			}

			base := videoBaseTimestamp(pkt.Pts(), pkt.Dts())
			if base >= 0 {
				expectedDelta := expectedDeltaForPacket(pkt, ss, num, den)
				startSec = float64(base) * float64(num) / float64(den)
				if projectedSec, ok := projectedPacketSecForSegmentStart(segState, idx, base, expectedDelta, num, den, false); ok {
					startSec = projectedSec
				}
			}
			break
		}

		dropUpTo := len(list)
		if firstKeep >= 0 {
			dropUpTo = firstKeep
		}
		for i := 0; i < dropUpTo; i++ {
			if list[i] != nil {
				list[i].Free()
			}
		}

		if segState.PendingVideoAt != nil {
			ts := segState.PendingVideoAt[idx]
			if firstKeep < 0 || firstKeep >= len(ts) {
				segState.PendingVideoAt[idx] = nil
			} else {
				segState.PendingVideoAt[idx] = ts[firstKeep:]
			}
		}
		if segState.PendingVideoSignature != nil {
			sigs := segState.PendingVideoSignature[idx]
			if firstKeep < 0 || firstKeep >= len(sigs) {
				segState.PendingVideoSignature[idx] = nil
			} else {
				segState.PendingVideoSignature[idx] = sigs[firstKeep:]
			}
		}

		if firstKeep < 0 || firstKeep >= len(list) {
			segState.PendingVideo[idx] = nil
			return 0, false
		}

		segState.PendingVideo[idx] = list[firstKeep:]
		if startSec > maxStartSec {
			maxStartSec = startSec
		}
	}

	return maxStartSec, true
}

func lastTransitionPendingVideoStartIndex(segState *hlswriter.SegmentState, s *StreamState, list []*astiav.Packet) (int, float64, bool) {
	if segState == nil || s == nil || len(list) == 0 {
		return 0, 0, false
	}

	tb := s.CachedTimeBase
	if segState.PendingVideoTB != nil && s.InputStream != nil {
		if v, ok := segState.PendingVideoTB[s.InputStream.Index()]; ok {
			tb = v
		}
	}
	num := int64(tb.Num())
	den := int64(tb.Den())
	if num == 0 && den == 0 {
		num = 1
		den = 90000
	}
	if den == 0 {
		den = 1
	}

	lastIdx := -1
	lastStartSec := 0.0
	for i, pkt := range list {
		if !isTransitionPendingVideoStartPacket(segState, s, pkt) {
			continue
		}
		base := videoBaseTimestamp(pkt.Pts(), pkt.Dts())
		if base < 0 {
			continue
		}
		expectedDelta := expectedDeltaForPacket(pkt, s, num, den)
		startSec := float64(base) * float64(num) / float64(den)
		if projectedSec, ok := projectedPacketSecForSegmentStart(segState, s.InputStream.Index(), base, expectedDelta, num, den, false); ok {
			startSec = projectedSec
		}
		lastIdx = i
		lastStartSec = startSec
	}
	if lastIdx < 0 {
		return 0, 0, false
	}
	return lastIdx, lastStartSec, true
}

func packetLooksAnnexB(data []byte) bool {
	if len(data) < 3 {
		return false
	}
	if data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 {
		return true
	}
	return len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x00 && data[3] == 0x01
}

func buildVideoParamSetPrefixFromPacket(codecID astiav.CodecID, data []byte, lengthSize int) []byte {
	vps, sps, pps := splitVideoParamSets(codecID, data, lengthSize)
	return buildVideoParamSetPrefix(codecID, vps, sps, pps)
}

func prependVideoParamSetsIfNeeded(pkt *astiav.Packet, s *StreamState, segState *hlswriter.SegmentState) (*astiav.Packet, bool) {
	if pkt == nil || s == nil || segState == nil {
		return nil, false
	}
	if segState.SegmentEndedByAudioSwitch || segState.SegmentTransitionRollback {
		return nil, false
	}
	codecID := s.EffectiveCodecID()
	if codecID != astiav.CodecIDH264 && codecID != astiav.CodecIDHevc {
		return nil, false
	}
	if !hasUsableCachedVideoParamPrefix(s) {
		return nil, false
	}
	data := pkt.Data()
	if len(data) == 0 {
		return nil, false
	}
	if !packetLooksAnnexB(data) {
		return nil, false
	}
	if packetHasCompleteParamSets(data, codecID, s.NALULengthSize) {
		return nil, false
	}
	prefix, ok := buildBoundaryVideoParamSetPrefix(s, data)
	if !ok || len(prefix) == 0 {
		return nil, false
	}

	merged := make([]byte, 0, len(prefix)+len(data))
	merged = append(merged, prefix...)
	merged = append(merged, data...)

	clone := astiav.AllocPacket()
	if clone == nil {
		return nil, false
	}
	if err := clone.FromData(merged); err != nil {
		clone.Free()
		return nil, false
	}
	clone.SetPts(pkt.Pts())
	clone.SetDts(pkt.Dts())
	clone.SetDuration(pkt.Duration())
	return clone, true
}

func hasUsableCachedVideoParamPrefix(s *StreamState) bool {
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
	if !cachedVideoParamPrefixMatchesStream(s) {
		return false
	}
	return packetHasCompleteParamSets(s.LastVideoParamSetPrefix, codecID, 0)
}

func normalizeMuxerTimestamps(curPts, curDts, lastPts, lastDts int64, isVideo bool, expectedDelta int64) (int64, int64) {
	step := expectedDelta
	if step < 1 {
		step = 1
	}
	if curDts <= lastDts {
		// Keep mux timeline strictly monotonic but avoid aggressive frame-step forcing
		// that can over-correct valid VFR/irregular packet cadence.
		curDts = lastDts + step
	}
	if curPts < curDts {
		curPts = curDts
	}
	if isVideo {
		if curPts < curDts {
			curPts = curDts
		}
		return curPts, curDts
	}
	minPts := lastPts + 1
	if expectedDelta > 0 {
		minPts = lastPts + step
	}
	if curPts < minPts {
		curPts = minPts
	}
	if curDts > curPts {
		curDts = curPts
	}
	return curPts, curDts
}

func firstBoundaryVideoPTSAfterPreviousSegment(curPts, curDts, lastPts int64, hadLast bool, isFirstBoundary bool, expectedDelta int64) int64 {
	if !isFirstBoundary || !hadLast || curPts > lastPts {
		return curPts
	}
	step := expectedDelta
	if step < 1 {
		step = 1
	}
	candidate := lastPts + step
	if candidate < curDts {
		candidate = curDts
	}
	return candidate
}

func resolveMuxerTimestampFloor(segState *hlswriter.SegmentState, outIdx, streamIdx int) (int64, int64, bool) {
	if segState == nil {
		return 0, 0, false
	}

	lastPts := int64(0)
	lastDts := int64(0)
	hadLast := false

	if segState.LastMuxerDts != nil {
		if v, ok := segState.LastMuxerDts[outIdx]; ok {
			lastDts = v
			hadLast = true
		}
	}
	if segState.LastMuxerPts != nil {
		if v, ok := segState.LastMuxerPts[outIdx]; ok {
			lastPts = v
			hadLast = true
		}
	}

	if segState.LastGlobalMuxerDts != nil {
		if v, ok := segState.LastGlobalMuxerDts[streamIdx]; ok {
			if !hadLast || v > lastDts {
				lastDts = v
			}
			hadLast = true
		}
	}
	if segState.LastGlobalMuxerPts != nil {
		if v, ok := segState.LastGlobalMuxerPts[streamIdx]; ok {
			if !hadLast || v > lastPts {
				lastPts = v
			}
			hadLast = true
		}
	}

	if !hadLast {
		return 0, 0, false
	}
	if lastPts < lastDts {
		lastPts = lastDts
	}
	return lastPts, lastDts, true
}

func convertExpectedDeltaToTimeBase(delta int64, srcTB, dstTB astiav.Rational) int64 {
	if delta <= 0 {
		return 0
	}
	srcNum := int64(srcTB.Num())
	srcDen := int64(srcTB.Den())
	dstNum := int64(dstTB.Num())
	dstDen := int64(dstTB.Den())
	if srcNum <= 0 || srcDen <= 0 || dstNum <= 0 || dstDen <= 0 {
		return delta
	}

	seconds := float64(delta) * float64(srcNum) / float64(srcDen)
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return delta
	}
	converted := int64(math.Round(seconds * float64(dstDen) / float64(dstNum)))
	if converted < 1 {
		return 1
	}
	return converted
}

func maybeEscalateTimestampCorrectionBurst(segState *hlswriter.SegmentState, sc *config.StreamConfig) {
	_ = sc
	if segState == nil || (segState.SegmentVideoTSCorrections < video_ts_correction_burst_limit &&
		segState.SegmentAudioTSCorrections < audio_ts_correction_burst_limit) {
		return
	}
	// Intentionally no discontinuity/reconnect escalation here:
	// correction bursts are expected on missing-TS and mixed-cadence sources.
}

func writePacketToMuxer(pkt *astiav.Packet, s *StreamState, segState *hlswriter.SegmentState, sc *config.StreamConfig, isVideo bool) {
	if pkt == nil || s == nil || segState == nil || segState.Ctx == nil || s.InputStream == nil {
		return
	}
	pktToWrite := pkt
	clonedFirstVideo := false
	if isVideo && segState.SegmentVideoPkts == 0 && isVideoBoundaryStartPacket(pkt, s) {
		if withPrefix, ok := prependVideoParamSetsIfNeeded(pkt, s, segState); ok && withPrefix != nil {
			pktToWrite = withPrefix
			clonedFirstVideo = true
		}
	}
	if clonedFirstVideo {
		defer func() {
			pktToWrite.Free()
		}()
	}
	outStream, ok := segState.StreamMap[s.InputStream.Index()]
	if !ok {
		return
	}
	outIdx := outStream.Index()
	pktToWrite.SetStreamIndex(outIdx)
	srcTB := s.CachedTimeBase
	if srcTB.Num() == 0 && srcTB.Den() == 0 {
		srcTB = astiav.NewRational(1, 90000)
	}
	srcExpectedDelta := expectedDeltaForPacket(pkt, s, int64(srcTB.Num()), int64(srcTB.Den()))
	muxTB := outStream.TimeBase()
	muxExpectedDelta := convertExpectedDeltaToTimeBase(srcExpectedDelta, srcTB, muxTB)
	pktToWrite.RescaleTs(srcTB, muxTB)
	pktToWrite.SetPos(-1)

	ctx := segState.Ctx
	if ctx == nil {
		return
	}

	if segState.LastMuxerDts == nil {
		segState.LastMuxerDts = make(map[int]int64)
	}
	if segState.LastMuxerPts == nil {
		segState.LastMuxerPts = make(map[int]int64)
	}
	if segState.LastGlobalMuxerDts == nil {
		segState.LastGlobalMuxerDts = make(map[int]int64)
	}
	if segState.LastGlobalMuxerPts == nil {
		segState.LastGlobalMuxerPts = make(map[int]int64)
	}
	streamIdx := s.InputStream.Index()
	lastPts, lastDts, hadLast := resolveMuxerTimestampFloor(segState, outIdx, streamIdx)
	curDts := pktToWrite.Dts()
	curPts := pktToWrite.Pts()
	origMuxDts := curDts
	origMuxPts := curPts
	curPts, curDts = normalizeMuxerTimestamps(curPts, curDts, lastPts, lastDts, isVideo, muxExpectedDelta)
	pktToWrite.SetDts(curDts)
	pktToWrite.SetPts(curPts)
	if hadLast {
		if curDts != origMuxDts || curPts != origMuxPts {
			if isVideo {
				segState.SegmentVideoTSCorrections++
			} else {
				segState.SegmentAudioTSCorrections++
			}
			maybeEscalateTimestampCorrectionBurst(segState, sc)
		}
	}
	segState.LastMuxerDts[outIdx] = curDts
	segState.LastMuxerPts[outIdx] = curPts
	segState.LastGlobalMuxerDts[streamIdx] = curDts
	segState.LastGlobalMuxerPts[streamIdx] = curPts
	logPts := curPts
	logDts := curDts
	recordFirstVideo := false
	firstVideoIsKey := false
	firstVideoHasParamSets := false
	statMedia := astiav.MediaTypeUnknown
	statPtsSec := 0.0
	hasStatMedia := false
	if segState.OutStreamMedia != nil {
		if mt, ok := segState.OutStreamMedia[outIdx]; ok {
			hasStatMedia = true
			statMedia = mt
			if mt == astiav.MediaTypeVideo && segState.SegmentVideoPkts == 0 {
				recordFirstVideo = true
				codecID := s.EffectiveCodecID()
				firstVideoIsKey = isVideoKeyPacket(pktToWrite, s)
				paramSetLengthSize := s.NALULengthSize
				if clonedFirstVideo {
					paramSetLengthSize = 0
				}
				firstVideoHasParamSets = packetHasCompleteParamSets(pktToWrite.Data(), codecID, paramSetLengthSize)
			}
		}
	}
	outTB := outStream.TimeBase()
	tbNum := float64(outTB.Num())
	tbDen := float64(outTB.Den())
	if tbNum == 0 {
		tbNum = 1
	}
	if tbDen == 0 {
		tbDen = 1
	}
	statPtsSec = float64(pktToWrite.Pts()) * tbNum / tbDen
	statEndSec := statPtsSec
	if duration := pktToWrite.Duration(); duration > 0 {
		statEndSec += float64(duration) * tbNum / tbDen
	}
	if err := ctx.WriteInterleavedFrame(pktToWrite); err != nil {
		now := time.Now()
		segState.MuxWriteErrStreak++
		shouldLog := segState.LastMuxWriteErrLog.IsZero() ||
			now.Sub(segState.LastMuxWriteErrLog) >= 5*time.Second ||
			segState.MuxWriteErrStreak <= 2
		if shouldLog {
			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}
			mediaType := s.CachedMediaType
			if segState.OutStreamMedia != nil {
				if mt, ok := segState.OutStreamMedia[outIdx]; ok {
					mediaType = mt
				}
			}
			logging.Errorf(
				"hls.mux.write failed uid=%s in_idx=%d out_idx=%d media=%v streak=%d pts=%d dts=%d tmp=%s: %v",
				uid,
				s.InputStream.Index(),
				outIdx,
				mediaType,
				segState.MuxWriteErrStreak,
				logPts,
				logDts,
				segState.TmpPath,
				err,
			)
			segState.LastMuxWriteErrLog = now
		}
		if segState.MuxWriteErrStreak >= 3 {
			segState.NeedInputReconnect = true
			segState.NeedInputReconnectInfo = fmt.Sprintf("mux write failed %d times: %v", segState.MuxWriteErrStreak, err)
		}
		if utils.IsNoSpaceErr(err) {
			osRemoveSafe(segState.TmpPath)
		}
		segState.SegmentWriteFailed = true
		segState.SegmentWriteFailReason = err.Error()
		hlswriter.CloseCurrentSegment(segState, sc, 0)
		return
	}
	segState.MuxWriteErrStreak = 0
	segState.LastMuxWriteErrLog = time.Time{}

	segState.LastWriteTime = time.Now()
	segState.BytesWritten += int64(pktToWrite.Size())
	if hasStatMedia {
		switch statMedia {
		case astiav.MediaTypeVideo:
			if segState.SegmentVideoPkts == 0 {
				segState.SegmentFirstVideoWritten = true
				segState.SegmentFirstVideoIsKey = recordFirstVideo && firstVideoIsKey
				segState.SegmentFirstVideoHasParamSets = recordFirstVideo && firstVideoHasParamSets
				segState.SegmentFirstVideo = statPtsSec
			} else if gap := statPtsSec - segState.SegmentLastVideo; gap > segState.SegmentVideoMaxGap {
				segState.SegmentVideoMaxGap = gap
			}
			segState.SegmentVideoPkts++
			segState.SegmentLastVideo = statEndSec
		case astiav.MediaTypeAudio:
			if segState.SegmentAudioPkts == 0 {
				segState.SegmentFirstAudio = statPtsSec
			}
			segState.SegmentAudioPkts++
			segState.SegmentLastAudio = statEndSec
		}
	}
	if segState.HasStartPTS && hasStatMedia {
		segmentDur := statPtsSec - segState.StartPTS
		if segmentDur < 0 {
			segmentDur = 0
		}
		if abort, reason := hlswriter.ShouldAbortTransitionSegmentEarly(segState, sc, segmentDur); abort {
			uid := ""
			if sc != nil {
				uid = sc.StreamUID
			}
			logging.Warnf("HLS transition segment early abort (uid:%s): %s", uid, reason)
			hlswriter.CloseCurrentSegment(segState, sc, 0)
			return
		}
	}

	healthy, reason := hlswriter.CheckSegmentHealth(segState, sc)
	if !healthy {
		logging.Warnf("HLS segment unhealthy (uid:%s): %s - forcing close", sc.StreamUID, reason)
		hlswriter.ForceCloseSegment(segState, sc, reason)
	}
}

func flushPendingAudio(segState *hlswriter.SegmentState, streams map[int]*StreamState, sc *config.StreamConfig) {
	if segState == nil || segState.PendingAudio == nil || segState.Ctx == nil {
		return
	}
	retainedAudio := make(map[int][]*astiav.Packet)
	retainedAudioTB := make(map[int]astiav.Rational)
	toWriteAudio := make(map[int][]*astiav.Packet)
	toWriteAudioTB := make(map[int]astiav.Rational)
	for idx, list := range segState.PendingAudio {
		ss := streams[idx]
		if ss == nil || ss.CachedMediaType != astiav.MediaTypeAudio {
			for _, pkt := range list {
				if pkt != nil {
					pkt.Free()
				}
			}
			delete(segState.PendingAudio, idx)
			if segState.PendingAudioTB != nil {
				delete(segState.PendingAudioTB, idx)
			}
			continue
		}
		if !isHLSSyncableAudioCodec(resolveTargetCodecForAudio(segState, ss)) {
			for _, pkt := range list {
				if pkt != nil {
					pkt.Free()
				}
			}
			delete(segState.PendingAudio, idx)
			if segState.PendingAudioTB != nil {
				delete(segState.PendingAudioTB, idx)
			}
			continue
		}
		if segState.StreamMap == nil {
			retainedAudio[idx] = list
			if segState.PendingAudioTB != nil {
				if v, ok := segState.PendingAudioTB[idx]; ok {
					retainedAudioTB[idx] = v
				}
			}
			delete(segState.PendingAudio, idx)
			if segState.PendingAudioTB != nil {
				delete(segState.PendingAudioTB, idx)
			}
			continue
		}
		if _, ok := segState.StreamMap[idx]; !ok {
			retainedAudio[idx] = list
			if segState.PendingAudioTB != nil {
				if v, ok := segState.PendingAudioTB[idx]; ok {
					retainedAudioTB[idx] = v
				}
			}
			delete(segState.PendingAudio, idx)
			if segState.PendingAudioTB != nil {
				delete(segState.PendingAudioTB, idx)
			}
			continue
		}
		toWriteAudio[idx] = list
		if segState.PendingAudioTB != nil {
			if v, ok := segState.PendingAudioTB[idx]; ok {
				toWriteAudioTB[idx] = v
			}
			delete(segState.PendingAudioTB, idx)
		}
		delete(segState.PendingAudio, idx)
	}
	for idx, list := range toWriteAudio {
		ss := streams[idx]
		if ss == nil || ss.CachedMediaType != astiav.MediaTypeAudio {
			for _, pkt := range list {
				if pkt != nil {
					pkt.Free()
				}
			}
			continue
		}
		tb := ss.CachedTimeBase
		if v, ok := toWriteAudioTB[idx]; ok {
			tb = v
		}
		num := int64(tb.Num())
		den := int64(tb.Den())
		if num == 0 && den == 0 {
			num = 1
			den = 90000
		}
		if den == 0 {
			den = 1
		}
		tl := getTimelineState(segState, idx)
		for _, pkt := range list {
			if pkt == nil {
				continue
			}
			if segState.SegmentTransitionAudioSwitch {
				valid := isTransitionAudioPacketValid(segState, ss, pkt)
				recordTransitionAudioPacketValidation(segState, idx, valid)
				if !valid {
					segState.SegmentAudioTimingDiscontinuity = true
					pkt.Free()
					continue
				}
			}
			expectedDelta := expectedDeltaForPacket(pkt, ss, num, den)
			origPts := pkt.Pts()
			origDts := pkt.Dts()
			base := origPts
			if base < 0 {
				base = origDts
			}
			units := normalizeTimeline(base, tl, num, den, expectedDelta, true)
			oldUnits := units
			prevOut := int64(0)
			if tl != nil && tl.LastOutDelta > 0 {
				prevOut = oldUnits - tl.LastOutDelta
			}
			if hasSegmentStartPTS(segState) {
				oldPtsSec := float64(oldUnits) * float64(num) / float64(den)
				if oldPtsSec < segState.StartPTS-1e-3 {
					pkt.Free()
					continue
				}
			}
			units = applyAudioAVSync(units, oldUnits, prevOut, tl, segState, num, den, expectedDelta)
			pkt.SetPts(units)
			pkt.SetDts(units)
			ptsSec := float64(units) * float64(num) / float64(den)
			if hasSegmentStartPTS(segState) && ptsSec < segState.StartPTS-1e-3 {
				pkt.Free()
				continue
			}
			if segState.LastPtsUnits == nil {
				segState.LastPtsUnits = make(map[int]int64)
			}
			segState.LastPtsUnits[idx] = units
			if ptsSec > segState.LastPTS {
				segState.LastPTS = ptsSec
			}
			segState.LastAudioSec = ptsSec
			writePacketToMuxer(pkt, ss, segState, sc, false)
			pkt.Free()
		}
	}
	if len(retainedAudio) > 0 {
		segState.PendingAudio = retainedAudio
		segState.PendingAudioTB = retainedAudioTB
		return
	}
	segState.PendingAudio = nil
	segState.PendingAudioTB = nil
}

func flushPendingVideo(segState *hlswriter.SegmentState, streams map[int]*StreamState, sc *config.StreamConfig) {
	if segState == nil || segState.PendingVideo == nil || segState.Ctx == nil {
		return
	}
	type pendingVideoWrite struct {
		packets []*astiav.Packet
		ts      []time.Time
		tb      astiav.Rational
	}
	queuedVideo := make(map[int]pendingVideoWrite)
	for idx, list := range segState.PendingVideo {
		ss := streams[idx]
		if ss == nil || ss.CachedMediaType != astiav.MediaTypeVideo {
			for _, pkt := range list {
				if pkt != nil {
					pkt.Free()
				}
			}
			delete(segState.PendingVideo, idx)
			if segState.PendingVideoTB != nil {
				delete(segState.PendingVideoTB, idx)
			}
			if segState.PendingVideoAt != nil {
				delete(segState.PendingVideoAt, idx)
			}
			if segState.PendingVideoSignature != nil {
				delete(segState.PendingVideoSignature, idx)
			}
			continue
		}
		list = dropCorruptPendingVideo(segState, idx, list)
		if len(list) == 0 {
			delete(segState.PendingVideo, idx)
			if segState.PendingVideoTB != nil {
				delete(segState.PendingVideoTB, idx)
			}
			if segState.PendingVideoAt != nil {
				delete(segState.PendingVideoAt, idx)
			}
			if segState.PendingVideoSignature != nil {
				delete(segState.PendingVideoSignature, idx)
			}
			continue
		}
		needBoundary := segState.SegmentVideoPkts == 0 || segState.SegmentTransitionAudioSwitch || segState.SegmentEndedByAudioSwitch
		if needBoundary {
			list = dropLeadingPendingVideoUntilBoundary(segState, idx, ss, list)
			if len(list) == 0 {
				delete(segState.PendingVideo, idx)
				if segState.PendingVideoTB != nil {
					delete(segState.PendingVideoTB, idx)
				}
				if segState.PendingVideoAt != nil {
					delete(segState.PendingVideoAt, idx)
				}
				if segState.PendingVideoSignature != nil {
					delete(segState.PendingVideoSignature, idx)
				}
				continue
			}
		}
		if segState.SegmentVideoPkts == 0 {
			first := list[0]
			if first == nil || !videoConfigReadyForStart(segState, ss, first) {
				for _, pkt := range list {
					if pkt != nil {
						pkt.Free()
					}
				}
				delete(segState.PendingVideo, idx)
				if segState.PendingVideoTB != nil {
					delete(segState.PendingVideoTB, idx)
				}
				if segState.PendingVideoAt != nil {
					delete(segState.PendingVideoAt, idx)
				}
				if segState.PendingVideoSignature != nil {
					delete(segState.PendingVideoSignature, idx)
				}
				continue
			}
		}
		tb := ss.CachedTimeBase
		if segState.PendingVideoTB != nil {
			if v, ok := segState.PendingVideoTB[idx]; ok {
				tb = v
			}
		}
		queuedVideo[idx] = pendingVideoWrite{
			packets: list,
			ts:      segState.PendingVideoAt[idx],
			tb:      tb,
		}
		delete(segState.PendingVideo, idx)
		if segState.PendingVideoTB != nil {
			delete(segState.PendingVideoTB, idx)
		}
		if segState.PendingVideoAt != nil {
			delete(segState.PendingVideoAt, idx)
		}
		if segState.PendingVideoSignature != nil {
			delete(segState.PendingVideoSignature, idx)
		}
	}
	for idx, pending := range queuedVideo {
		ss := streams[idx]
		if ss == nil || ss.CachedMediaType != astiav.MediaTypeVideo {
			for _, pkt := range pending.packets {
				if pkt != nil {
					pkt.Free()
				}
			}
			continue
		}
		num := int64(pending.tb.Num())
		den := int64(pending.tb.Den())
		if num == 0 && den == 0 {
			num = 1
			den = 90000
		}
		if den == 0 {
			den = 1
		}
		shiftUnits := int64(0)
		if segState.VideoTimeShiftSec != 0 {
			shiftUnits = int64(math.Round(segState.VideoTimeShiftSec * float64(den) / float64(num)))
		}
		tl := getTimelineState(segState, idx)
		tsList := pending.ts
		for _, pkt := range pending.packets {
			if pkt == nil {
				continue
			}
			pktNow := time.Now()
			if len(tsList) > 0 {
				pktNow = tsList[0]
				tsList = tsList[1:]
			}
			expectedDelta := expectedDeltaForPacket(pkt, ss, num, den)
			origPts := pkt.Pts()
			origDts := pkt.Dts()
			if origPts >= 0 {
				origPts += shiftUnits
			}
			if origDts >= 0 {
				origDts += shiftUnits
			}
			base := videoBaseTimestamp(origPts, origDts)
			useWallClockVideoTS := segState.PreferWallclockVideoTS && base < 0
			if useWallClockVideoTS {
				origPts = -1
				origDts = -1
				base = -1
			}
			if useWallClockVideoTS {
				base = synthesizeVideoBaseFromWall(segState, sc, idx, num, den, pktNow, expectedDelta)
			} else {
				if base < 0 {
					base = synthesizeVideoBaseFromWall(segState, sc, idx, num, den, pktNow, expectedDelta)
				} else {
					clearNoTSVideoState(segState, idx)
				}
			}
			units := normalizeTimeline(base, tl, num, den, expectedDelta, false)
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
			pkt.SetDts(dts)
			pkt.SetPts(pts)
			ptsSec := float64(pts) * float64(num) / float64(den)
			if segState.LastPtsUnits == nil {
				segState.LastPtsUnits = make(map[int]int64)
			}
			segState.LastPtsUnits[idx] = pts
			if ptsSec > segState.LastPTS {
				segState.LastPTS = ptsSec
			}
			segState.LastVideoSec = ptsSec
			writePacketToMuxer(pkt, ss, segState, sc, true)
			pkt.Free()
		}
	}
	segState.PendingVideo = nil
	segState.PendingVideoTB = nil
	segState.PendingVideoAt = nil
	segState.PendingVideoSignature = nil
}
