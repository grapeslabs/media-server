package hlswriter

import (
	"bytes"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"videostream/internal/archiveindex"
	"videostream/internal/config"
	"videostream/internal/hlsarchive"
	"videostream/internal/logging"

	"github.com/asticode/go-astiav"
)

func newLifecycleTestPacket(t *testing.T, payload []byte) *astiav.Packet {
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

func newLifecycleTestConfig(t *testing.T, name string, archiveDisabled bool) *config.StreamConfig {
	t.Helper()

	streamUID := strings.ReplaceAll(name, "/", "_")
	t.Cleanup(func() {
		DeleteLivePlaylistSnapshot(streamUID)
	})

	return &config.StreamConfig{
		StreamUID:       streamUID,
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
		ArchiveDisabled: archiveDisabled,
	}
}

func newLifecycleInputStreams(t *testing.T, includeAudio bool) (map[int]*astiav.Stream, int, int) {
	t.Helper()

	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	t.Cleanup(func() {
		ctx.Free()
	})

	videoInputIdx := 9
	video := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeVideo, astiav.CodecIDH264)
	video.SetTimeBase(astiav.NewRational(1, 90000))
	video.CodecParameters().SetWidth(1920)
	video.CodecParameters().SetHeight(1080)
	video.CodecParameters().SetProfile(astiav.ProfileH264Main)

	streams := map[int]*astiav.Stream{
		videoInputIdx: video,
	}
	audioInputIdx := -1
	if includeAudio {
		audioInputIdx = 3
		audio := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeAudio, astiav.CodecIDMp2)
		audio.SetTimeBase(astiav.NewRational(1, 90000))
		audio.CodecParameters().SetSampleRate(48000)
		audio.CodecParameters().SetChannelLayout(astiav.ChannelLayoutStereo)
		streams[audioInputIdx] = audio
	}

	return streams, videoInputIdx, audioInputIdx
}

func startLifecycleTestSegment(t *testing.T, sc *config.StreamConfig, includeAudio bool, startPts float64) (*SegmentState, int, int) {
	t.Helper()

	inStreams, videoInputIdx, audioInputIdx := newLifecycleInputStreams(t, includeAudio)
	state := &SegmentState{}
	if err := StartNewSegment(startPts, inStreams, sc, state); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}

	return state, videoInputIdx, audioInputIdx
}

func writeLifecycleSegmentPayload(t *testing.T, state *SegmentState) {
	t.Helper()

	if state.File == nil {
		t.Fatalf("segment file is nil")
	}
	payload := []byte(strings.Repeat("x", 188))
	if _, err := state.File.Write(payload); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	state.BytesWritten += int64(len(payload))
}

func seedSegmentForSuccessfulClose(state *SegmentState, dur float64, includeAudio bool) {
	now := time.Now()
	state.LastPTS = state.StartPTS + dur
	state.SegmentStartTime = now.Add(-time.Duration(dur * float64(time.Second)))
	state.LastWriteTime = now
	state.LastVideoSec = state.LastPTS
	state.LastAudioSec = state.LastPTS
	state.AVSyncOffsetSec = 0.25
	state.AVSyncReady = true
	state.WaitingForAudioSync = true
	state.WaitingAudioSince = now.Add(-time.Second)
	state.WaitingForKeyframe = true
	state.WaitingKeyframeSince = now.Add(-time.Second)
	state.PendingKeyPTS = state.StartPTS + 0.5
	state.VideoTimeShiftSec = 0.3
	state.VideoConfigWaitSince = now.Add(-time.Second)
	state.StartupWaitSince = now.Add(-time.Second)
	state.LastStartupWarn = now.Add(-time.Second)
	state.MuxWriteErrStreak = 2
	state.LastMuxWriteErrLog = now.Add(-time.Second)
	state.SegmentVideoPkts = 1
	state.SegmentFirstVideo = state.StartPTS
	state.SegmentLastVideo = state.LastPTS
	state.SegmentFirstVideoWritten = true
	state.SegmentFirstVideoHasParamSets = true
	state.SegmentFirstVideoIsKey = true
	if includeAudio {
		state.SegmentAudioPkts = 1
		state.SegmentFirstAudio = state.StartPTS
		state.SegmentLastAudio = state.LastPTS
	}
}

func loadArchiveEntries(t *testing.T, state *SegmentState, sc *config.StreamConfig) []hlsarchive.SegmentRecord {
	t.Helper()

	hourStart, err := time.ParseInLocation("2006/01/02/15", state.CurrentHourRel, time.Local)
	if err != nil {
		t.Fatalf("parse current hour failed: %v", err)
	}
	entries, err := hlsarchive.QuerySegmentsInRange(sc, hourStart, hourStart.Add(time.Hour))
	if err != nil {
		t.Fatalf("QuerySegmentsInRange() failed: %v", err)
	}
	return entries
}

func loadPendingOffloadJobs(t *testing.T, outputDir string) []archiveindex.OffloadJobRecord {
	t.Helper()

	idx, err := archiveindex.Acquire(outputDir)
	if err != nil {
		t.Fatalf("archiveindex.Acquire() failed: %v", err)
	}
	t.Cleanup(func() {
		if releaseErr := archiveindex.Release(outputDir); releaseErr != nil {
			t.Fatalf("archiveindex.Release() failed: %v", releaseErr)
		}
	})

	items, err := idx.ListPendingOffloadJobs(nil, time.Now().UTC().Add(time.Hour), 10)
	if err != nil {
		t.Fatalf("ListPendingOffloadJobs() failed: %v", err)
	}
	return items
}

func TestLogInvalidAVDropEscalatesPersistentSkew(t *testing.T) {
	prevLevel := logging.GetLevel()
	logging.SetLevel(logging.LevelInfo)
	t.Cleanup(func() {
		logging.SetLevel(prevLevel)
	})

	prevOutput := log.Writer()
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() {
		log.SetOutput(prevOutput)
	})

	state := &SegmentState{
		SegmentHealthState: SegmentHealthState{
			InvalidAVDropStreak: 2,
		},
	}
	sc := &config.StreamConfig{StreamUID: "uid_invalid_av_debug"}

	logInvalidAVDrop(state, sc, "/tmp/recovery.ts.tmp", "invalid av skew segment (start=0.040s end=9.139s)")
	if got := logBuf.String(); got != "" {
		t.Fatalf("expected short invalid recovery skew streak to stay below info output, got %q", got)
	}

	state.InvalidAVDropStreak = 3
	logInvalidAVDrop(state, sc, "/tmp/recovery.ts.tmp", "invalid av skew segment (start=0.040s end=9.139s)")
	if got := logBuf.String(); !strings.Contains(got, " WARNING ") {
		t.Fatalf("expected persistent invalid recovery skew to escalate to WARN, got %q", got)
	}
}

func TestStartNewSegmentInitializesLifecycleState(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	inStreams, videoInputIdx, audioInputIdx := newLifecycleInputStreams(t, true)
	state := &SegmentState{
		PendingAudioSwitchTransition: true,
		PendingAudioSwitchRollback:   true,
	}

	if err := StartNewSegment(135.233, inStreams, sc, state); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	defer AbortCurrentSegment(state)

	if state.Ctx == nil || state.File == nil {
		t.Fatalf("expected opened segment resources")
	}
	if state.TmpPath == "" {
		t.Fatalf("TmpPath must be initialized")
	}
	if state.StreamMap[videoInputIdx] == nil || state.StreamMap[audioInputIdx] == nil {
		t.Fatalf("expected video and audio output streams to be created")
	}
	if state.StreamMap[videoInputIdx].Index() >= state.StreamMap[audioInputIdx].Index() {
		t.Fatalf("video output stream index=%d must be ordered before audio index=%d",
			state.StreamMap[videoInputIdx].Index(), state.StreamMap[audioInputIdx].Index())
	}
	if got := state.OutStreamMedia[state.StreamMap[videoInputIdx].Index()]; got != astiav.MediaTypeVideo {
		t.Fatalf("video output media = %v, want %v", got, astiav.MediaTypeVideo)
	}
	if got := state.OutStreamMedia[state.StreamMap[audioInputIdx].Index()]; got != astiav.MediaTypeAudio {
		t.Fatalf("audio output media = %v, want %v", got, astiav.MediaTypeAudio)
	}
	if state.StartPTS != 135.233 || state.FirstPTS != 135.233 || state.LastPTS != 135.233 {
		t.Fatalf("segment pts state = start %.3f first %.3f last %.3f, want 135.233",
			state.StartPTS, state.FirstPTS, state.LastPTS)
	}
	if state.LastPtsUnits == nil || state.LastMuxerDts == nil {
		t.Fatalf("segment muxer caches must be initialized")
	}
	if state.SegmentStartTime.IsZero() || state.LastWriteTime != (time.Time{}) {
		t.Fatalf("segment runtime timestamps not initialized as expected")
	}
	if state.SegmentVideoPkts != 0 || state.SegmentAudioPkts != 0 {
		t.Fatalf("segment packet counters must start at zero")
	}
	if !state.SegmentTransitionAudioSwitch || !state.SegmentTransitionRollback {
		t.Fatalf("pending transition flags must move to active segment state")
	}
	if state.PendingAudioSwitchTransition || state.PendingAudioSwitchRollback {
		t.Fatalf("pending transition flags must clear after segment start")
	}
	if state.LifecyclePhase != SegmentPhaseWriting {
		t.Fatalf("LifecyclePhase = %v, want %v", state.LifecyclePhase, SegmentPhaseWriting)
	}
	base := strings.TrimSuffix(filepath.Base(state.TmpPath), tmpSuffix)
	parsedWallTime, err := time.ParseInLocation("segment_2006-01-02_15-04-05.ts", base, time.Local)
	if err != nil {
		t.Fatalf("failed to parse segment wall-clock name %q: %v", base, err)
	}
	if want := buildHourRel(parsedWallTime); state.CurrentHourRel != want {
		t.Fatalf("CurrentHourRel = %q, want %q derived from filename %q", state.CurrentHourRel, want, base)
	}
}

func TestStartNewSegmentRestoresLivePlaylistBootstrap(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID:       strings.ReplaceAll(t.Name(), "/", "_"),
		OutputDir:       t.TempDir(),
		SegmentDuration: 4,
	}
	t.Cleanup(func() {
		DeleteLivePlaylistSnapshot(sc.StreamUID)
	})

	idx, err := archiveindex.Acquire(sc.OutputDir)
	if err != nil {
		t.Fatalf("archiveindex.Acquire() failed: %v", err)
	}
	t.Cleanup(func() {
		if releaseErr := archiveindex.Release(sc.OutputDir); releaseErr != nil {
			t.Fatalf("archiveindex.Release() failed: %v", releaseErr)
		}
	})

	start := time.Date(2026, 4, 9, 10, 0, 0, 0, time.UTC)
	relPath := "2026/04/09/10/segment_2026-04-09_10-00-00.ts"
	if _, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     start,
		EndTime:       start.Add(4 * time.Second),
		DurationMS:    4000,
		Discontinuity: false,
		RelativePath:  relPath,
		SizeBytes:     2048,
		StorageState:  "local",
	}); err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}
	if err := idx.UpsertLiveMediaSequence(nil, 12); err != nil {
		t.Fatalf("UpsertLiveMediaSequence() failed: %v", err)
	}

	inStreams, _, _ := newLifecycleInputStreams(t, false)
	state := &SegmentState{}
	if err := StartNewSegment(135.233, inStreams, sc, state); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	defer AbortCurrentSegment(state)

	if !state.Resumed {
		t.Fatal("StartNewSegment() must restore resumed live playlist state")
	}
	if state.MediaSequence != 12 {
		t.Fatalf("MediaSequence = %d, want 12", state.MediaSequence)
	}
	joined := strings.Join(state.LivePlaylist, "\n")
	if !strings.Contains(joined, relPath) {
		t.Fatalf("restored playlist missing segment path %q:\n%s", relPath, joined)
	}
	if !state.PendingDiscontinuity {
		t.Fatal("restored playlist without trailing discontinuity must arm pending discontinuity")
	}
}

func TestCloseCurrentSegmentPublishesDiscontinuityAndResetsState(t *testing.T) {
	t.Run("pending discontinuity publishes live playlist and archive", func(t *testing.T) {
		sc := newLifecycleTestConfig(t, t.Name(), false)
		state, _, _ := startLifecycleTestSegment(t, sc, false, 10.0)
		tmpPath := state.TmpPath
		writeLifecycleSegmentPayload(t, state)
		seedSegmentForSuccessfulClose(state, 4.0, false)
		state.PendingDiscontinuity = true

		CloseCurrentSegment(state, sc, 14.0)

		finalPath := strings.TrimSuffix(tmpPath, tmpSuffix)
		if _, err := os.Stat(finalPath); err != nil {
			t.Fatalf("expected finalized segment at %q: %v", finalPath, err)
		}
		if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
			t.Fatalf("temporary segment must be renamed away, err=%v", err)
		}
		if state.CompletedSegments != 1 {
			t.Fatalf("CompletedSegments = %d, want 1", state.CompletedSegments)
		}
		if state.LastCompletedAt.IsZero() {
			t.Fatalf("LastCompletedAt must be updated after publish")
		}
		if state.PendingDiscontinuity {
			t.Fatalf("pending discontinuity must clear after publish")
		}
		if state.Ctx != nil || state.File != nil || state.StreamMap != nil || state.OutStreamMedia != nil {
			t.Fatalf("segment resources must be reset after publish")
		}
		if state.WaitingForAudioSync || !state.WaitingAudioSince.IsZero() || state.WaitingForKeyframe || !state.WaitingKeyframeSince.IsZero() {
			t.Fatalf("segment wait state must reset after publish")
		}
		if state.SegmentVideoPkts != 0 || state.SegmentAudioPkts != 0 || state.SegmentFirstVideoWritten {
			t.Fatalf("segment counters and start flags must reset after publish")
		}

		playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID)
		if !ok {
			t.Fatalf("live playlist snapshot missing for stream %q", sc.StreamUID)
		}
		if !strings.Contains(playlist, "#EXT-X-DISCONTINUITY\n#EXTINF:4.000,") {
			t.Fatalf("playlist must include discontinuity before published segment, got:\n%s", playlist)
		}
		relPath := filepath.ToSlash(filepath.Join(state.CurrentHourRel, filepath.Base(finalPath)))
		if !strings.Contains(playlist, relPath) {
			t.Fatalf("playlist must reference %q, got:\n%s", relPath, playlist)
		}

		entries := loadArchiveEntries(t, state, sc)
		if len(entries) != 1 {
			t.Fatalf("archive entries = %d, want 1", len(entries))
		}
		if !entries[0].Discontinuity {
			t.Fatalf("archive entry must keep discontinuity flag")
		}
		if filepath.Base(entries[0].RelativePath) != filepath.Base(finalPath) {
			t.Fatalf("archive filename = %q, want %q", filepath.Base(entries[0].RelativePath), filepath.Base(finalPath))
		}
	})

	t.Run("signature change forces discontinuity without pending flag", func(t *testing.T) {
		sc := newLifecycleTestConfig(t, t.Name(), false)
		state, _, _ := startLifecycleTestSegment(t, sc, false, 20.0)
		tmpPath := state.TmpPath
		writeLifecycleSegmentPayload(t, state)
		seedSegmentForSuccessfulClose(state, 4.0, false)
		state.LastPublishedCodecSignature = "v:27:1280:720:100"
		state.HasLastPublishedCodecSignature = true

		CloseCurrentSegment(state, sc, 24.0)

		finalPath := strings.TrimSuffix(tmpPath, tmpSuffix)
		playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID)
		if !ok {
			t.Fatalf("live playlist snapshot missing for stream %q", sc.StreamUID)
		}
		if !strings.Contains(playlist, "#EXT-X-DISCONTINUITY") {
			t.Fatalf("codec signature change must force discontinuity, got:\n%s", playlist)
		}

		entries := loadArchiveEntries(t, state, sc)
		if len(entries) != 1 || !entries[0].Discontinuity {
			t.Fatalf("archive entry must persist forced discontinuity, entries=%v", entries)
		}
		if filepath.Base(entries[0].RelativePath) != filepath.Base(finalPath) {
			t.Fatalf("archive filename = %q, want %q", filepath.Base(entries[0].RelativePath), filepath.Base(finalPath))
		}
	})

	t.Run("clean publish keeps playlist without discontinuity marker", func(t *testing.T) {
		sc := newLifecycleTestConfig(t, t.Name(), false)
		state, _, _ := startLifecycleTestSegment(t, sc, false, 30.0)
		tmpPath := state.TmpPath
		writeLifecycleSegmentPayload(t, state)
		seedSegmentForSuccessfulClose(state, 4.0, false)
		state.LastPublishedCodecSignature = segmentCodecSignatureFromState(state)
		state.HasLastPublishedCodecSignature = true

		CloseCurrentSegment(state, sc, 34.0)

		finalPath := strings.TrimSuffix(tmpPath, tmpSuffix)
		playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID)
		if !ok {
			t.Fatalf("live playlist snapshot missing for stream %q", sc.StreamUID)
		}
		if strings.Contains(playlist, "#EXT-X-DISCONTINUITY") {
			t.Fatalf("clean publish must not add discontinuity marker, got:\n%s", playlist)
		}
		if !strings.Contains(playlist, filepath.ToSlash(filepath.Join(state.CurrentHourRel, filepath.Base(finalPath)))) {
			t.Fatalf("playlist must reference published segment, got:\n%s", playlist)
		}

		entries := loadArchiveEntries(t, state, sc)
		if len(entries) != 1 {
			t.Fatalf("archive entries = %d, want 1", len(entries))
		}
		if entries[0].Discontinuity {
			t.Fatalf("clean publish must not mark archive discontinuity")
		}
	})
}

func TestCloseCurrentSegmentDoesNotForceDiscontinuityOnAudioPresenceFlap(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, videoInputIdx, audioInputIdx := startLifecycleTestSegment(t, sc, true, 120.0)

	initialSig := segmentCodecSignatureFromState(state)
	if initialSig == "" {
		t.Fatal("initial codec signature must be available for regression setup")
	}
	state.LastPublishedCodecSignature = initialSig
	state.HasLastPublishedCodecSignature = true

	// Emulate temporary audio track absence in one segment while video format
	// remains stable. This must not force discontinuity markers.
	audioOut := state.StreamMap[audioInputIdx]
	delete(state.StreamMap, audioInputIdx)
	if audioOut != nil {
		delete(state.OutStreamMedia, audioOut.Index())
	}
	if state.StreamMap[videoInputIdx] == nil {
		t.Fatal("video stream must remain mapped for the audio-flap regression")
	}

	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	CloseCurrentSegment(state, sc, 124.0)

	if state.PendingDiscontinuity {
		t.Fatal("audio presence flap must not arm pending discontinuity")
	}

	inStreamsSecond, _, _ := newLifecycleInputStreams(t, true)
	if err := StartNewSegment(124.0, inStreamsSecond, sc, state); err != nil {
		t.Fatalf("StartNewSegment() for second publish failed: %v", err)
	}
	secondTmp := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, true)
	CloseCurrentSegment(state, sc, 128.0)

	finalSecond := strings.TrimSuffix(secondTmp, tmpSuffix)
	if _, err := os.Stat(finalSecond); err != nil {
		t.Fatalf("second segment must be finalized, err=%v", err)
	}

	playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID)
	if !ok {
		t.Fatalf("live playlist snapshot missing for stream %q", sc.StreamUID)
	}
	if strings.Contains(playlist, "#EXT-X-DISCONTINUITY") {
		t.Fatalf("audio presence flap with stable video must not force discontinuity, got:\n%s", playlist)
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 2 {
		t.Fatalf("archive entries = %d, want 2", len(entries))
	}
	for i, entry := range entries {
		if entry.Discontinuity {
			t.Fatalf("archive entry[%d] must keep discontinuity=false for audio presence flap sequence", i)
		}
	}
}

func TestCloseCurrentSegmentDropsMuxWriteFailedSegment(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 80.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentWriteFailed = true
	state.SegmentWriteFailReason = "mux write failed in test"

	CloseCurrentSegment(state, sc, 84.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("mux-failed segment must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("mux-failed segment must not publish final file, err=%v", err)
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 for dropped mux-failed segment", state.CompletedSegments)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("mux-failed segment must arm discontinuity")
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 for dropped mux-failed segment", len(entries))
	}

	if playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID); ok && strings.Contains(playlist, "#EXTINF:") {
		t.Fatalf("mux-failed segment must not publish playlist entry, got:\n%s", playlist)
	}
}

func TestCloseCurrentSegmentDropsTrailerFailedSegment(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 86.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)

	origWriteTrailer := writeSegmentTrailer
	writeSegmentTrailer = func(_ *astiav.FormatContext) error {
		return fmt.Errorf("forced trailer failure")
	}
	t.Cleanup(func() {
		writeSegmentTrailer = origWriteTrailer
	})

	CloseCurrentSegment(state, sc, 90.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("trailer-failed segment must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("trailer-failed segment must not publish final file, err=%v", err)
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 for trailer-failed segment", state.CompletedSegments)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("trailer-failed segment must arm discontinuity")
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 for trailer-failed segment", len(entries))
	}

	if playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID); ok && strings.Contains(playlist, "#EXTINF:") {
		t.Fatalf("trailer-failed segment must not publish playlist entry, got:\n%s", playlist)
	}
}

func TestCloseCurrentSegmentDoesNotPublishWhenArchiveIndexWriteFails(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 90.0)
	tmpPath := state.TmpPath
	finalPath := strings.TrimSuffix(tmpPath, tmpSuffix)
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.ArchiveIndex = &archiveindex.Store{}

	CloseCurrentSegment(state, sc, 94.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("archive-index failed segment must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(finalPath); !os.IsNotExist(err) {
		t.Fatalf("archive-index failed segment must remove final file, err=%v", err)
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 for archive-index failed segment", state.CompletedSegments)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("archive-index failed segment must keep discontinuity armed")
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 for archive-index failed segment", len(entries))
	}

	if playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID); ok && strings.Contains(playlist, "#EXTINF:") {
		t.Fatalf("archive-index failed segment must not publish playlist entry, got:\n%s", playlist)
	}
}

func TestCloseCurrentSegmentDropsNonBoundaryFirstVideoSegment(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 92.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentFirstVideoIsKey = false

	CloseCurrentSegment(state, sc, 96.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("non-boundary segment must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("non-boundary segment must not publish final file, err=%v", err)
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 for non-boundary segment", state.CompletedSegments)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("non-boundary segment drop must arm discontinuity")
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 for non-boundary segment", len(entries))
	}

	if playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID); ok && strings.Contains(playlist, "#EXTINF:") {
		t.Fatalf("non-boundary segment must not publish playlist entry, got:\n%s", playlist)
	}
}

func TestStartNewSegmentCleansTmpOnWriteHeaderError(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	inStreams, _, _ := newLifecycleInputStreams(t, false)
	state := &SegmentState{}

	origWriteHeader := writeSegmentHeader
	writeSegmentHeader = func(_ *astiav.FormatContext, _ *astiav.Dictionary) error {
		return fmt.Errorf("forced write header failure")
	}
	t.Cleanup(func() {
		writeSegmentHeader = origWriteHeader
	})

	err := StartNewSegment(95.5, inStreams, sc, state)
	if err == nil {
		t.Fatal("StartNewSegment() expected error when header write fails")
	}
	if !state.HasStartPTS || state.StartPTS != 95.5 {
		t.Fatalf("start pts state = (has=%t start=%.3f), want (true,95.500)", state.HasStartPTS, state.StartPTS)
	}
	if state.Ctx != nil || state.File != nil || state.Pb != nil {
		t.Fatalf("segment resources must remain closed on header failure")
	}

	var leakedTmp []string
	walkErr := filepath.WalkDir(sc.OutputDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && strings.HasSuffix(path, tmpSuffix) {
			leakedTmp = append(leakedTmp, path)
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir() failed: %v", walkErr)
	}
	if len(leakedTmp) != 0 {
		t.Fatalf("header failure must not leak temp files, leaked=%v", leakedTmp)
	}
}

func TestStartNewSegmentSetsIndependentMPEGTSFlags(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	inStreams, _, _ := newLifecycleInputStreams(t, false)
	state := &SegmentState{}

	var capturedFlags string
	origWriteHeader := writeSegmentHeader
	writeSegmentHeader = func(_ *astiav.FormatContext, dict *astiav.Dictionary) error {
		if dict == nil {
			t.Fatalf("write header dictionary must be initialized")
		}
		entry := dict.Get("mpegts_flags", nil, 0)
		if entry == nil {
			t.Fatalf("mpegts_flags must be set")
		}
		capturedFlags = entry.Value()
		return fmt.Errorf("stop after dictionary capture")
	}
	t.Cleanup(func() {
		writeSegmentHeader = origWriteHeader
	})

	err := StartNewSegment(101.5, inStreams, sc, state)
	if err == nil {
		t.Fatal("StartNewSegment() expected error from header stub")
	}
	if capturedFlags != "resend_headers+initial_discontinuity" {
		t.Fatalf("mpegts_flags = %q, want %q", capturedFlags, "resend_headers+initial_discontinuity")
	}
}

func TestCloseCurrentSegmentOffloadBackendEnqueueCreatesPendingJobAndEvent(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	sc.ArchiveOffloadBackend = "s3_primary"
	state, _, _ := startLifecycleTestSegment(t, sc, false, 60.0)
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)

	var events []OffloadSegmentEnqueuedEvent
	SetOffloadSegmentEventHook(func(event OffloadSegmentEnqueuedEvent) {
		events = append(events, event)
	})
	t.Cleanup(ResetOffloadSegmentEventHook)

	CloseCurrentSegment(state, sc, 64.0)

	pending := loadPendingOffloadJobs(t, sc.OutputDir)
	if len(pending) != 1 {
		t.Fatalf("pending offload jobs = %d, want 1", len(pending))
	}
	if pending[0].TargetBackend != "s3_primary" {
		t.Fatalf("pending target_backend = %q, want s3_primary", pending[0].TargetBackend)
	}
	if pending[0].SegmentID <= 0 {
		t.Fatalf("pending segment_id = %d, want > 0", pending[0].SegmentID)
	}
	if pending[0].State != "pending" {
		t.Fatalf("pending state = %q, want pending", pending[0].State)
	}

	if len(events) != 1 {
		t.Fatalf("offload events = %d, want 1", len(events))
	}
	if events[0].StreamUID != sc.StreamUID {
		t.Fatalf("event stream_uid = %q, want %q", events[0].StreamUID, sc.StreamUID)
	}
	if events[0].OutputDir != sc.OutputDir {
		t.Fatalf("event output_dir = %q, want %q", events[0].OutputDir, sc.OutputDir)
	}
	if events[0].TargetBackend != "s3_primary" {
		t.Fatalf("event target_backend = %q, want s3_primary", events[0].TargetBackend)
	}
	if events[0].SegmentID != pending[0].SegmentID {
		t.Fatalf("event segment_id = %d, want %d", events[0].SegmentID, pending[0].SegmentID)
	}
}

func TestCloseCurrentSegmentOffloadBackendEmptyKeepsLocalOnlyPath(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 70.0)
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)

	var events []OffloadSegmentEnqueuedEvent
	SetOffloadSegmentEventHook(func(event OffloadSegmentEnqueuedEvent) {
		events = append(events, event)
	})
	t.Cleanup(ResetOffloadSegmentEventHook)

	CloseCurrentSegment(state, sc, 74.0)

	pending := loadPendingOffloadJobs(t, sc.OutputDir)
	if len(pending) != 0 {
		t.Fatalf("pending offload jobs = %d, want 0", len(pending))
	}
	if len(events) != 0 {
		t.Fatalf("offload events = %d, want 0", len(events))
	}
}

func TestCloseCurrentSegmentDropsTransitionSegmentWithoutReconnect(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 40.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentTransitionAudioSwitch = true
	state.NeedInputReconnect = true
	state.NeedInputReconnectInfo = "transition flap"
	state.SegmentFirstVideoHasParamSets = false

	CloseCurrentSegment(state, sc, 44.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("dropped transition segment must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("dropped transition segment must not publish final file, err=%v", err)
	}
	if state.NeedInputReconnect || state.NeedInputReconnectInfo != "" {
		t.Fatalf("transition drop must suppress reconnect escalation, got reconnect=%t info=%q",
			state.NeedInputReconnect, state.NeedInputReconnectInfo)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("transition drop must arm discontinuity for the next segment")
	}
	if !state.PendingAudioSwitchTransition || state.PendingAudioSwitchRollback {
		t.Fatalf("transition drop must re-arm transition start only")
	}
	if !state.WaitingForKeyframe || state.WaitingKeyframeSince.IsZero() {
		t.Fatalf("transition drop must wait for a fresh video boundary")
	}
	if state.WaitingForAudioSync || !state.WaitingAudioSince.IsZero() {
		t.Fatalf("transition drop must clear audio sync wait state")
	}
	if state.Ctx != nil || state.File != nil {
		t.Fatalf("segment resources must be closed after drop")
	}
	if state.StartPTS != 0 || state.FirstPTS != 0 || state.LastPTS != 0 {
		t.Fatalf("segment timing state must reset after drop")
	}
	if state.SegmentVideoPkts != 0 || state.SegmentAudioPkts != 0 || state.SegmentFirstVideoWritten {
		t.Fatalf("segment counters and video start flags must reset after drop")
	}
	for _, line := range state.LivePlaylist {
		if strings.HasPrefix(line, "#EXTINF:") {
			t.Fatalf("dropped transition segment must not publish playlist entries, got %v", state.LivePlaylist)
		}
	}
}

func TestCloseCurrentSegmentDropsShortNonEmptySegment(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 46.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 0.5, false)
	state.PendingAudio = map[int][]*astiav.Packet{
		1: {newLifecycleTestPacket(t, []byte{0x01})},
	}
	state.PendingAudioTB = map[int]astiav.Rational{
		1: astiav.NewRational(1, 90000),
	}
	state.PendingVideo = map[int][]*astiav.Packet{
		2: {newLifecycleTestPacket(t, []byte{0x02})},
	}
	state.PendingVideoTB = map[int]astiav.Rational{
		2: astiav.NewRational(1, 90000),
	}
	state.PendingVideoAt = map[int][]time.Time{
		2: {time.Now()},
	}
	state.PendingVideoSignature = map[int][]string{
		2: {"v:27:1920:1080:77"},
	}
	state.AudioPacketSeenAt = map[int]time.Time{1: time.Now()}

	CloseCurrentSegment(state, sc, 46.5)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("short non-empty segment must remove temp file, err=%v", err)
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0", state.CompletedSegments)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("short non-empty segment must arm discontinuity")
	}
	if state.PendingAudio != nil || state.PendingAudioTB != nil || state.PendingVideo != nil || state.PendingVideoTB != nil || state.PendingVideoAt != nil || state.PendingVideoSignature != nil {
		t.Fatalf("rejected segment must clear pending audio/video buffers")
	}
	if state.AudioPacketSeenAt != nil {
		t.Fatalf("rejected segment must clear packet freshness state")
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0", len(entries))
	}

	if playlist, ok := GlobalLivePlaylistStore.Load(sc.StreamUID); ok && strings.Contains(playlist, "#EXTINF:0.500,") {
		t.Fatalf("playlist must not include dropped short segment, got:\n%s", playlist)
	}
}

func TestCloseCurrentSegmentDropsShortDirtyRecoveryTail(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, true, 146.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 0.5, true)
	state.LastCorruptInputAt = time.Now()
	state.LastCorruptInputSeverity = CorruptInputSeverityMedium

	CloseCurrentSegment(state, sc, 146.5)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("short dirty recovery tail must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("short dirty recovery tail must not publish final file, err=%v", err)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("short dirty recovery tail must arm discontinuity")
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 after short dirty recovery drop", state.CompletedSegments)
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 after short dirty recovery drop", len(entries))
	}
}

func TestCloseCurrentSegmentDropsAVSplitShortRecoveryTailLogsRemovalAtInfo(t *testing.T) {
	prevLevel := logging.GetLevel()
	logging.SetLevel(logging.LevelInfo)
	t.Cleanup(func() {
		logging.SetLevel(prevLevel)
	})

	prevOutput := log.Writer()
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() {
		log.SetOutput(prevOutput)
	})

	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, true, 150.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 0.84, true)
	state.AudioSyncSuppressedUntil = time.Now().Add(30 * time.Second)
	state.SegmentEndedByAVSplit = true

	CloseCurrentSegment(state, sc, 150.84)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("A/V split short recovery tail must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("A/V split short recovery tail must not publish final file, err=%v", err)
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 after A/V split short recovery drop", state.CompletedSegments)
	}
	got := logBuf.String()
	if !strings.Contains(got, "HLS discarded segment removed") ||
		!strings.Contains(got, "A/V split during short recovery tail") {
		t.Fatalf("A/V split short recovery tail must log removal at info, got %q", got)
	}
	if strings.Contains(got, " WARNING ") {
		t.Fatalf("A/V split short recovery tail removal must not be warn, got %q", got)
	}
}

func TestCloseCurrentSegmentDropsAudioTailEndSkew(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, true, 180.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, true)
	state.SegmentFirstVideo = 180.0
	state.SegmentLastVideo = 180.04
	state.SegmentFirstAudio = 180.04
	state.SegmentLastAudio = 182.04
	state.LastPTS = 182.04

	CloseCurrentSegment(state, sc, 0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("audio-tail-skewed segment must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("audio-tail-skewed segment must not publish final file, err=%v", err)
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 after audio-tail skew drop", state.CompletedSegments)
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 after audio-tail skew drop", len(entries))
	}
}

func TestCloseCurrentSegmentDropsVideoOnlySegmentWhenAudioExpectationRequired(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, audioInputIdx := startLifecycleTestSegment(t, sc, true, 48.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentAudioExpectation = map[int]SegmentAudioExpectation{
		audioInputIdx: SegmentAudioExpectationRequired,
	}

	CloseCurrentSegment(state, sc, 52.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("dropped required-audio segment must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("dropped required-audio segment must not publish final file, err=%v", err)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("dropping required-audio video-only segment must arm discontinuity")
	}
	if state.NeedInputReconnect || state.NeedInputReconnectInfo != "" {
		t.Fatalf("required-audio drop must stay soft, got reconnect=%t info=%q", state.NeedInputReconnect, state.NeedInputReconnectInfo)
	}
}

func TestCloseCurrentSegmentDropsAudioDeclaredRecoveryBeforeVideoOnlyFallback(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, audioInputIdx := startLifecycleTestSegment(t, sc, true, 68.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.PendingDiscontinuity = true
	state.SegmentAudioExpectation = map[int]SegmentAudioExpectation{
		audioInputIdx: SegmentAudioExpectationRequired,
	}

	CloseCurrentSegment(state, sc, 72.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("audio-declared recovery segment must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("audio-declared recovery segment must not publish final file, err=%v", err)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("dropping audio-declared recovery segment must keep discontinuity armed")
	}
	if state.AudioSyncSuppressedUntil.IsZero() || !state.AudioSyncSuppressedUntil.After(time.Now()) {
		t.Fatalf("dropping audio-declared recovery segment must suppress audio for next segment, got %s",
			state.AudioSyncSuppressedUntil.Format(time.RFC3339Nano))
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 before video-only fallback segment", state.CompletedSegments)
	}
}

func TestCloseCurrentSegmentKeepsSuppressedRequiredAudioVideoOnlySegment(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 76.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.PendingDiscontinuity = true
	state.AudioSyncSuppressedUntil = time.Now().Add(30 * time.Second)
	state.SegmentAudioExpectation = map[int]SegmentAudioExpectation{
		3: SegmentAudioExpectationRequired,
	}

	CloseCurrentSegment(state, sc, 80.0)

	finalPath := strings.TrimSuffix(tmpPath, tmpSuffix)
	if _, err := os.Stat(finalPath); err != nil {
		t.Fatalf("suppressed required-audio video-only segment must be finalized, err=%v", err)
	}
	if state.CompletedSegments != 1 {
		t.Fatalf("CompletedSegments = %d, want 1", state.CompletedSegments)
	}
	if state.PendingDiscontinuity {
		t.Fatalf("pending discontinuity must clear after suppressed video-only publish")
	}
	if state.NeedInputReconnect || state.NeedInputReconnectInfo != "" {
		t.Fatalf("suppressed video-only publish must not request reconnect, got reconnect=%t info=%q", state.NeedInputReconnect, state.NeedInputReconnectInfo)
	}
}

func TestCloseCurrentSegmentDropsVideoOnlySegmentWhenPostMismatchRecoveryGuardActive(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 58.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.PostMismatchRecoveryGuard = true

	CloseCurrentSegment(state, sc, 62.0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("dropped strict-recovery video-only segment must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("dropped strict-recovery video-only segment must not publish final file, err=%v", err)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("dropping strict-recovery video-only segment must arm discontinuity")
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 after strict-recovery drop", state.CompletedSegments)
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 after strict-recovery drop", len(entries))
	}
}

func TestCloseCurrentSegmentKeepsVideoOnlySegmentWhenAudioExpectationOptional(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, audioInputIdx := startLifecycleTestSegment(t, sc, true, 60.0)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)
	state.SegmentAudioExpectation = map[int]SegmentAudioExpectation{
		audioInputIdx: SegmentAudioExpectationOptional,
	}

	CloseCurrentSegment(state, sc, 64.0)

	finalPath := strings.TrimSuffix(tmpPath, tmpSuffix)
	if _, err := os.Stat(finalPath); err != nil {
		t.Fatalf("optional-audio video-only segment must be finalized, err=%v", err)
	}
	if state.CompletedSegments != 1 {
		t.Fatalf("CompletedSegments = %d, want 1", state.CompletedSegments)
	}
	if state.PendingDiscontinuity {
		t.Fatalf("optional-audio video-only segment must not arm discontinuity")
	}
	if state.NeedInputReconnect || state.NeedInputReconnectInfo != "" {
		t.Fatalf("optional-audio video-only segment must not request reconnect, got reconnect=%t info=%q", state.NeedInputReconnect, state.NeedInputReconnectInfo)
	}
}

func TestCloseCurrentSegmentDropsDirtyRecoveryWallclockMismatch(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, true, 170.633333)
	tmpPath := state.TmpPath
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 11.855, true)
	state.PendingDiscontinuity = true
	state.SegmentStartTime = time.Now().Add(-22 * time.Second)
	state.FirstPTS = 170.633333
	state.LastPTS = 182.488333
	state.StartPTS = state.FirstPTS

	CloseCurrentSegment(state, sc, 0)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("dirty recovery wall-clock mismatch must remove temp file, err=%v", err)
	}
	if _, err := os.Stat(strings.TrimSuffix(tmpPath, tmpSuffix)); !os.IsNotExist(err) {
		t.Fatalf("dirty recovery wall-clock mismatch must not publish final file, err=%v", err)
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("dirty recovery wall-clock drop must keep discontinuity armed")
	}
	if state.CompletedSegments != 0 {
		t.Fatalf("CompletedSegments = %d, want 0 after dirty recovery wall-clock drop", state.CompletedSegments)
	}
	if state.PreferWallclockVideoTS {
		t.Fatalf("dirty recovery wall-clock drop must not enable wall-clock salvage mode")
	}

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 0 {
		t.Fatalf("archive entries = %d, want 0 after dirty recovery wall-clock drop", len(entries))
	}
}

func TestAbortCurrentSegmentClearsPendingBuffersAndMarksDiscontinuity(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), true)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 50.0)
	tmpPath := state.TmpPath

	state.PendingAudio = map[int][]*astiav.Packet{
		1: {newLifecycleTestPacket(t, []byte{0x01})},
	}
	state.PendingAudioTB = map[int]astiav.Rational{
		1: astiav.NewRational(1, 90000),
	}
	state.PendingVideo = map[int][]*astiav.Packet{
		1: {newLifecycleTestPacket(t, []byte{0x02})},
	}
	state.PendingVideoTB = map[int]astiav.Rational{
		1: astiav.NewRational(1, 90000),
	}
	state.PendingVideoAt = map[int][]time.Time{
		1: {time.Now()},
	}
	state.PendingVideoSignature = map[int][]string{
		1: {"v:27:1920:1080:77"},
	}
	state.AudioPacketSeenAt = map[int]time.Time{1: time.Now()}
	state.NoTSVideoLastWall = map[int]time.Time{1: time.Now()}
	state.NoTSVideoLastBase = map[int]int64{1: 90}
	state.NoTSVideoLastLog = map[int]time.Time{1: time.Now()}
	state.LastParamHash = map[int]uint64{1: 123}
	state.LastVideoSec = 52
	state.LastAudioSec = 51
	state.AVSyncOffsetSec = 0.5
	state.AVSyncReady = true
	state.WaitingForAudioSync = true
	state.WaitingAudioSince = time.Now()
	state.WaitingForKeyframe = true
	state.WaitingKeyframeSince = time.Now()
	state.PendingKeyPTS = 50.5
	state.VideoTimeShiftSec = 0.7
	state.VideoConfigWaitSince = time.Now()
	state.StartupWaitSince = time.Now()
	state.LastStartupWarn = time.Now()
	state.SegmentVideoPkts = 3
	state.SegmentAudioPkts = 2
	state.SegmentFirstVideo = 50
	state.SegmentLastVideo = 52
	state.SegmentFirstAudio = 50
	state.SegmentLastAudio = 51
	state.AudioTransitionBaseAudioSignature = "a:base"
	state.AudioTransitionBaseVideoSignature = "v:base"
	state.AudioTransitionTargetAudioSignature = "a:target"
	state.AudioTransitionTargetVideoSignature = "v:target"
	state.NeedInputReconnect = true
	state.NeedInputReconnectInfo = "stale invalid av"
	state.Timeline = map[int]*TimelineState{
		0: {
			Init: true,
		},
	}

	AbortCurrentSegment(state)

	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("aborted segment temp file must be removed, err=%v", err)
	}
	if state.Ctx != nil || state.File != nil {
		t.Fatalf("segment resources must be closed after abort")
	}
	if state.PendingAudio != nil || state.PendingVideo != nil {
		t.Fatalf("pending packet buffers must be released")
	}
	if state.PendingAudioTB != nil || state.PendingVideoTB != nil || state.PendingVideoAt != nil || state.PendingVideoSignature != nil {
		t.Fatalf("pending packet metadata must be cleared")
	}
	if state.AudioPacketSeenAt != nil || state.NoTSVideoLastWall != nil || state.NoTSVideoLastBase != nil || state.NoTSVideoLastLog != nil {
		t.Fatalf("packet freshness state must be cleared")
	}
	if state.LastParamHash != nil {
		t.Fatalf("last parameter hash cache must be cleared")
	}
	if state.StreamMap != nil || state.OutStreamMedia != nil {
		t.Fatalf("stream maps must be cleared after abort")
	}
	if state.FirstPTS != 0 || state.LastPTS != 0 || state.LastPtsUnits != nil || state.LastMuxerDts != nil || state.LastMuxerPts != nil {
		t.Fatalf("muxer timing state must be cleared after abort")
	}
	if state.LastVideoSec != 0 || state.LastAudioSec != 0 || state.AVSyncOffsetSec != 0 || state.AVSyncReady {
		t.Fatalf("A/V runtime state must reset after abort")
	}
	if state.WaitingForAudioSync || !state.WaitingAudioSince.IsZero() || state.WaitingForKeyframe || !state.WaitingKeyframeSince.IsZero() {
		t.Fatalf("wait state must reset after abort")
	}
	if state.PendingKeyPTS != 0 || state.VideoTimeShiftSec != 0 || !state.VideoConfigWaitSince.IsZero() {
		t.Fatalf("segment start wait fields must reset after abort")
	}
	if !state.StartupWaitSince.IsZero() || !state.LastStartupWarn.IsZero() || state.MuxWriteErrStreak != 0 || !state.LastMuxWriteErrLog.IsZero() {
		t.Fatalf("startup and mux error state must reset after abort")
	}
	if state.SegmentVideoPkts != 0 || state.SegmentAudioPkts != 0 || state.SegmentFirstVideo != 0 || state.SegmentLastVideo != 0 || state.SegmentFirstAudio != 0 || state.SegmentLastAudio != 0 {
		t.Fatalf("segment counters must reset after abort")
	}
	if state.AudioTransitionBaseAudioSignature != "" || state.AudioTransitionBaseVideoSignature != "" || state.AudioTransitionTargetAudioSignature != "" || state.AudioTransitionTargetVideoSignature != "" {
		t.Fatalf("audio transition sequence must clear after abort")
	}
	if state.NeedInputReconnect || state.NeedInputReconnectInfo != "" {
		t.Fatalf("invalid A/V reconnect request must clear after abort")
	}
	if !state.PendingDiscontinuity {
		t.Fatalf("abort must arm discontinuity for the next segment")
	}
	if tl := state.Timeline[0]; tl == nil || !tl.DiscActive || tl.LastOutDelta != 1 {
		t.Fatalf("timeline discontinuity must be marked, got %+v", tl)
	}
	if _, err := os.Stat(filepath.Join(sc.OutputDir, "index.m3u8")); !os.IsNotExist(err) {
		t.Fatalf("abort must not publish playlist file, err=%v", err)
	}
}

func TestCloseCurrentSegmentPersistsStableArchiveIntervalFromDuration(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	state, _, _ := startLifecycleTestSegment(t, sc, false, 140.0)
	writeLifecycleSegmentPayload(t, state)
	seedSegmentForSuccessfulClose(state, 4.0, false)

	// Force observed write activity to look short, while media duration is 4s.
	// Stable archive timeline must keep interval length equal to playable duration.
	state.LastWriteTime = state.SegmentStartTime.Add(1500 * time.Millisecond)

	CloseCurrentSegment(state, sc, 144.0)

	entries := loadArchiveEntries(t, state, sc)
	if len(entries) != 1 {
		t.Fatalf("archive entries = %d, want 1", len(entries))
	}
	entry := entries[0]
	if entry.DurationMS != 4000 {
		t.Fatalf("duration_ms = %d, want 4000", entry.DurationMS)
	}

	expectedEnd := entry.StartTime.Add(4 * time.Second)
	tolerance := 250 * time.Millisecond
	if entry.EndTime.Before(expectedEnd.Add(-tolerance)) || entry.EndTime.After(expectedEnd.Add(tolerance)) {
		t.Fatalf("archive end_time = %s, want ~= %s", entry.EndTime.Format(time.RFC3339Nano), expectedEnd.Format(time.RFC3339Nano))
	}
}

func TestNormalizeArchiveObservedStartPrefersSegmentStart(t *testing.T) {
	segmentStart := time.Date(2026, 4, 30, 9, 0, 10, 0, time.UTC)
	fallback := segmentStart.Add(30 * time.Second)

	got := normalizeArchiveObservedStart(segmentStart, fallback, 4000)
	if !got.Equal(segmentStart) {
		t.Fatalf("observed start = %s, want segment start %s",
			got.Format(time.RFC3339Nano),
			segmentStart.Format(time.RFC3339Nano))
	}
}

func TestResolveStableArchiveIntervalClampsRollbackToPreviousEnd(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)
	idx, err := archiveindex.Acquire(sc.OutputDir)
	if err != nil {
		t.Fatalf("archiveindex.Acquire() failed: %v", err)
	}
	t.Cleanup(func() {
		if releaseErr := archiveindex.Release(sc.OutputDir); releaseErr != nil {
			t.Fatalf("archiveindex.Release() failed: %v", releaseErr)
		}
	})

	prevStart := time.Date(2026, 4, 30, 9, 0, 0, 0, time.UTC)
	prevEnd := prevStart.Add(10 * time.Second)
	if _, err := idx.InsertSegmentLocal(nil, archiveindex.SegmentInsert{
		StartTime:     prevStart,
		EndTime:       prevEnd,
		DurationMS:    10000,
		Discontinuity: false,
		RelativePath:  "2026/04/30/09/segment_2026-04-30_09-00-00.ts",
		SizeBytes:     2048,
		StorageState:  "local",
	}); err != nil {
		t.Fatalf("InsertSegmentLocal() failed: %v", err)
	}

	observedStart := prevEnd.Add(-6 * time.Second)
	gotStart, gotEnd, gapApplied := resolveStableArchiveInterval(idx, &SegmentState{}, observedStart, 4000)
	if gapApplied {
		t.Fatalf("gapApplied = true, want false for rollback clamp")
	}
	if !gotStart.Equal(prevEnd) {
		t.Fatalf("start = %s, want previous end %s", gotStart.Format(time.RFC3339Nano), prevEnd.Format(time.RFC3339Nano))
	}
	if wantEnd := prevEnd.Add(4 * time.Second); !gotEnd.Equal(wantEnd) {
		t.Fatalf("end = %s, want %s", gotEnd.Format(time.RFC3339Nano), wantEnd.Format(time.RFC3339Nano))
	}
}

func TestCloseCurrentSegmentPersistsArchiveIntervalMonotonicAfterFastPublish(t *testing.T) {
	sc := newLifecycleTestConfig(t, t.Name(), false)

	first, _, _ := startLifecycleTestSegment(t, sc, false, 200.0)
	writeLifecycleSegmentPayload(t, first)
	seedSegmentForSuccessfulClose(first, 4.0, false)
	CloseCurrentSegment(first, sc, 204.0)

	entries := loadArchiveEntries(t, first, sc)
	if len(entries) != 1 {
		t.Fatalf("archive entries after first close = %d, want 1", len(entries))
	}
	firstEnd := entries[0].EndTime

	second, _, _ := startLifecycleTestSegment(t, sc, false, 204.0)
	secondFinal := strings.TrimSuffix(second.TmpPath, tmpSuffix)
	secondFinal = strings.TrimSuffix(secondFinal, ".ts") + "_second.ts"
	secondTmp := secondFinal + tmpSuffix
	if err := os.Rename(second.TmpPath, secondTmp); err != nil {
		t.Fatalf("rename second tmp segment failed: %v", err)
	}
	second.TmpPath = secondTmp
	writeLifecycleSegmentPayload(t, second)
	seedSegmentForSuccessfulClose(second, 4.0, false)
	second.SegmentStartTime = firstEnd.Add(5 * time.Second)
	second.LastWriteTime = second.SegmentStartTime.Add(2 * time.Second)
	CloseCurrentSegment(second, sc, 208.0)

	entries = loadArchiveEntries(t, second, sc)
	if len(entries) != 2 {
		t.Fatalf("archive entries after second close = %d, want 2", len(entries))
	}
	secondRec := entries[1]

	if secondRec.StartTime.Before(firstEnd) {
		t.Fatalf("second archive start_time = %s, want >= previous end %s",
			secondRec.StartTime.Format(time.RFC3339Nano),
			firstEnd.Format(time.RFC3339Nano))
	}
	secondSpan := secondRec.EndTime.Sub(secondRec.StartTime)
	if secondSpan < 3750*time.Millisecond || secondSpan > 4250*time.Millisecond {
		t.Fatalf("second archive interval = %s, want ~= 4s", secondSpan)
	}
}
