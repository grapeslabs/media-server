package streamrunner

import (
	"os"
	"strings"
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlsbitrate"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

type cleanupRecorder struct {
	name             string
	order            *[]string
	flushCalls       int
	sawDrainComplete bool
	sawStateCleared  bool
}

func (h *cleanupRecorder) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {}

func (h *cleanupRecorder) Flush(r *StreamRunner) {
	h.flushCalls++
	*h.order = append(*h.order, h.name)
	h.sawDrainComplete = r != nil && len(r.HLSChan) == 0
	h.sawStateCleared = r != nil &&
		r.SegState != nil &&
		r.SegState.StreamMap == nil &&
		r.SegState.OutStreamMedia == nil &&
		r.SegState.LastPtsUnits == nil &&
		r.SegState.LastMuxerDts == nil &&
		r.SegState.LastMuxerPts == nil &&
		!r.SegState.NeedInputReconnect &&
		r.SegState.NeedInputReconnectInfo == "" &&
		!r.SegState.PendingAudioSwitchTransition &&
		!r.SegState.SegmentTransitionAudioSwitch &&
		r.SegState.AudioTransitionBaseAudioSignature == "" &&
		r.SegState.AudioTransitionBaseVideoSignature == "" &&
		r.SegState.AudioTransitionTargetAudioSignature == "" &&
		r.SegState.AudioTransitionTargetVideoSignature == ""
}

type closeRecorder struct {
	calls int
}

func (r *closeRecorder) Close() error {
	r.calls++
	return nil
}

type timeoutFlushHandler struct {
	timeouts int64
}

func (h *timeoutFlushHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {}

func (h *timeoutFlushHandler) Flush(r *StreamRunner) {
	h.timeouts++
}

func (h *timeoutFlushHandler) stopTimeouts() int64 {
	return h.timeouts
}

type cleanupDurabilitySink struct {
	stopCalls int
}

func (s *cleanupDurabilitySink) Enqueue(string) {}

func (s *cleanupDurabilitySink) StopAndFlush() {
	s.stopCalls++
}

func newCleanupTestPacket(t *testing.T, payload []byte) *astiav.Packet {
	t.Helper()

	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	if len(payload) > 0 {
		if err := pkt.FromData(payload); err != nil {
			pkt.Free()
			t.Fatalf("FromData() failed: %v", err)
		}
	}
	return pkt
}

func newCleanupTestSegment(t *testing.T) (*hlswriter.SegmentState, *config.StreamConfig) {
	t.Helper()

	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	stream := ctx.NewStream(nil)
	if stream == nil {
		t.Fatalf("NewStream() returned nil")
	}
	stream.SetTimeBase(astiav.NewRational(1, 90000))

	cp := stream.CodecParameters()
	if cp == nil {
		t.Fatalf("CodecParameters() returned nil")
	}
	cp.SetMediaType(astiav.MediaTypeVideo)
	cp.SetCodecID(astiav.CodecIDH264)
	cp.SetWidth(1920)
	cp.SetHeight(1080)
	cp.SetProfile(astiav.ProfileH264Main)

	sc := &config.StreamConfig{
		StreamUID:       "uid_stream_cleanup",
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
		ArchiveDisabled: true,
	}

	segState := &hlswriter.SegmentState{}
	if err := hlswriter.StartNewSegment(10.0, map[int]*astiav.Stream{0: stream}, sc, segState); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	return segState, sc
}

func TestCloseOrAbortSegmentClosesWrittenSegment(t *testing.T) {
	segState, sc := newCleanupTestSegment(t)

	if _, err := segState.File.Write([]byte(strings.Repeat("x", 188))); err != nil {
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

	closeOrAbortSegment(segState, sc)

	finalPath := strings.TrimSuffix(segState.TmpPath, ".tmp")
	if _, err := os.Stat(finalPath); err != nil {
		t.Fatalf("expected finalized segment at %q: %v", finalPath, err)
	}
	if segState.CompletedSegments != 1 {
		t.Fatalf("CompletedSegments = %d, want 1", segState.CompletedSegments)
	}
	if segState.PendingDiscontinuity {
		t.Fatalf("written segment close must clear pending discontinuity")
	}
	if segState.Ctx != nil {
		t.Fatalf("segment context must be closed after finalization")
	}
	if len(segState.LivePlaylist) == 0 {
		t.Fatalf("expected live playlist entry after closing written segment")
	}
}

func TestCloseOrAbortSegmentAbortsEmptySegment(t *testing.T) {
	segState, sc := newCleanupTestSegment(t)
	tmpPath := segState.TmpPath
	finalPath := strings.TrimSuffix(tmpPath, ".tmp")

	closeOrAbortSegment(segState, sc)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("temporary segment must be removed on abort, err=%v", err)
	}
	if _, err := os.Stat(finalPath); !os.IsNotExist(err) {
		t.Fatalf("final segment must not exist after abort, err=%v", err)
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("empty segment abort must leave pending discontinuity armed")
	}
	if segState.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0", segState.CompletedSegments)
	}
	if segState.Ctx != nil {
		t.Fatalf("segment context must be closed after abort")
	}
}

func TestCleanupStreamRunnerResourcesAbortsWrittenSegmentWhileReconnecting(t *testing.T) {
	segState, sc := newCleanupTestSegment(t)
	tmpPath := segState.TmpPath
	finalPath := strings.TrimSuffix(tmpPath, ".tmp")

	if _, err := segState.File.Write([]byte(strings.Repeat("x", 188))); err != nil {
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

	runner := &StreamRunner{
		SC:       sc,
		SegState: segState,
		HLSChan:  make(chan PacketWithGen, 1),
	}
	runner.State = StateReconnecting

	runner.CleanupStreamRunnerResources()

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("temporary segment must be removed on reconnect cleanup, err=%v", err)
	}
	if _, err := os.Stat(finalPath); !os.IsNotExist(err) {
		t.Fatalf("reconnect cleanup must not publish final segment, err=%v", err)
	}
	if segState.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0", segState.CompletedSegments)
	}
	if !segState.LastCompletedAt.IsZero() {
		t.Fatalf("reconnect cleanup must not mark the aborted segment as published")
	}
}

func TestCleanupStreamRunnerResourcesResetsTransientState(t *testing.T) {
	segState, sc := newCleanupTestSegment(t)
	segState.StreamMap = map[int]*astiav.Stream{
		1: nil,
	}
	segState.OutStreamMedia = map[int]astiav.MediaType{
		1: astiav.MediaTypeVideo,
	}
	segState.LastPtsUnits = map[int]int64{1: 100}
	segState.LastMuxerDts = map[int]int64{1: 90}
	segState.LastMuxerPts = map[int]int64{1: 95}
	segState.LastParamHash = map[int]uint64{1: 123}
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
	segState.AudioPacketSeenAt = map[int]time.Time{1: time.Now()}
	segState.NoTSVideoLastWall = map[int]time.Time{1: time.Now()}
	segState.NoTSVideoLastBase = map[int]int64{1: 10}
	segState.NoTSVideoLastLog = map[int]time.Time{1: time.Now()}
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
	segState.VideoConfigWaitSince = time.Now()
	segState.StartupWaitSince = time.Now()
	segState.LastStartupWarn = time.Now()
	segState.SegmentVideoPkts = 3
	segState.SegmentAudioPkts = 2
	segState.SegmentFirstVideo = 10
	segState.SegmentLastVideo = 11
	segState.SegmentFirstAudio = 10
	segState.SegmentLastAudio = 11
	segState.PendingAudioSwitchTransition = true
	segState.SegmentTransitionAudioSwitch = true
	segState.NeedInputReconnect = true
	segState.NeedInputReconnectInfo = "stale muxer state"
	segState.AudioTransitionBaseAudioSignature = "a:base"
	segState.AudioTransitionBaseVideoSignature = "v:base"
	segState.AudioTransitionTargetAudioSignature = "a:target"
	segState.AudioTransitionTargetVideoSignature = "v:target"

	hlsChan := make(chan PacketWithGen, 4)
	hlsChan <- PacketWithGen{Pkt: newCleanupTestPacket(t, []byte{0x10})}
	hlsChan <- PacketWithGen{Pkt: newCleanupTestPacket(t, []byte{0x11})}

	firstCloser := &closeRecorder{}
	secondCloser := &closeRecorder{}
	firstStream := &StreamState{RTPEncoder: firstCloser}
	secondStream := &StreamState{TranscodeRTPEncoder: secondCloser}

	var flushOrder []string
	firstHandler := &cleanupRecorder{name: "first", order: &flushOrder}
	secondHandler := &cleanupRecorder{name: "second", order: &flushOrder}

	runner := &StreamRunner{
		SC:       sc,
		SegState: segState,
		HLSChan:  hlsChan,
		Handlers: []StreamHandler{firstHandler, secondHandler},
		Streams: map[int]*StreamState{
			1: firstStream,
			2: secondStream,
		},
	}
	runner.Generation.Store(7)
	hlswriter.GlobalLivePlaylistStore.Store(sc.StreamUID, []string{"#EXTM3U"}, 0)

	runner.CleanupStreamRunnerResources()

	if len(runner.HLSChan) != 0 {
		t.Fatalf("HLSChan must be fully drained, got len=%d", len(runner.HLSChan))
	}
	if firstHandler.flushCalls != 1 || secondHandler.flushCalls != 1 {
		t.Fatalf("handlers must flush exactly once each, got first=%d second=%d", firstHandler.flushCalls, secondHandler.flushCalls)
	}
	if strings.Join(flushOrder, ",") != "first,second" {
		t.Fatalf("flush order = %q, want %q", strings.Join(flushOrder, ","), "first,second")
	}
	if !firstHandler.sawDrainComplete || !secondHandler.sawDrainComplete {
		t.Fatalf("handlers must observe drained HLS channel before flush")
	}
	if !firstHandler.sawStateCleared || !secondHandler.sawStateCleared {
		t.Fatalf("handlers must observe cleared segment state before flush")
	}
	if runner.SegState.StreamMap != nil {
		t.Fatalf("StreamMap must be cleared")
	}
	if runner.SegState.OutStreamMedia != nil {
		t.Fatalf("OutStreamMedia must be cleared")
	}
	if runner.SegState.LastPtsUnits != nil || runner.SegState.LastMuxerDts != nil || runner.SegState.LastMuxerPts != nil {
		t.Fatalf("muxer caches must be cleared")
	}
	if runner.SegState.LastParamHash != nil {
		t.Fatalf("LastParamHash must be cleared")
	}
	if runner.SegState.PendingAudio != nil || runner.SegState.PendingVideo != nil {
		t.Fatalf("pending packet buffers must be released")
	}
	if runner.SegState.PendingAudioTB != nil || runner.SegState.PendingVideoTB != nil || runner.SegState.PendingVideoAt != nil || runner.SegState.PendingVideoSignature != nil {
		t.Fatalf("pending packet metadata must be cleared")
	}
	if runner.SegState.AudioPacketSeenAt != nil || runner.SegState.NoTSVideoLastWall != nil || runner.SegState.NoTSVideoLastBase != nil || runner.SegState.NoTSVideoLastLog != nil {
		t.Fatalf("packet freshness state must be cleared")
	}
	if runner.SegState.LastVideoSec != 0 || runner.SegState.LastAudioSec != 0 {
		t.Fatalf("last A/V wallclock state must be reset")
	}
	if runner.SegState.AVSyncOffsetSec != 0 || runner.SegState.AVSyncReady {
		t.Fatalf("AV sync state must be reset")
	}
	if runner.SegState.WaitingForAudioSync || !runner.SegState.WaitingAudioSince.IsZero() {
		t.Fatalf("audio sync wait state must be reset")
	}
	if runner.SegState.WaitingForKeyframe || !runner.SegState.WaitingKeyframeSince.IsZero() {
		t.Fatalf("keyframe wait state must be reset")
	}
	if runner.SegState.PendingKeyPTS != 0 || runner.SegState.VideoTimeShiftSec != 0 {
		t.Fatalf("pending segment start state must be reset")
	}
	if !runner.SegState.VideoConfigWaitSince.IsZero() || !runner.SegState.StartupWaitSince.IsZero() || !runner.SegState.LastStartupWarn.IsZero() {
		t.Fatalf("startup wait timestamps must be reset")
	}
	if runner.SegState.SegmentVideoPkts != 0 || runner.SegState.SegmentAudioPkts != 0 {
		t.Fatalf("segment packet counters must be reset")
	}
	if runner.SegState.SegmentFirstVideo != 0 || runner.SegState.SegmentLastVideo != 0 || runner.SegState.SegmentFirstAudio != 0 || runner.SegState.SegmentLastAudio != 0 {
		t.Fatalf("segment first/last timestamps must be reset")
	}
	if runner.SegState.PendingAudioSwitchTransition || runner.SegState.SegmentTransitionAudioSwitch {
		t.Fatalf("audio switch transition flags must be reset")
	}
	if runner.SegState.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect must be cleared")
	}
	if runner.SegState.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo = %q, want empty", runner.SegState.NeedInputReconnectInfo)
	}
	if runner.SegState.AudioTransitionBaseAudioSignature != "" || runner.SegState.AudioTransitionBaseVideoSignature != "" {
		t.Fatalf("base transition signatures must be cleared")
	}
	if runner.SegState.AudioTransitionTargetAudioSignature != "" || runner.SegState.AudioTransitionTargetVideoSignature != "" {
		t.Fatalf("target transition signatures must be cleared")
	}
	if runner.Streams != nil {
		t.Fatalf("Streams must be nil after cleanup")
	}
	if runner.Generation.Load() != 8 {
		t.Fatalf("Generation = %d, want 8", runner.Generation.Load())
	}
	if firstCloser.calls != 1 || secondCloser.calls != 1 {
		t.Fatalf("stream closers must run exactly once each, got first=%d second=%d", firstCloser.calls, secondCloser.calls)
	}
	if firstStream.InputStream != nil || secondStream.InputStream != nil {
		t.Fatalf("stream close must clear input stream pointers")
	}
	if _, ok := hlswriter.GlobalLivePlaylistStore.Load(sc.StreamUID); ok {
		t.Fatalf("live playlist snapshot must be deleted on stream cleanup for %q", sc.StreamUID)
	}
}

func TestCleanupStreamRunnerResourcesDeletesBitrateOnlyOnFinalStop(t *testing.T) {
	const uid = "uid_cleanup_bitrate"

	now := time.Now()
	hlsbitrate.ResetBitrateAt(uid, now.Add(-time.Minute))
	hlsbitrate.AddBitrateSampleAt(uid, 1200, 2, now.Add(-10*time.Second))
	hlsbitrate.AddBitrateSampleAt(uid, 1600, 2, now.Add(-8*time.Second))
	hlsbitrate.AddBitrateSampleAt(uid, 2000, 2, now.Add(-6*time.Second))
	if got := hlsbitrate.GetBitrateKbps(uid); got == 0 {
		t.Fatal("expected bitrate state to be populated before cleanup")
	}
	t.Cleanup(func() {
		hlsbitrate.DeleteBitrate(uid)
	})

	stoppingRunner := &StreamRunner{
		SC:       &config.StreamConfig{StreamUID: uid, EnableHLS: true},
		SegState: &hlswriter.SegmentState{},
	}
	stoppingRunner.State = StateStopping
	stoppingRunner.CleanupStreamRunnerResources()
	if got := hlsbitrate.GetBitrateKbps(uid); got != 0 {
		t.Fatalf("bitrate state must be deleted on final stop, got %d", got)
	}

	hlsbitrate.ResetBitrateAt(uid, now.Add(-time.Minute))
	hlsbitrate.AddBitrateSampleAt(uid, 1200, 2, now.Add(-10*time.Second))
	hlsbitrate.AddBitrateSampleAt(uid, 1600, 2, now.Add(-8*time.Second))
	hlsbitrate.AddBitrateSampleAt(uid, 2000, 2, now.Add(-6*time.Second))

	reconnectingRunner := &StreamRunner{
		SC:       &config.StreamConfig{StreamUID: uid, EnableHLS: true},
		SegState: &hlswriter.SegmentState{},
	}
	reconnectingRunner.State = StateReconnecting
	reconnectingRunner.CleanupStreamRunnerResources()
	if got := hlsbitrate.GetBitrateKbps(uid); got == 0 {
		t.Fatal("bitrate state must survive reconnect cleanup")
	}
}

func TestCleanupStreamRunnerResourcesSkipsDestructiveReleaseOnTranscodeStopTimeout(t *testing.T) {
	segState := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{StreamUID: "uid_cleanup_timeout", EnableHLS: true}
	closer := &closeRecorder{}
	handler := &timeoutFlushHandler{}

	runner := &StreamRunner{
		SC:       sc,
		SegState: segState,
		HLSChan:  make(chan PacketWithGen, 1),
		Handlers: []StreamHandler{handler},
		Streams: map[int]*StreamState{
			1: {RTPEncoder: closer},
		},
	}
	runner.Generation.Store(10)

	runner.CleanupStreamRunnerResources()

	if closer.calls != 0 {
		t.Fatalf("stream closers must be skipped when transcode stop timeout is detected, got %d", closer.calls)
	}
	if runner.Streams != nil {
		t.Fatalf("Streams must still be detached from runner")
	}
	if runner.Generation.Load() != 11 {
		t.Fatalf("Generation = %d, want 11", runner.Generation.Load())
	}
}

func TestCleanupStreamRunnerResourcesStopsDurabilitySyncer(t *testing.T) {
	sink := &cleanupDurabilitySink{}
	runner := &StreamRunner{
		SC: &config.StreamConfig{
			StreamUID: "uid_cleanup_durability",
			EnableHLS: true,
		},
		SegState: &hlswriter.SegmentState{
			DurabilitySync: sink,
		},
		HLSChan: make(chan PacketWithGen, 1),
	}

	runner.CleanupStreamRunnerResources()

	if sink.stopCalls != 1 {
		t.Fatalf("durability stop calls = %d, want 1", sink.stopCalls)
	}
	if runner.SegState.DurabilitySync != nil {
		t.Fatal("DurabilitySync must be nil after cleanup")
	}
}
