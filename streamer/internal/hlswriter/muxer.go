package hlswriter

import (
	"fmt"
	"os"
	"sync"
	"time"
	"videostream/internal/archiveindex"
	"videostream/internal/logging"

	"videostream/internal/config"

	"github.com/asticode/go-astiav"
)

const (
	tmpSuffix                    = ".tmp"
	minSegmentDurationSec        = 1.0
	segmentPtsEpsilon            = 1e-3
	invalidAVReconnectAfterDrops = 1
	invalidAVDropWindow          = 30 * time.Second
	corruptInputReconnectAfter   = 8
	corruptInputWindow           = 15 * time.Second
	corruptInputLogInterval      = 5 * time.Second
	audioSyncSuppressMin         = 30 * time.Second
	audioSyncSuppressMax         = 2 * time.Minute
)

type SegmentLifecyclePhase int

const (
	SegmentPhaseClosed SegmentLifecyclePhase = iota
	SegmentPhasePrimingKeyframe
	SegmentPhasePrimingAudio
	SegmentPhaseWriting
	SegmentPhaseRotating
)

type SegmentHealthState struct {
	StartSegmentFailStreak  int
	LastStartSegmentFail    time.Time
	LastStartSegmentFailLog time.Time

	InvalidAVDropStreak    int
	LastInvalidAVDrop      time.Time
	NeedInputReconnect     bool
	NeedInputReconnectInfo string

	CorruptInputStreak     int
	LastCorruptInputAt     time.Time
	LastCorruptInputLog    time.Time
	LastCorruptInputMedia  astiav.MediaType
	LastCorruptInputStream int

	MuxWriteErrStreak  int
	LastMuxWriteErrLog time.Time
}

type SegmentPublicationState struct {
	CompletedSegments              int64
	LastCompletedAt                time.Time
	LastPublishedCodecSignature    string
	HasLastPublishedCodecSignature bool
}

// runtime state of the current HLS muxer and writer.
type SegmentState struct {
	Ctx                        *astiav.FormatContext
	Pb                         *astiav.IOContext
	File                       *os.File
	TmpPath                    string
	StartPTS                   float64
	HasStartPTS                bool
	FirstPTS                   float64
	LastPTS                    float64
	StreamMap                  map[int]*astiav.Stream
	OutStreamMedia             map[int]astiav.MediaType
	RotationReq                bool
	LastPtsUnits               map[int]int64
	LastMuxerDts               map[int]int64
	LastMuxerPts               map[int]int64
	LivePlaylist               []string
	CurrentHourRel             string
	Resumed                    bool
	PendingDiscontinuity       bool
	MediaSequence              int64
	BaseWallTime               time.Time
	BasePTS                    float64
	CodecOverride              map[int]astiav.CodecID
	ExtraDataOverride          map[int][]byte
	AudioSampleRateOverride    map[int]int
	AudioChannelLayoutOverride map[int]astiav.ChannelLayout
	LastWallTime               time.Time
	Timeline                   map[int]*TimelineState
	LastParamHash              map[int]uint64
	DiscontinuityResetDone     bool
	WaitingForKeyframe         bool
	WaitingKeyframeSince       time.Time
	WaitingForAudioSync        bool
	WaitingAudioSince          time.Time
	AudioSyncSuppressedUntil   time.Time
	LifecyclePhase             SegmentLifecyclePhase
	PendingKeyPTS              float64
	VideoTimeShiftSec          float64
	LastVideoSec               float64
	LastAudioSec               float64
	AVSyncOffsetSec            float64
	AVSyncReady                bool
	PendingAudio               map[int][]*astiav.Packet
	PendingAudioTB             map[int]astiav.Rational
	PendingVideo               map[int][]*astiav.Packet
	PendingVideoTB             map[int]astiav.Rational
	PendingVideoAt             map[int][]time.Time
	PendingVideoSignature      map[int][]string
	VideoConfigWaitSince       time.Time
	StartupWaitSince           time.Time
	LastStartupWarn            time.Time
	AudioPacketSeenAt          map[int]time.Time
	NoTSVideoLastWall          map[int]time.Time
	NoTSVideoLastBase          map[int]int64
	NoTSVideoLastLog           map[int]time.Time
	PreferWallclockVideoTS     bool

	// Audio codec-switch transition tracking.
	LastAudioCodecSwitchAt              time.Time
	LastAudioCodecSwitchStream          int
	LastAudioCodecSwitchFrom            astiav.CodecID
	LastAudioCodecSwitchTo              astiav.CodecID
	PendingAudioSwitchTransition        bool
	PendingAudioSwitchRollback          bool
	SegmentTransitionAudioSwitch        bool
	SegmentTransitionRollback           bool
	SegmentEndedByAudioSwitch           bool
	SegmentAudioTimingDiscontinuity     bool
	SegmentAudioValidPackets            map[int]int64
	SegmentAudioInvalidPackets          map[int]int64
	AudioTransitionBaseAudioSignature   string
	AudioTransitionBaseVideoSignature   string
	AudioTransitionTargetAudioSignature string
	AudioTransitionTargetVideoSignature string

	LastWriteTime                   time.Time
	BytesWritten                    int64
	SegmentStartTime                time.Time
	ArchiveGapPending               bool
	SegmentVideoPkts                int64
	SegmentAudioPkts                int64
	SegmentFirstVideo               float64
	SegmentLastVideo                float64
	SegmentFirstAudio               float64
	SegmentLastAudio                float64
	SegmentFirstVideoWritten        bool
	SegmentFirstVideoHasParamSets   bool
	SegmentFirstVideoIsKey          bool
	SegmentStartCodecSignature      string
	SegmentStartSignatureChanged    bool
	SegmentActiveVideoFormatChanged bool
	SegmentVideoTSCorrections       int64
	SegmentAudioTSCorrections       int64
	SegmentWriteFailed              bool
	SegmentWriteFailReason          string

	SegmentHealthState
	SegmentPublicationState
	ArchiveIndex   *archiveindex.Store
	DurabilitySync DurabilitySink
}

type TimelineState struct {
	Init           bool
	TimeBaseNum    int64
	TimeBaseDen    int64
	LastInPts      int64
	LastOutPts     int64
	LastOutDelta   int64
	PtsOffset      int64
	DiscActive     bool
	DiscClearCount int
}

var (
	tmpLastLog   = make(map[string]time.Time)
	tmpLastLogMu sync.Mutex
)

func markInvalidAVSegment(state *SegmentState, reason string) {
	if state == nil {
		return
	}
	now := time.Now()
	if state.LastInvalidAVDrop.IsZero() || now.Sub(state.LastInvalidAVDrop) > invalidAVDropWindow {
		state.InvalidAVDropStreak = 0
	}
	state.LastInvalidAVDrop = now
	state.InvalidAVDropStreak++
	if state.InvalidAVDropStreak >= invalidAVReconnectAfterDrops {
		state.NeedInputReconnect = true
		state.NeedInputReconnectInfo = reason
	}
}

func clearInvalidAVSegmentState(state *SegmentState) {
	if state == nil {
		return
	}
	state.InvalidAVDropStreak = 0
	state.LastInvalidAVDrop = time.Time{}
	state.NeedInputReconnect = false
	state.NeedInputReconnectInfo = ""
}

func MarkCorruptInputPacket(state *SegmentState, sc *config.StreamConfig, media astiav.MediaType, streamIdx int) {
	if state == nil {
		return
	}
	now := time.Now()
	if state.LastCorruptInputAt.IsZero() || now.Sub(state.LastCorruptInputAt) > corruptInputWindow {
		state.CorruptInputStreak = 0
	}
	state.CorruptInputStreak++
	state.LastCorruptInputAt = now
	state.LastCorruptInputMedia = media
	state.LastCorruptInputStream = streamIdx

	shouldLog := state.LastCorruptInputLog.IsZero() ||
		now.Sub(state.LastCorruptInputLog) >= corruptInputLogInterval ||
		state.CorruptInputStreak <= 2 ||
		state.CorruptInputStreak == corruptInputReconnectAfter
	if shouldLog {
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf(
			"HLS corrupt input packet detected (uid:%s idx:%d media:%v streak=%d/%d window=%s)",
			uid,
			streamIdx,
			media,
			state.CorruptInputStreak,
			corruptInputReconnectAfter,
			corruptInputWindow,
		)
		state.LastCorruptInputLog = now
	}
	if state.CorruptInputStreak >= corruptInputReconnectAfter && !state.NeedInputReconnect {
		state.NeedInputReconnect = true
		state.NeedInputReconnectInfo = fmt.Sprintf(
			"repeated corrupt input packets: %d within %s (idx:%d media:%v)",
			state.CorruptInputStreak,
			corruptInputWindow,
			streamIdx,
			media,
		)
	}
}

func clearCorruptInputPacketState(state *SegmentState) {
	if state == nil {
		return
	}
	state.CorruptInputStreak = 0
	state.LastCorruptInputAt = time.Time{}
	state.LastCorruptInputLog = time.Time{}
	state.LastCorruptInputMedia = 0
	state.LastCorruptInputStream = 0
}
