package runtime

import (
	"time"

	"github.com/asticode/go-astiav"
)

const (
	audioCodecSwitchConfirmHold  = 500 * time.Millisecond
	audioCodecSwitchRollbackHold = 30 * time.Second
)

func resetStreamRuntimeState(s *StreamState) {
	if s == nil {
		return
	}
	s.SetIngestNotReady("codec_or_timebase_change")
	s.SeenKeyFrame = false
	s.SentInitNALUs = false
	s.LastPts = -1
	s.LastRTSPRtpTs = 0
	s.HasLastRTSPRtpTs = false
	s.LastRTSPPlayEpoch = 0
	s.PendingVideoAUReady = false
	s.PendingVideoAUPTS = 0
	s.PendingVideoAUDTS = 0
	s.PendingVideoAUBaseTS = 0
	s.PendingVideoAUDuration = 0
	s.PendingVideoAUFlags = 0
	s.PendingVideoAUData = nil
	s.TimelineInit = false
	s.TimeBaseNum = 0
	s.TimeBaseDen = 0
	s.LastInPts = 0
	s.LastOutPts = 0
	s.LastOutDelta = 0
	s.PtsOffset = 0
	s.InitNALUs = nil
	s.NALULengthSize = 0
	s.LastVideoParamSetPrefix = nil
	s.LastVideoParamSetCodecID = 0
	s.LastVideoParamSetProfile = astiav.ProfileUnknown
	s.LastVideoParamSetWidth = 0
	s.LastVideoParamSetHeight = 0
	s.ResetVideoParamSetState(s.EffectiveCodecID())
}

// ResetStreamRuntimeState exposes the internal runtime reset for callers in
// sibling packages (packet pipeline/tests).
func ResetStreamRuntimeState(s *StreamState) {
	resetStreamRuntimeState(s)
}

// RefreshStreamStateFromInput updates cached stream metadata and reports changes.
func RefreshStreamStateFromInput(s *StreamState, nowOpt ...time.Time) (bool, bool, astiav.MediaType, astiav.CodecID, astiav.MediaType, astiav.CodecID) {
	if s == nil || s.InputStream == nil {
		return false, false, 0, 0, 0, 0
	}
	cp := s.InputStream.CodecParameters()
	if cp == nil {
		return false, false, 0, 0, 0, 0
	}
	now := time.Now()
	if len(nowOpt) > 0 && !nowOpt[0].IsZero() {
		now = nowOpt[0]
	}

	oldMedia := s.CachedMediaType
	oldCodec := s.CachedCodecID
	oldTB := s.CachedTimeBase
	newMedia := cp.MediaType()
	newCodec := cp.CodecID()
	newTB := s.InputStream.TimeBase()

	if oldMedia == astiav.MediaTypeAudio &&
		newMedia == astiav.MediaTypeAudio &&
		oldCodec != 0 &&
		newCodec != 0 &&
		oldCodec != newCodec {
		// In passthrough HLS mode with video present, rapid AAC<->MPEG-audio
		// metadata flips destabilize browser playback path. Keep the previously
		// committed codec and report pending switch instead of committing it.
		if !s.UseTranscode {
			oldIsAAC := oldCodec == astiav.CodecIDAac
			newIsMPEGAudio := newCodec == astiav.CodecIDMp2 || newCodec == astiav.CodecIDMp3
			if oldIsAAC && newIsMPEGAudio {
				if s.PendingAudioCodecID != newCodec {
					s.PendingAudioCodecID = newCodec
					s.PendingAudioCodecSince = now
				}
				return false, true, oldMedia, oldCodec, newMedia, newCodec
			}
		}

		minHold := audioCodecSwitchConfirmHold
		if !s.LastAudioCodecSwitchAt.IsZero() &&
			now.Sub(s.LastAudioCodecSwitchAt) <= audioCodecSwitchRollbackHold &&
			s.LastAudioCodecSwitchFrom == newCodec &&
			s.LastAudioCodecSwitchTo == oldCodec {
			minHold = audioCodecSwitchRollbackHold
		}

		if s.PendingAudioCodecID != newCodec {
			s.PendingAudioCodecID = newCodec
			s.PendingAudioCodecSince = now
			return false, true, oldMedia, oldCodec, newMedia, newCodec
		}
		if s.PendingAudioCodecSince.IsZero() {
			s.PendingAudioCodecSince = now
			return false, true, oldMedia, oldCodec, newMedia, newCodec
		}
		if now.Sub(s.PendingAudioCodecSince) < minHold {
			return false, true, oldMedia, oldCodec, newMedia, newCodec
		}

		s.PendingAudioCodecID = 0
		s.PendingAudioCodecSince = time.Time{}
		s.LastAudioCodecSwitchAt = now
		s.LastAudioCodecSwitchFrom = oldCodec
		s.LastAudioCodecSwitchTo = newCodec
	} else if s.PendingAudioCodecID != 0 {
		// Observed codec returned to steady state before debounce hold elapsed.
		s.PendingAudioCodecID = 0
		s.PendingAudioCodecSince = time.Time{}
	}

	s.CachedMediaType = newMedia
	s.CachedCodecID = newCodec
	s.CachedTimeBase = newTB

	changed := oldMedia != newMedia || oldCodec != newCodec
	tbChanged := oldTB.Num() != newTB.Num() || oldTB.Den() != newTB.Den()

	if changed || tbChanged {
		resetStreamRuntimeState(s)
	}

	return changed, false, oldMedia, oldCodec, newMedia, newCodec
}
