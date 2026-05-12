package packet

import (
	"time"

	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

const (
	stablePendingTransitionAudioRunThreshold = 3
	stablePendingTransitionAudioMinDuration  = 500 * time.Millisecond
	audioCodecSwitchRollbackWindow           = 3 * time.Second
	audioCodecSwitchRollbackDetectWindow     = 30 * time.Second
	audioCodecFlapSuppressWindow             = 45 * time.Second
)

// MarkAudioCodecSwitchTransition tracks audio codec switches for transition-aware
// HLS segment handling.
func MarkAudioCodecSwitchTransition(segState *hlswriter.SegmentState, streamIdx int, fromCodec, toCodec astiav.CodecID, nowOpt ...time.Time) bool {
	return markAudioCodecSwitchTransition(segState, streamIdx, fromCodec, toCodec, nowOpt...)
}

// markAudioCodecSwitchTransition tracks audio codec switches for transition-aware
// HLS segment handling.
func markAudioCodecSwitchTransition(segState *hlswriter.SegmentState, streamIdx int, fromCodec, toCodec astiav.CodecID, nowOpt ...time.Time) bool {
	if segState == nil || streamIdx < 0 || fromCodec == 0 || toCodec == 0 || fromCodec == toCodec {
		return false
	}

	now := time.Now()
	if len(nowOpt) > 0 && !nowOpt[0].IsZero() {
		now = nowOpt[0]
	}

	rollback := segState.LastAudioCodecSwitchStream == streamIdx &&
		segState.LastAudioCodecSwitchFrom == toCodec &&
		segState.LastAudioCodecSwitchTo == fromCodec &&
		!segState.LastAudioCodecSwitchAt.IsZero() &&
		now.Sub(segState.LastAudioCodecSwitchAt) <= audioCodecSwitchRollbackDetectWindow

	browserAudioTransition := isHLSSyncableAudioCodec(toCodec)
	segState.AudioTransitionTargetAudioSignature = ""
	segState.AudioTransitionTargetVideoSignature = ""
	if browserAudioTransition && segState.LastPublishedCodecSignature != "" {
		segState.AudioTransitionBaseAudioSignature, segState.AudioTransitionBaseVideoSignature = hlswriter.SplitCodecSignature(segState.LastPublishedCodecSignature)
	} else {
		segState.AudioTransitionBaseAudioSignature = ""
		segState.AudioTransitionBaseVideoSignature = ""
	}

	segState.PendingAudioSwitchTransition = browserAudioTransition
	segState.PendingAudioSwitchRollback = browserAudioTransition && rollback
	if browserAudioTransition && rollback {
		segState.AudioCodecFlapSuppressUntil = now.Add(audioCodecFlapSuppressWindow)
	}
	segState.LastAudioCodecSwitchAt = now
	segState.LastAudioCodecSwitchStream = streamIdx
	segState.LastAudioCodecSwitchFrom = fromCodec
	segState.LastAudioCodecSwitchTo = toCodec
	return rollback
}

func firstStablePendingTransitionAudioIndex(segState *hlswriter.SegmentState, s *StreamState, list []*astiav.Packet) (int, bool) {
	if segState == nil || s == nil || len(list) == 0 {
		return 0, false
	}

	tb := s.CachedTimeBase
	if s.InputStream != nil && segState.PendingAudioTB != nil {
		if v, ok := segState.PendingAudioTB[s.InputStream.Index()]; ok {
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

	run := 0
	start := 0
	runDuration := time.Duration(0)
	for i, pkt := range list {
		if pkt == nil || !isTransitionAudioPacketValid(segState, s, pkt) {
			run = 0
			runDuration = 0
			continue
		}
		if run == 0 {
			start = i
		}
		run++
		units := pkt.Duration()
		if units <= 0 {
			units = expectedDeltaForPacket(pkt, s, num, den)
		}
		if units > 0 {
			runDuration += time.Duration(float64(units) * float64(num) / float64(den) * float64(time.Second))
		}
		if run >= stablePendingTransitionAudioRunThreshold && runDuration >= stablePendingTransitionAudioMinDuration {
			return start, true
		}
	}

	return 0, false
}

func lastPendingTransitionAudioRunIndex(segState *hlswriter.SegmentState, s *StreamState, list []*astiav.Packet, requireMinDuration bool) (int, bool) {
	if segState == nil || s == nil || len(list) == 0 {
		return 0, false
	}

	tb := s.CachedTimeBase
	if s.InputStream != nil && segState.PendingAudioTB != nil {
		if v, ok := segState.PendingAudioTB[s.InputStream.Index()]; ok {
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

	run := 0
	start := 0
	runDuration := time.Duration(0)
	lastStart := -1
	for i, pkt := range list {
		if pkt == nil || !isTransitionAudioPacketValid(segState, s, pkt) {
			run = 0
			runDuration = 0
			continue
		}
		if run == 0 {
			start = i
			runDuration = 0
		}
		run++
		units := pkt.Duration()
		if units <= 0 {
			units = expectedDeltaForPacket(pkt, s, num, den)
		}
		if units > 0 {
			runDuration += time.Duration(float64(units) * float64(num) / float64(den) * float64(time.Second))
		}
		if run >= stablePendingTransitionAudioRunThreshold && (!requireMinDuration || runDuration >= stablePendingTransitionAudioMinDuration) {
			lastStart = start
		}
	}

	if lastStart < 0 {
		return 0, false
	}
	return lastStart, true
}

func lastStablePendingTransitionAudioIndex(segState *hlswriter.SegmentState, s *StreamState, list []*astiav.Packet) (int, bool) {
	return lastPendingTransitionAudioRunIndex(segState, s, list, true)
}

func preparePendingTransitionAudioForStart(segState *hlswriter.SegmentState, streams map[int]*StreamState) bool {
	if segState == nil || !segState.PendingAudioSwitchTransition {
		return true
	}
	if segState.PendingAudio == nil {
		return false
	}

	checkedMuxableAudio := false
	for idx, list := range segState.PendingAudio {
		ss := streams[idx]
		if ss == nil || ss.CachedMediaType != astiav.MediaTypeAudio {
			continue
		}
		targetCodec := resolveTargetCodecForAudio(segState, ss)
		if !isHLSSyncableAudioCodec(targetCodec) {
			continue
		}

		checkedMuxableAudio = true
		stableStart, ok := firstStablePendingTransitionAudioIndex(segState, ss, list)
		if !ok {
			return false
		}
		if stableStart <= 0 {
			continue
		}
		for _, pkt := range list[:stableStart] {
			if pkt == nil {
				continue
			}
			pkt.Unref()
			pkt.Free()
		}
		segState.PendingAudio[idx] = list[stableStart:]
	}

	if !checkedMuxableAudio {
		return true
	}
	return true
}
