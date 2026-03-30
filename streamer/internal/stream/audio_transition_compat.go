package stream

import (
	"time"

	"videostream/internal/hls"

	"github.com/asticode/go-astiav"
)

const (
	stablePendingTransitionAudioRunThreshold = 3
	stablePendingTransitionAudioMinDuration  = 500 * time.Millisecond
	audioCodecSwitchRollbackWindow           = 3 * time.Second
)

// markAudioCodecSwitchTransition tracks audio codec switches for transition-aware
// HLS segment handling.
func markAudioCodecSwitchTransition(segState *hls.SegmentState, streamIdx int, fromCodec, toCodec astiav.CodecID, nowOpt ...time.Time) bool {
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
		now.Sub(segState.LastAudioCodecSwitchAt) <= audioCodecSwitchRollbackWindow

	segState.AudioTransitionTargetAudioSignature = ""
	segState.AudioTransitionTargetVideoSignature = ""
	if segState.LastPublishedCodecSignature != "" {
		segState.AudioTransitionBaseAudioSignature, segState.AudioTransitionBaseVideoSignature = hls.SplitCodecSignature(segState.LastPublishedCodecSignature)
	} else {
		segState.AudioTransitionBaseAudioSignature = ""
		segState.AudioTransitionBaseVideoSignature = ""
	}

	segState.PendingAudioSwitchTransition = true
	segState.PendingAudioSwitchRollback = rollback
	segState.LastAudioCodecSwitchAt = now
	segState.LastAudioCodecSwitchStream = streamIdx
	segState.LastAudioCodecSwitchFrom = fromCodec
	segState.LastAudioCodecSwitchTo = toCodec
	return rollback
}

// applyAudioPacketConfig updates per-stream audio overrides from current stream
// metadata and returns whether anything changed.
// The variadic form keeps compatibility with older call-sites/tests.
func applyAudioPacketConfig(args ...any) (bool, bool) {
	var segState *hls.SegmentState
	var s *StreamState
	var idx = -1
	var sampleRate int
	var channels int
	var layout astiav.ChannelLayout

	for _, a := range args {
		switch v := a.(type) {
		case *hls.SegmentState:
			if segState == nil {
				segState = v
			}
		case *StreamState:
			if s == nil {
				s = v
			}
		case int:
			if idx < 0 {
				idx = v
			} else if sampleRate == 0 {
				sampleRate = v
			} else if channels == 0 {
				channels = v
			}
		case astiav.ChannelLayout:
			layout = v
		}
	}

	if segState == nil {
		return false, false
	}

	if s != nil {
		if idx < 0 && s.InputStream != nil {
			idx = s.InputStream.Index()
		}
		if sampleRate <= 0 {
			if s.TranscodeSampleRate > 0 {
				sampleRate = s.TranscodeSampleRate
			} else if s.InputStream != nil && s.InputStream.CodecParameters() != nil {
				sampleRate = s.InputStream.CodecParameters().SampleRate()
			}
		}
		if layout.Channels() <= 0 {
			if s.TranscodeChannelLayout.Channels() > 0 {
				layout = s.TranscodeChannelLayout
			}
		}
		if channels <= 0 && layout.Channels() > 0 {
			channels = int(layout.Channels())
		}
	}

	if idx < 0 {
		idx = 0
	}
	if channels > 0 && layout.Channels() <= 0 {
		layout = channelLayoutFromCountCompat(channels)
	}

	changed := false

	if sampleRate > 0 {
		if segState.AudioSampleRateOverride == nil {
			segState.AudioSampleRateOverride = make(map[int]int)
		}
		if cur, ok := segState.AudioSampleRateOverride[idx]; !ok || cur != sampleRate {
			segState.AudioSampleRateOverride[idx] = sampleRate
			changed = true
		}
	}

	if layout.Channels() > 0 {
		if segState.AudioChannelLayoutOverride == nil {
			segState.AudioChannelLayoutOverride = make(map[int]astiav.ChannelLayout)
		}
		if cur, ok := segState.AudioChannelLayoutOverride[idx]; !ok || cur.Channels() != layout.Channels() {
			segState.AudioChannelLayoutOverride[idx] = layout
			changed = true
		}
	}

	return changed, true
}

// hasStablePendingTransitionAudio returns true when pending transition audio is
// considered stable (enough valid packets and no invalid packet burst).
// Variadic signature keeps compatibility with older test call-shapes.
func hasStablePendingTransitionAudio(args ...any) (bool, int) {
	stable, run, _, _ := stablePendingTransitionAudioRun(args...)
	return stable, run
}

// stablePendingTransitionAudioRun returns the current confidence run-length for
// pending transition audio stability.
func stablePendingTransitionAudioRun(args ...any) (bool, int, int64, int64) {
	var segState *hls.SegmentState
	var idx = -1
	boolSeq := make([]bool, 0, len(args))

	for _, a := range args {
		switch v := a.(type) {
		case *hls.SegmentState:
			if segState == nil {
				segState = v
			}
		case int:
			if idx < 0 {
				idx = v
			}
		case int64:
			if idx < 0 {
				idx = int(v)
			}
		case bool:
			boolSeq = append(boolSeq, v)
		case []bool:
			boolSeq = append(boolSeq, v...)
		}
	}

	if segState != nil {
		var valid, invalid int64
		if idx >= 0 {
			if segState.SegmentAudioValidPackets != nil {
				valid = segState.SegmentAudioValidPackets[idx]
			}
			if segState.SegmentAudioInvalidPackets != nil {
				invalid = segState.SegmentAudioInvalidPackets[idx]
			}
		} else {
			for _, v := range segState.SegmentAudioValidPackets {
				valid += v
			}
			for _, v := range segState.SegmentAudioInvalidPackets {
				invalid += v
			}
		}
		if invalid > 0 {
			return false, 0, valid, invalid
		}
		if valid < 0 {
			return false, 0, 0, 0
		}
		run := int(valid)
		return run >= stablePendingTransitionAudioRunThreshold, run, valid, invalid
	}

	if len(boolSeq) == 0 {
		return false, 0, 0, 0
	}
	maxRun := 0
	run := 0
	for _, ok := range boolSeq {
		if ok {
			run++
			if run > maxRun {
				maxRun = run
			}
			continue
		}
		run = 0
	}
	return maxRun >= stablePendingTransitionAudioRunThreshold, maxRun, int64(maxRun), 0
}

func firstStablePendingTransitionAudioIndex(segState *hls.SegmentState, s *StreamState, list []*astiav.Packet) (int, bool) {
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

func preparePendingTransitionAudioForStart(segState *hls.SegmentState, streams map[int]*StreamState) bool {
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

func channelLayoutFromCountCompat(ch int) astiav.ChannelLayout {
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
