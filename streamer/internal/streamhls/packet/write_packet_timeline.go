package packet

import (
	"math"

	"videostream/internal/hlswriter"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
)

func hasSegmentStartPTS(segState *hlswriter.SegmentState) bool {
	if segState == nil {
		return false
	}
	return segState.HasStartPTS || segState.StartPTS != 0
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

func detectTimingDiscontinuity(tl *hlswriter.TimelineState, base int64, expectedDelta int64, num, den int64, isAudio bool) (bool, int64, int64) {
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

func getTimelineState(segState *hlswriter.SegmentState, idx int) *hlswriter.TimelineState {
	if segState == nil {
		return nil
	}
	if segState.Timeline == nil {
		segState.Timeline = make(map[int]*hlswriter.TimelineState)
	}
	if ts := segState.Timeline[idx]; ts != nil {
		return ts
	}
	ts := &hlswriter.TimelineState{}
	segState.Timeline[idx] = ts
	return ts
}

func expectedDeltaForPacket(pkt *astiav.Packet, s *StreamState, num, den int64) int64 {
	if pkt == nil || s == nil {
		return 0
	}
	if s.CachedMediaType == astiav.MediaTypeAudio {
		if frameDelta := expectedAudioFrameDeltaForPacket(pkt, s, num, den); frameDelta > 0 {
			return frameDelta
		}
		if d := pkt.Duration(); d > 0 {
			return sanitizeExpectedDeltaUnits(d, s.CachedMediaType, num, den)
		}
		return 0
	}
	if s.CachedMediaType != astiav.MediaTypeVideo {
		if d := pkt.Duration(); d > 0 {
			return sanitizeExpectedDeltaUnits(d, s.CachedMediaType, num, den)
		}
		return 0
	}

	durationDelta := int64(0)
	if d := pkt.Duration(); d > 0 {
		durationDelta = sanitizeExpectedDeltaUnits(d, s.CachedMediaType, num, den)
	}

	frameDelta := int64(0)
	if s.InputStream != nil && num != 0 && den != 0 {
		fr := s.InputStream.AvgFrameRate()
		if fr.Num() == 0 || fr.Den() == 0 {
			fr = s.InputStream.RFrameRate()
		}
		fps := float64(fr.Num()) / float64(fr.Den())
		if fps > 0 && fps <= 240 && !math.IsNaN(fps) && !math.IsInf(fps, 0) {
			unitsPerSec := float64(den) / float64(num)
			step := unitsPerSec / fps
			if step > 0 && !math.IsNaN(step) && !math.IsInf(step, 0) {
				frameDelta = sanitizeExpectedDeltaUnits(int64(math.Round(step)), s.CachedMediaType, num, den)
			}
		}
	}

	// Prefer frame-rate-derived step when packet duration is clearly out-of-band.
	if frameDelta > 0 && durationDelta > 0 {
		if durationDelta*2 < frameDelta || durationDelta > frameDelta*2 {
			return frameDelta
		}
		return durationDelta
	}
	if frameDelta > 0 {
		return frameDelta
	}
	if durationDelta > 0 {
		return durationDelta
	}
	return 0
}

func expectedAudioFrameDeltaForPacket(pkt *astiav.Packet, s *StreamState, num, den int64) int64 {
	if pkt == nil || s == nil || s.InputStream == nil {
		return 0
	}
	cp := s.InputStream.CodecParameters()
	if cp == nil {
		return 0
	}
	codecID := s.EffectiveCodecID()
	if codecID == 0 {
		codecID = cp.CodecID()
	}
	sr := int64(cp.SampleRate())
	if codecID == astiav.CodecIDAac {
		if psr, _, ok := utils.ParseADTSHeader(pkt.Data()); ok {
			sr = int64(psr)
		}
	}
	if sr <= 0 && codecID == astiav.CodecIDOpus {
		sr = 48000
	}
	if sr <= 0 {
		return 0
	}
	samples := int64(audioSamplesPerFrame(codecID))
	if samples <= 0 || num == 0 || den == 0 {
		return 0
	}
	unitsPerSec := float64(den) / float64(num)
	step := unitsPerSec * float64(samples) / float64(sr)
	if step <= 0 || math.IsNaN(step) || math.IsInf(step, 0) {
		return 0
	}
	return sanitizeExpectedDeltaUnits(int64(math.Round(step)), s.CachedMediaType, num, den)
}

func applyAudioAVSync(units int64, oldUnits int64, prevOut int64, tl *hlswriter.TimelineState, segState *hlswriter.SegmentState, num, den int64, expectedDelta int64) int64 {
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
	if hasSegmentStartPTS(segState) && segState.LastAudioSec < segState.StartPTS-1e-3 && segState.LastVideoSec > 0 {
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
		if hasSegmentStartPTS(segState) && math.Abs(segState.LastVideoSec-segState.StartPTS) <= 1e-3 {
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
			minDelta := step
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

func normalizeTimeline(base int64, tl *hlswriter.TimelineState, num, den int64, expectedDelta int64, isAudio bool) int64 {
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
		forwardLimit := timingGapLimit(num, den, expectedDelta, isAudio)
		if forwardLimit < step*3 {
			forwardLimit = step * 3
		}
		if orig > out && orig-prevOutNew <= forwardLimit {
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

	forwardLimit := timingGapLimit(num, den, expectedDelta, isAudio)
	if forwardLimit < step*3 {
		forwardLimit = step * 3
	}

	if orig < prevIn || orig-prevIn > forwardLimit {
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
