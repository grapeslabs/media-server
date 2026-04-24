package streamstate

import (
	"time"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
)

// StreamState holds the runtime state and encoders for an individual media stream.
type StreamState struct {
	InputStream            *astiav.Stream
	BSFCtx                 *astiav.BitStreamFilterContext
	BSFPkt                 *astiav.Packet
	RTPEncoder             interface{}
	ClockRate              int64
	DescMedia              *description.Media
	TranscodeRTPEncoder    interface{}
	TranscodeClockRate     int64
	TranscodeDescMedia     *description.Media
	TranscodeCodecID       astiav.CodecID
	TranscodeExtraData     []byte
	TranscodeSampleRate    int
	TranscodeChannelLayout astiav.ChannelLayout
	UseTranscode           bool
	NALULengthSize         int

	CachedMediaType astiav.MediaType
	CachedCodecID   astiav.CodecID
	CachedTimeBase  astiav.Rational
	// FrameRateSanitized marks startup metadata that had to be coerced into a
	// synthetic fps because the demuxer exposed an unusable value.
	FrameRateSanitized bool
	// Pending audio codec observed on input, committed only after debounce hold.
	PendingAudioCodecID    astiav.CodecID
	PendingAudioCodecSince time.Time
	// Last committed audio codec switch pair/time to harden reverse flip-flops.
	LastAudioCodecSwitchAt   time.Time
	LastAudioCodecSwitchFrom astiav.CodecID
	LastAudioCodecSwitchTo   astiav.CodecID

	InitNALUs         [][]byte
	SentInitNALUs     bool
	SeenKeyFrame      bool
	IngestReadiness   IngestReadiness
	LastPts           int64
	LastRTSPRtpTs     int64
	HasLastRTSPRtpTs  bool
	LastRTSPPlayEpoch uint64
	// Pending video access unit assembled from multiple packets sharing one input timestamp.
	PendingVideoAUReady    bool
	PendingVideoAUPTS      int64
	PendingVideoAUDTS      int64
	PendingVideoAUBaseTS   int64
	PendingVideoAUDuration int64
	PendingVideoAUFlags    astiav.PacketFlags
	PendingVideoAUData     []byte
	// Cached Annex-B SPS/PPS(/VPS) prefix captured from real packets.
	// Used to make new HLS segments decodable when an IDR comes without in-band params.
	LastVideoParamSetPrefix  []byte
	LastVideoParamSetCodecID astiav.CodecID
	LastVideoParamSetProfile astiav.Profile
	LastVideoParamSetWidth   int
	LastVideoParamSetHeight  int
	RequiredVideoParamSets   VideoParamSetMask
	ObservedVideoParamSets   VideoParamSetMask

	TimelineInit bool
	TimeBaseNum  int64
	TimeBaseDen  int64
	LastInPts    int64
	LastOutPts   int64
	LastOutDelta int64
	PtsOffset    int64
}

type PacketWithGen struct {
	Pkt *astiav.Packet
	Gen int64
	S   *StreamState
}

// EffectiveCodecID returns the codec ID, considering transcode settings.
func (s *StreamState) EffectiveCodecID() astiav.CodecID {
	if s == nil {
		return 0
	}
	if s.UseTranscode && s.TranscodeCodecID != 0 {
		return s.TranscodeCodecID
	}
	return s.CachedCodecID
}

// Close releases all CGO and internal resources for a StreamState.
func (s *StreamState) Close() {
	if s == nil {
		return
	}

	if s.BSFCtx != nil {
		s.BSFCtx.Free()
		s.BSFCtx = nil
	}
	if s.BSFPkt != nil {
		s.BSFPkt.Unref()
		s.BSFPkt.Free()
		s.BSFPkt = nil
	}

	if s.RTPEncoder != nil {
		switch e := s.RTPEncoder.(type) {
		case interface{ Close() error }:
			_ = e.Close()
		case interface{ Free() }:
			e.Free()
		}
		s.RTPEncoder = nil
	}
	if s.TranscodeRTPEncoder != nil {
		switch e := s.TranscodeRTPEncoder.(type) {
		case interface{ Close() error }:
			_ = e.Close()
		case interface{ Free() }:
			e.Free()
		}
		s.TranscodeRTPEncoder = nil
	}

	s.TranscodeExtraData = nil
	s.PendingVideoAUData = nil
	s.PendingVideoAUReady = false
	s.InputStream = nil
}
