package stream

import (
	"sync"
	"sync/atomic"
	"time"

	"videostream/internal/config"
	"videostream/internal/hls"
	"videostream/internal/rtsp"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
)

const (
	StateRecv         = 0
	StateRunning      = 1
	StateStopping     = 2
	StateReconnecting = 3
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
	// Pending audio codec observed on input, committed only after debounce hold.
	PendingAudioCodecID    astiav.CodecID
	PendingAudioCodecSince time.Time

	InitNALUs     [][]byte
	SentInitNALUs bool
	SeenKeyFrame  bool
	LastPts       int64
	// Cached Annex-B SPS/PPS(/VPS) prefix captured from real packets.
	// Used to make new HLS segments decodable when an IDR comes without in-band params.
	LastVideoParamSetPrefix  []byte
	LastVideoParamSetCodecID astiav.CodecID
	LastVideoParamSetProfile astiav.Profile
	LastVideoParamSetWidth   int
	LastVideoParamSetHeight  int

	TimelineInit bool
	TimeBaseNum  int64
	TimeBaseDen  int64
	LastInPts    int64
	LastOutPts   int64
	LastOutDelta int64
	PtsOffset    int64
}

// StreamRunner manages the overall lifecycle and processing for a single input URL.
type StreamRunner struct {
	IFC              *astiav.FormatContext
	Streams          map[int]*StreamState
	GStream          *gortsplib.ServerStream
	GStreamTranscode *gortsplib.ServerStream
	// PreferredRTSPTransport is the first transport tried on input (tcp/udp).
	PreferredRTSPTransport string
	// ActiveRTSPTransport is the transport selected by the last successful open.
	ActiveRTSPTransport string
	Server              *gortsplib.Server
	SegState            *hls.SegmentState
	Done                chan struct{}
	Finished            chan struct{}
	SC                  *config.StreamConfig
	Handler             *rtsp.ServerHandler
	Handlers            []StreamHandler
	HandlerMu           sync.Mutex

	GStreamMu          sync.Mutex
	GStreamTranscodeMu sync.Mutex

	HLSChan             chan PacketWithGen
	HLSStop             chan struct{}
	HLSWriteMu          sync.Mutex
	State               int32
	Generation          atomic.Int64
	HLSWriterProgressNs atomic.Int64
	LastReconnectReqNs  atomic.Int64
	ReconnectReq        atomic.Int32
	HardReconnectReq    atomic.Int32
	ReconnectReason     string
	ReconnectMu         sync.Mutex
	StreamsMu           sync.RWMutex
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
