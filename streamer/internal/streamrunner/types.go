package streamrunner

import (
	"sync"
	"sync/atomic"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/config"
	"videostream/internal/hlswriter"
	rtspserver "videostream/internal/rtsp"
	runnerrtsp "videostream/internal/streamrunner/rtsp"
	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
)

const (
	StateRecv         = 0
	StateRunning      = 1
	StateStopping     = 2
	StateReconnecting = 3

	postReopenUnknownStreamGraceWindow = 2 * time.Second
	postReopenUnknownStreamMissLimit   = 256
)

type StreamState = streamstate.StreamState
type PacketWithGen = streamstate.PacketWithGen

// StreamRunner manages the overall lifecycle and processing for a single input URL.
type StreamRunner struct {
	runtime          runnerRuntimeContainer
	IFC              *astiav.FormatContext
	Streams          map[int]*StreamState
	GStream          *gortsplib.ServerStream
	GStreamTranscode *gortsplib.ServerStream
	// PreferredRTSPTransport is the first transport tried on input (tcp/udp).
	PreferredRTSPTransport string
	// ActiveRTSPTransport is the transport selected by the last successful open.
	ActiveRTSPTransport string
	Server              *gortsplib.Server
	SegState            *hlswriter.SegmentState
	Done                chan struct{}
	Finished            chan struct{}
	SC                  *config.StreamConfig
	ArchiveIndex        *archiveindex.Store
	Handler             *rtspserver.ServerHandler
	Handlers            []StreamHandler
	HandlerMu           sync.Mutex

	GStreamMu          sync.Mutex
	GStreamTranscodeMu sync.Mutex

	HLSChan             chan PacketWithGen
	HLSStop             chan struct{}
	RTSPChan            chan runnerrtsp.PacketWithGen
	RTSPStop            chan struct{}
	WriterStopOnce      sync.Once
	WritersWG           sync.WaitGroup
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

	UnknownStreamMu                  sync.Mutex
	UnknownStreamGraceUntil          time.Time
	UnknownStreamGraceMissCount      map[int]int
	UnknownStreamGraceLogged         map[int]bool
	UnknownStreamIgnoredInputLogged  map[int]bool
	UnknownStreamPostReopenActive    bool
	UnknownStreamLastDiscoveredIndex int

	ProfileMu                     sync.Mutex
	LastInputProfile              inputProfileSnapshot
	LastOutputSignature           string
	PendingInputProfileTransition *inputProfileTransition
}
