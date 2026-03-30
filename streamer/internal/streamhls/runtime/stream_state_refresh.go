package runtime

import (
	"time"

	"github.com/asticode/go-astiav"
)

func resetStreamRuntimeState(s *StreamState) {
	if s == nil {
		return
	}
	s.SeenKeyFrame = false
	s.SentInitNALUs = false
	s.LastPts = -1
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

	oldMedia := s.CachedMediaType
	oldCodec := s.CachedCodecID
	newMedia := cp.MediaType()
	newCodec := cp.CodecID()
	newTB := s.InputStream.TimeBase()

	changed := oldMedia != newMedia || oldCodec != newCodec
	tbChanged := s.CachedTimeBase.Num() != newTB.Num() || s.CachedTimeBase.Den() != newTB.Den()

	s.CachedMediaType = newMedia
	s.CachedCodecID = newCodec
	s.CachedTimeBase = newTB
	s.PendingAudioCodecID = 0
	s.PendingAudioCodecSince = time.Time{}

	if changed || tbChanged {
		resetStreamRuntimeState(s)
	}

	return changed, false, oldMedia, oldCodec, newMedia, newCodec
}
