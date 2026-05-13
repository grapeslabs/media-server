package streamrunner

import (
	"testing"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

type testDurabilitySink struct{}

func (s *testDurabilitySink) Enqueue(path string) {}

func (s *testDurabilitySink) StopAndFlush() {}

func seedReconnectSegmentState(t *testing.T) (*StreamRunner, int64) {
	t.Helper()

	segState, sc := newCleanupTestSegment(t)
	if _, err := segState.File.Write([]byte{0x47, 0x40, 0x00, 0x10}); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	segState.BytesWritten = 188
	segState.LastPTS = segState.StartPTS + 2
	segState.SegmentVideoPkts = 1
	segState.SegmentFirstVideo = segState.StartPTS
	segState.SegmentLastVideo = segState.LastPTS
	segState.SegmentFirstVideoWritten = true
	segState.SegmentFirstVideoIsKey = true
	segState.SegmentFirstVideoHasParamSets = true
	segState.SegmentStartTime = time.Now().Add(-2 * time.Second)
	segState.PendingDiscontinuity = false
	segState.BaseWallTime = time.Now().Add(-time.Minute)
	segState.BasePTS = 42.5
	segState.CodecOverride = map[int]astiav.CodecID{1: astiav.CodecIDAac}
	segState.ExtraDataOverride = map[int][]byte{1: {0x12, 0x10}}
	segState.LastPtsUnits = map[int]int64{1: 100}
	segState.LastMuxerDts = map[int]int64{1: 90}
	segState.LastMuxerPts = map[int]int64{1: 95}
	segState.LastGlobalMuxerDts = map[int]int64{1: 190}
	segState.LastGlobalMuxerPts = map[int]int64{1: 195}
	segState.LastParamHash = map[int]uint64{1: 123}
	segState.DiscontinuityResetDone = true
	segState.LastVideoSec = 10
	segState.LastAudioSec = 9
	segState.AVSyncOffsetSec = 0.4
	segState.AVSyncReady = true
	segState.WaitingForAudioSync = true
	segState.WaitingAudioSince = time.Now()
	segState.WaitingForKeyframe = true
	segState.WaitingKeyframeSince = time.Now()
	segState.PendingKeyPTS = 44
	segState.VideoTimeShiftSec = 0.8
	segState.PendingAudio = map[int][]*astiav.Packet{
		1: {newCleanupTestPacket(t, []byte{0x01})},
	}
	segState.PendingAudioTB = map[int]astiav.Rational{
		1: astiav.NewRational(1, 90000),
	}
	segState.PendingVideo = map[int][]*astiav.Packet{
		1: {newCleanupTestPacket(t, []byte{0x02})},
	}
	segState.PendingVideoTB = map[int]astiav.Rational{
		1: astiav.NewRational(1, 90000),
	}
	segState.PendingVideoAt = map[int][]time.Time{
		1: {time.Now()},
	}
	segState.PendingVideoSignature = map[int][]string{
		1: {"sig"},
	}
	segState.VideoConfigWaitSince = time.Now()
	segState.StartupWaitSince = time.Now()
	segState.LastStartupWarn = time.Now()
	segState.AudioPacketSeenAt = map[int]time.Time{1: time.Now()}
	segState.NoTSVideoLastWall = map[int]time.Time{1: time.Now()}
	segState.NoTSVideoLastBase = map[int]int64{1: 10}
	segState.NoTSVideoLastLog = map[int]time.Time{1: time.Now()}
	segState.NoTSVideoStreak = map[int]int64{1: 8}
	segState.NoTSVideoFirstAt = map[int]time.Time{1: time.Now().Add(-2 * time.Second)}
	segState.PreferWallclockVideoTS = true
	segState.Timeline = map[int]*hlswriter.TimelineState{
		1: {
			Init:         true,
			LastInPts:    777,
			LastOutPts:   777,
			LastOutDelta: 1,
			DiscActive:   true,
		},
	}
	segState.InvalidAVDropStreak = 4
	segState.LastInvalidAVDrop = time.Now()
	segState.NeedInputReconnect = true
	segState.NeedInputReconnectInfo = "unstable muxer state"
	segState.NeedInputHardReconnect = true
	segState.NeedInputHardReconnectInfo = "stale hard reconnect"
	segState.CorruptInputStreak = 3
	segState.LastCorruptInputAt = time.Now()
	segState.LastCorruptInputLog = time.Now()
	segState.LastCorruptInputMedia = astiav.MediaTypeAudio
	segState.LastCorruptInputStream = 5
	segState.LastAudioCodecSwitchAt = time.Now()
	segState.LastAudioCodecSwitchStream = 1
	segState.LastAudioCodecSwitchFrom = astiav.CodecIDMp2
	segState.LastAudioCodecSwitchTo = astiav.CodecIDAac
	segState.AudioCodecFlapSuppressUntil = time.Now().Add(time.Minute)
	segState.AudioTransitionBaseAudioSignature = "a:base"
	segState.AudioTransitionBaseVideoSignature = "v:base"
	segState.AudioTransitionTargetAudioSignature = "a:target"
	segState.AudioTransitionTargetVideoSignature = "v:target"
	segState.SegmentStartCodecSignature = "a:base|v:base"
	segState.SegmentStartSignatureChanged = true
	segState.SegmentActiveVideoFormatChanged = true
	segState.SegmentVideoTSCorrections = 2
	segState.SegmentAudioTSCorrections = 3
	segState.SegmentEndedByAVSplit = true
	segState.PostMismatchRecoveryGuard = true
	segState.TransitionDropStreak = 2
	segState.TransitionDropSince = time.Now().Add(-4 * time.Second)
	segState.LastTransitionDropAt = time.Now().Add(-time.Second)
	segState.MuxWriteErrStreak = 6
	segState.LastMuxWriteErrLog = time.Now()
	segState.LastTSCorrectionDiscontinuityAt = time.Now()
	segState.MediaSequence = 13
	segState.CompletedSegments = 7

	return &StreamRunner{
		SC:       sc,
		SegState: segState,
	}, segState.CompletedSegments
}

func TestResetSegmentStateForReconnect(t *testing.T) {
	runner, completedBefore := seedReconnectSegmentState(t)
	original := runner.SegState

	runner.resetSegmentStateForReconnect()

	if runner.SegState != original {
		t.Fatalf("reconnect reset must reuse existing SegmentState")
	}
	if runner.SegState.Ctx != nil || runner.SegState.File != nil {
		t.Fatalf("reconnect reset must close active muxer resources")
	}
	if runner.SegState.StreamMap != nil || runner.SegState.OutStreamMedia != nil {
		t.Fatalf("reconnect reset must clear muxer stream maps")
	}
	if runner.SegState.LastPtsUnits != nil || runner.SegState.LastMuxerDts != nil || runner.SegState.LastMuxerPts != nil {
		t.Fatalf("reconnect reset must clear muxer timestamp caches")
	}
	if runner.SegState.LastGlobalMuxerDts != nil || runner.SegState.LastGlobalMuxerPts != nil {
		t.Fatalf("reconnect reset must clear global muxer timestamp caches")
	}
	if runner.SegState.LastParamHash != nil {
		t.Fatalf("reconnect reset must clear codec signature cache")
	}
	if !runner.SegState.PendingDiscontinuity {
		t.Fatalf("reconnect reset must arm a discontinuity")
	}
	if !runner.SegState.BaseWallTime.IsZero() || runner.SegState.BasePTS != 0 {
		t.Fatalf("reconnect reset must clear wallclock base state")
	}
	if runner.SegState.DiscontinuityResetDone {
		t.Fatalf("reconnect reset must clear discontinuity completion flag")
	}
	if runner.SegState.CodecOverride != nil || runner.SegState.ExtraDataOverride != nil {
		t.Fatalf("reconnect reset must clear override state")
	}
	if runner.SegState.LastVideoSec != 0 || runner.SegState.LastAudioSec != 0 {
		t.Fatalf("reconnect reset must clear last A/V timestamps")
	}
	if runner.SegState.AVSyncOffsetSec != 0 || runner.SegState.AVSyncReady {
		t.Fatalf("reconnect reset must clear A/V sync state")
	}
	if runner.SegState.WaitingForAudioSync || !runner.SegState.WaitingAudioSince.IsZero() {
		t.Fatalf("reconnect reset must clear audio-sync wait state")
	}
	if runner.SegState.WaitingForKeyframe || !runner.SegState.WaitingKeyframeSince.IsZero() {
		t.Fatalf("reconnect reset must clear keyframe wait state")
	}
	if runner.SegState.PendingKeyPTS != 0 || runner.SegState.VideoTimeShiftSec != 0 {
		t.Fatalf("reconnect reset must clear pending keyframe state")
	}
	if runner.SegState.PendingAudio != nil || runner.SegState.PendingVideo != nil {
		t.Fatalf("reconnect reset must release pending packet buffers")
	}
	if runner.SegState.PendingAudioTB != nil || runner.SegState.PendingVideoTB != nil || runner.SegState.PendingVideoAt != nil || runner.SegState.PendingVideoSignature != nil {
		t.Fatalf("reconnect reset must clear pending packet metadata")
	}
	if runner.SegState.AudioPacketSeenAt != nil || runner.SegState.NoTSVideoLastWall != nil || runner.SegState.NoTSVideoLastBase != nil || runner.SegState.NoTSVideoLastLog != nil {
		t.Fatalf("reconnect reset must clear freshness tracking")
	}
	if runner.SegState.NoTSVideoStreak != nil || runner.SegState.NoTSVideoFirstAt != nil {
		t.Fatalf("reconnect reset must clear no-TS escalation tracking")
	}
	if runner.SegState.PreferWallclockVideoTS {
		t.Fatalf("reconnect reset must disable wallclock video timestamp mode")
	}
	if runner.SegState.Timeline != nil {
		t.Fatalf("reconnect reset must clear timeline cache")
	}
	if runner.SegState.PendingAudioSwitchTransition || runner.SegState.PendingAudioSwitchRollback || runner.SegState.SegmentTransitionAudioSwitch || runner.SegState.SegmentTransitionRollback {
		t.Fatalf("reconnect reset must clear transition flags")
	}
	if !runner.SegState.LastAudioCodecSwitchAt.IsZero() ||
		runner.SegState.LastAudioCodecSwitchStream != 0 ||
		runner.SegState.LastAudioCodecSwitchFrom != 0 ||
		runner.SegState.LastAudioCodecSwitchTo != 0 ||
		!runner.SegState.AudioCodecFlapSuppressUntil.IsZero() {
		t.Fatalf("reconnect reset must clear audio codec-switch recovery memory")
	}
	if runner.SegState.SegmentEndedByAudioSwitch || runner.SegState.SegmentEndedByAVSplit || runner.SegState.PostMismatchRecoveryGuard || runner.SegState.SegmentAudioTimingDiscontinuity {
		t.Fatalf("reconnect reset must clear transition end markers")
	}
	if runner.SegState.SegmentAudioValidPackets != nil || runner.SegState.SegmentAudioInvalidPackets != nil {
		t.Fatalf("reconnect reset must clear transition packet counters")
	}
	if runner.SegState.SegmentStartCodecSignature != "" ||
		runner.SegState.SegmentStartSignatureChanged ||
		runner.SegState.SegmentActiveVideoFormatChanged ||
		runner.SegState.SegmentVideoTSCorrections != 0 ||
		runner.SegState.SegmentAudioTSCorrections != 0 {
		t.Fatalf("reconnect reset must clear segment transition validation state")
	}
	if runner.SegState.InvalidAVDropStreak != 0 || !runner.SegState.LastInvalidAVDrop.IsZero() {
		t.Fatalf("reconnect reset must clear invalid-input streak state")
	}
	if runner.SegState.CorruptInputStreak != 0 || !runner.SegState.LastCorruptInputAt.IsZero() || !runner.SegState.LastCorruptInputLog.IsZero() {
		t.Fatalf("reconnect reset must clear corrupt-input streak state")
	}
	if runner.SegState.LastCorruptInputMedia != 0 || runner.SegState.LastCorruptInputStream != 0 {
		t.Fatalf("reconnect reset must clear corrupt-input source tracking")
	}
	if runner.SegState.NeedInputReconnect || runner.SegState.NeedInputReconnectInfo != "" {
		t.Fatalf("reconnect reset must clear reconnect request state")
	}
	if runner.SegState.NeedInputHardReconnect || runner.SegState.NeedInputHardReconnectInfo != "" {
		t.Fatalf("reconnect reset must clear hard reconnect request state")
	}
	if runner.SegState.AudioTransitionBaseAudioSignature != "" || runner.SegState.AudioTransitionBaseVideoSignature != "" {
		t.Fatalf("reconnect reset must clear base transition signatures")
	}
	if runner.SegState.AudioTransitionTargetAudioSignature != "" || runner.SegState.AudioTransitionTargetVideoSignature != "" {
		t.Fatalf("reconnect reset must clear target transition signatures")
	}
	if runner.SegState.TransitionDropStreak != 0 || !runner.SegState.TransitionDropSince.IsZero() || !runner.SegState.LastTransitionDropAt.IsZero() {
		t.Fatalf("reconnect reset must clear transition-drop budget state")
	}
	if !runner.SegState.VideoConfigWaitSince.IsZero() || !runner.SegState.StartupWaitSince.IsZero() || !runner.SegState.LastStartupWarn.IsZero() {
		t.Fatalf("reconnect reset must clear lifecycle wait timestamps")
	}
	if runner.SegState.MuxWriteErrStreak != 0 || !runner.SegState.LastMuxWriteErrLog.IsZero() {
		t.Fatalf("reconnect reset must clear mux error streak state")
	}
	if !runner.SegState.LastTSCorrectionDiscontinuityAt.IsZero() {
		t.Fatalf("reconnect reset must clear correction-burst recovery state")
	}
	if runner.SegState.SegmentVideoPkts != 0 || runner.SegState.SegmentAudioPkts != 0 {
		t.Fatalf("reconnect reset must clear segment packet counters")
	}
	if runner.SegState.SegmentFirstVideo != 0 || runner.SegState.SegmentLastVideo != 0 || runner.SegState.SegmentFirstAudio != 0 || runner.SegState.SegmentLastAudio != 0 {
		t.Fatalf("reconnect reset must clear segment boundary timestamps")
	}
	if runner.SegState.CompletedSegments != completedBefore {
		t.Fatalf("CompletedSegments = %d, want %d", runner.SegState.CompletedSegments, completedBefore)
	}
	if runner.SegState.MediaSequence != 13 {
		t.Fatalf("MediaSequence = %d, want 13", runner.SegState.MediaSequence)
	}
	if !runner.SegState.LastCompletedAt.IsZero() {
		t.Fatalf("reconnect reset must not publish an in-flight segment")
	}
	if len(runner.SegState.LivePlaylist) == 0 {
		t.Fatalf("reconnect reset must preserve live playlist state")
	}

	transitionRunner := &StreamRunner{
		SegState: &hlswriter.SegmentState{
			PendingAudioSwitchTransition:        true,
			PendingAudioSwitchRollback:          true,
			SegmentTransitionAudioSwitch:        true,
			SegmentTransitionRollback:           true,
			SegmentEndedByAudioSwitch:           true,
			SegmentEndedByAVSplit:               true,
			PostMismatchRecoveryGuard:           true,
			SegmentAudioTimingDiscontinuity:     true,
			SegmentAudioValidPackets:            map[int]int64{1: 2},
			SegmentAudioInvalidPackets:          map[int]int64{1: 1},
			LastAudioCodecSwitchAt:              time.Now(),
			LastAudioCodecSwitchStream:          1,
			LastAudioCodecSwitchFrom:            astiav.CodecIDMp2,
			LastAudioCodecSwitchTo:              astiav.CodecIDAac,
			AudioCodecFlapSuppressUntil:         time.Now().Add(time.Minute),
			SegmentStartCodecSignature:          "a:base|v:base",
			SegmentStartSignatureChanged:        true,
			SegmentActiveVideoFormatChanged:     true,
			SegmentVideoTSCorrections:           2,
			SegmentAudioTSCorrections:           3,
			AudioTransitionBaseAudioSignature:   "a:base",
			AudioTransitionBaseVideoSignature:   "v:base",
			AudioTransitionTargetAudioSignature: "a:target",
			AudioTransitionTargetVideoSignature: "v:target",
		},
	}

	transitionRunner.resetSegmentStateForReconnect()

	if transitionRunner.SegState.PendingAudioSwitchTransition || transitionRunner.SegState.PendingAudioSwitchRollback || transitionRunner.SegState.SegmentTransitionAudioSwitch || transitionRunner.SegState.SegmentTransitionRollback {
		t.Fatalf("reconnect reset must clear transition flags")
	}
	if transitionRunner.SegState.SegmentEndedByAudioSwitch || transitionRunner.SegState.SegmentAudioTimingDiscontinuity {
		t.Fatalf("reconnect reset must clear transition end markers")
	}
	if !transitionRunner.SegState.LastAudioCodecSwitchAt.IsZero() ||
		transitionRunner.SegState.LastAudioCodecSwitchStream != 0 ||
		transitionRunner.SegState.LastAudioCodecSwitchFrom != 0 ||
		transitionRunner.SegState.LastAudioCodecSwitchTo != 0 ||
		!transitionRunner.SegState.AudioCodecFlapSuppressUntil.IsZero() {
		t.Fatalf("reconnect reset must clear audio codec-switch recovery memory")
	}
	if transitionRunner.SegState.SegmentEndedByAVSplit || transitionRunner.SegState.PostMismatchRecoveryGuard {
		t.Fatalf("reconnect reset must clear transition recovery guards")
	}
	if transitionRunner.SegState.SegmentStartCodecSignature != "" ||
		transitionRunner.SegState.SegmentStartSignatureChanged ||
		transitionRunner.SegState.SegmentActiveVideoFormatChanged ||
		transitionRunner.SegState.SegmentVideoTSCorrections != 0 ||
		transitionRunner.SegState.SegmentAudioTSCorrections != 0 {
		t.Fatalf("reconnect reset must clear segment transition validation state")
	}
	if transitionRunner.SegState.SegmentAudioValidPackets != nil || transitionRunner.SegState.SegmentAudioInvalidPackets != nil {
		t.Fatalf("reconnect reset must clear transition packet counters")
	}
	if transitionRunner.SegState.AudioTransitionBaseAudioSignature != "" || transitionRunner.SegState.AudioTransitionBaseVideoSignature != "" {
		t.Fatalf("reconnect reset must clear base transition signatures")
	}
	if transitionRunner.SegState.AudioTransitionTargetAudioSignature != "" || transitionRunner.SegState.AudioTransitionTargetVideoSignature != "" {
		t.Fatalf("reconnect reset must clear target transition signatures")
	}
}

func TestResetSegmentStateForHardReconnect(t *testing.T) {
	runner, _ := seedReconnectSegmentState(t)
	original := runner.SegState
	sink := &testDurabilitySink{}
	index := &archiveindex.Store{}
	runner.ArchiveIndex = index
	runner.SegState.DurabilitySync = sink
	runner.SegState.ArchiveGapPending = true
	runner.SegState.PendingDiscontinuity = false
	runner.SegState.BaseWallTime = time.Now()
	runner.SegState.BasePTS = 123.456
	runner.SegState.DiscontinuityResetDone = true
	runner.LastReconnectReqNs.Store(time.Now().UnixNano())

	runner.resetSegmentStateForHardReconnect()

	if runner.SegState == nil {
		t.Fatalf("hard reconnect reset must keep a SegmentState allocated")
	}
	if runner.SegState == original {
		t.Fatalf("hard reconnect reset must replace the existing SegmentState")
	}
	if runner.SegState.ArchiveIndex != index {
		t.Fatalf("ArchiveIndex must be preserved across hard reconnect reset")
	}
	if runner.SegState.DurabilitySync != sink {
		t.Fatalf("DurabilitySync must be preserved across hard reconnect reset")
	}
	if !runner.SegState.ArchiveGapPending {
		t.Fatalf("ArchiveGapPending must be preserved across hard reconnect reset")
	}
	if !runner.SegState.PendingDiscontinuity {
		t.Fatalf("hard reconnect reset must arm pending discontinuity")
	}
	if runner.SegState.DiscontinuityResetDone {
		t.Fatalf("hard reconnect reset must clear discontinuity reset completion flag")
	}
	if !runner.SegState.BaseWallTime.IsZero() || runner.SegState.BasePTS != 0 {
		t.Fatalf("hard reconnect reset must clear wallclock base anchors")
	}
	if runner.LastReconnectReqNs.Load() != 0 {
		t.Fatalf("hard reconnect reset must clear reconnect throttle state")
	}
}

func TestResetSegmentStateForHardReconnectPreservesNoTSReconnectSuppressUntil(t *testing.T) {
	suppressUntil := time.Unix(7500, 0)
	runner := &StreamRunner{
		SegState: &hlswriter.SegmentState{
			NoTSReconnectSuppressUntil: map[int]time.Time{
				0: suppressUntil,
			},
			NoTSReconnectLastStreak: map[int]int64{
				0: 211,
			},
		},
	}

	runner.resetSegmentStateForHardReconnect()

	if got := runner.SegState.NoTSReconnectSuppressUntil[0]; !got.Equal(suppressUntil) {
		t.Fatalf("NoTSReconnectSuppressUntil[0] = %s, want %s", got.Format(time.RFC3339Nano), suppressUntil.Format(time.RFC3339Nano))
	}
	if got := runner.SegState.NoTSReconnectLastStreak[0]; got != 211 {
		t.Fatalf("NoTSReconnectLastStreak[0] = %d, want 211", got)
	}
}
