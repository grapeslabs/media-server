package packet

import (
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func releasePendingPackets(segState *hlswriter.SegmentState) {
	if segState == nil {
		return
	}
	for _, list := range segState.PendingAudio {
		for _, pkt := range list {
			if pkt == nil {
				continue
			}
			pkt.Unref()
			pkt.Free()
		}
	}
	for _, list := range segState.PendingVideo {
		for _, pkt := range list {
			if pkt == nil {
				continue
			}
			pkt.Unref()
			pkt.Free()
		}
	}
	segState.PendingAudio = nil
	segState.PendingVideo = nil
}

func TestHandleWritePacketStartupPhaseBuffersAudioDuringKeyframeGate(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	audioIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeAudio {
			audioIdx = idx
			break
		}
	}
	if audioIdx < 0 {
		t.Fatalf("audio stream not found")
	}

	segState := &hlswriter.SegmentState{WaitingForKeyframe: true}
	defer releasePendingPackets(segState)

	rt := &testRuntime{
		running:  true,
		sc:       &config.StreamConfig{StreamUID: "uid_startup_phase", SegmentDuration: 10},
		segState: segState,
		streams:  streams,
	}

	pkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	pkt.SetPts(90000)
	pkt.SetDts(90000)
	pkt.SetDuration(1920)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	handled, _, _, _ := handleWritePacketStartupPhase(
		pkt,
		streams[audioIdx],
		rt,
		segState,
		rt.sc,
		streams,
		false,
		true,
		true,
		false,
		time.Now(),
	)
	if !handled {
		t.Fatalf("expected audio packet to be handled while waiting for keyframe")
	}
	if len(segState.PendingAudio[audioIdx]) != 1 {
		t.Fatalf("expected one buffered pending audio packet, got %d", len(segState.PendingAudio[audioIdx]))
	}
}

func TestHandleWritePacketStartupPhaseIgnoresAudioWhileSuppressed(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	audioIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeAudio {
			audioIdx = idx
			break
		}
	}
	if audioIdx < 0 {
		t.Fatalf("audio stream not found")
	}

	segState := &hlswriter.SegmentState{
		AudioSyncSuppressedUntil: time.Now().Add(20 * time.Second),
	}
	defer releasePendingPackets(segState)

	rt := &testRuntime{
		running:  true,
		sc:       &config.StreamConfig{StreamUID: "uid_suppressed_audio_ignore", SegmentDuration: 10},
		segState: segState,
		streams:  streams,
	}

	pkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	pkt.SetPts(90000)
	pkt.SetDts(90000)
	pkt.SetDuration(1920)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	handled, _, _, _ := handleWritePacketStartupPhase(
		pkt,
		streams[audioIdx],
		rt,
		segState,
		rt.sc,
		streams,
		false,
		true,
		false,
		false,
		time.Now(),
	)
	if !handled {
		t.Fatalf("expected audio packet to be handled during suppression window")
	}
	if segState.PendingAudio == nil || len(segState.PendingAudio[audioIdx]) != 1 {
		t.Fatalf("suppressed audio must be buffered so it can rejoin the next segment")
	}
	if segState.AudioSyncSuppressedUntil.IsZero() || !segState.AudioSyncSuppressedUntil.After(time.Now()) {
		t.Fatalf("audio suppression window must remain active")
	}
}

func TestHandleAudioRejoinForActiveVideoOnlySegmentBuffersAudioForNextBoundary(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		if ss == nil {
			continue
		}
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}

	segState := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{
		StreamUID:       "uid_audio_rejoin",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	if err := hlswriter.StartNewSegment(10.0, map[int]*astiav.Stream{
		videoIdx: streams[videoIdx].InputStream,
	}, sc, segState); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	segState.SegmentVideoPkts = 1
	segState.SegmentFirstVideo = 10.0
	segState.SegmentLastVideo = 12.0
	segState.LastVideoSec = 12.0

	pkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	pkt.SetPts(1080000)
	pkt.SetDts(1080000)
	pkt.SetDuration(1920)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()
	defer releasePendingPackets(segState)

	if !handleAudioRejoinForActiveVideoOnlySegment(pkt, streams[audioIdx], segState, sc, true, time.Now()) {
		t.Fatalf("expected active video-only segment to handle audio rejoin")
	}
	if segState.Ctx != nil {
		t.Fatalf("active video-only segment must be closed before audio rejoin")
	}
	if got := len(segState.PendingAudio[audioIdx]); got != 1 {
		t.Fatalf("pending audio packets = %d, want 1", got)
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("audio rejoin must arm discontinuity for the next segment")
	}
	if !segState.WaitingForKeyframe || segState.WaitingKeyframeSince.IsZero() {
		t.Fatalf("audio rejoin must wait for the next video boundary")
	}
	if segState.LastAudioSec != 0 {
		t.Fatalf("unpublished rejoin audio must not update LastAudioSec, got %.3f", segState.LastAudioSec)
	}
}

func TestHandleAudioRejoinAbortsShortActiveVideoOnlySegment(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}

	segState := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{
		StreamUID:       "uid_audio_rejoin_short_abort",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	if err := hlswriter.StartNewSegment(10.0, map[int]*astiav.Stream{
		videoIdx: streams[videoIdx].InputStream,
	}, sc, segState); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	segState.SegmentVideoPkts = 1
	segState.SegmentFirstVideo = 10.0
	segState.SegmentLastVideo = 10.04
	segState.LastVideoSec = 10.04

	pkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	pkt.SetPts(904000)
	pkt.SetDts(904000)
	pkt.SetDuration(1920)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()
	defer releasePendingPackets(segState)

	if !handleAudioRejoinForActiveVideoOnlySegment(pkt, streams[audioIdx], segState, sc, true, time.Now()) {
		t.Fatalf("expected active video-only segment to handle audio rejoin")
	}
	if segState.Ctx != nil {
		t.Fatalf("short active video-only segment must be aborted before audio rejoin")
	}
	if got := len(segState.PendingAudio[audioIdx]); got != 1 {
		t.Fatalf("pending audio packets = %d, want 1", got)
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("audio rejoin abort must arm discontinuity")
	}
	if !segState.WaitingForKeyframe || segState.WaitingKeyframeSince.IsZero() {
		t.Fatalf("audio rejoin abort must wait for the next video boundary")
	}
}

func TestRepeatedShortAudioRejoinAbortRequestsHardReconnect(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}

	segState := &hlswriter.SegmentState{}
	defer releasePendingPackets(segState)
	sc := &config.StreamConfig{
		StreamUID:       "uid_audio_rejoin_short_loop",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}

	for attempt := 1; attempt <= 3; attempt++ {
		start := 10.0 + float64(attempt)
		if err := hlswriter.StartNewSegment(start, map[int]*astiav.Stream{
			videoIdx: streams[videoIdx].InputStream,
		}, sc, segState); err != nil {
			t.Fatalf("StartNewSegment() attempt=%d failed: %v", attempt, err)
		}
		segState.SegmentVideoPkts = 1
		segState.SegmentFirstVideo = start
		segState.SegmentLastVideo = start + 0.04
		segState.LastVideoSec = start + 0.04

		pkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
		pkt.SetPts(int64((start + 0.04) * 90000))
		pkt.SetDts(pkt.Pts())
		pkt.SetDuration(1920)

		if !handleAudioRejoinForActiveVideoOnlySegment(pkt, streams[audioIdx], segState, sc, true, time.Now()) {
			pkt.Unref()
			pkt.Free()
			t.Fatalf("attempt=%d expected short audio rejoin to be handled", attempt)
		}
		pkt.Unref()
		pkt.Free()

		if segState.Ctx != nil {
			t.Fatalf("attempt=%d short video-only segment must be aborted", attempt)
		}
		if attempt < 3 && segState.NeedInputHardReconnect {
			t.Fatalf("attempt=%d hard reconnect requested too early: %s", attempt, segState.NeedInputHardReconnectInfo)
		}
		releasePendingPackets(segState)
	}

	if !segState.NeedInputHardReconnect {
		t.Fatalf("repeated short audio rejoin aborts must request hard reconnect")
	}
	if segState.NeedInputHardReconnectInfo == "" {
		t.Fatalf("hard reconnect reason must be recorded")
	}
}

func TestShouldBufferRotatingAudioAheadForNextSegment(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	audioIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeAudio {
			audioIdx = idx
			break
		}
	}
	if audioIdx < 0 {
		t.Fatalf("audio stream not found")
	}

	segState := &hlswriter.SegmentState{
		RotationReq:      true,
		Ctx:              astiav.AllocFormatContext(),
		SegmentVideoPkts: 250,
		SegmentLastVideo: 10.0,
	}
	if segState.Ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer segState.Ctx.Free()

	pkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	pkt.SetPts(981000)
	pkt.SetDts(981000)
	pkt.SetDuration(1920)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	if !shouldBufferRotatingAudioForNextSegment(segState, streams[audioIdx], pkt, 1, 90000) {
		t.Fatalf("audio that is 0.9s ahead while rotation is pending must be buffered for the next segment")
	}
}

func TestShouldNotBufferRotatingAudioInsideCurrentVideoBoundary(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	audioIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeAudio {
			audioIdx = idx
			break
		}
	}
	if audioIdx < 0 {
		t.Fatalf("audio stream not found")
	}

	segState := &hlswriter.SegmentState{
		RotationReq:      true,
		Ctx:              astiav.AllocFormatContext(),
		SegmentVideoPkts: 250,
		SegmentLastVideo: 10.0,
	}
	if segState.Ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer segState.Ctx.Free()

	pkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC})
	pkt.SetPts(918000)
	pkt.SetDts(918000)
	pkt.SetDuration(1920)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	if shouldBufferRotatingAudioForNextSegment(segState, streams[audioIdx], pkt, 1, 90000) {
		t.Fatalf("audio inside the active video boundary must stay in the current segment")
	}
}

func TestCloseActiveSegmentForVideoAudioLeadKeepsBoundaryVideoForRestart(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx := -1
	audioIdx := -1
	for idx, ss := range streams {
		if ss == nil {
			continue
		}
		switch ss.CachedMediaType {
		case astiav.MediaTypeVideo:
			videoIdx = idx
		case astiav.MediaTypeAudio:
			audioIdx = idx
		}
	}
	if videoIdx < 0 || audioIdx < 0 {
		t.Fatalf("test streams are incomplete (video=%d audio=%d)", videoIdx, audioIdx)
	}

	segState := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{
		StreamUID:       "uid_video_lead_split",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	if err := hlswriter.StartNewSegment(10.0, map[int]*astiav.Stream{
		videoIdx: streams[videoIdx].InputStream,
		audioIdx: streams[audioIdx].InputStream,
	}, sc, segState); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
	segState.SegmentAudioPkts = 1
	segState.SegmentLastAudio = 10.0

	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	pkt.SetPts(1080000)
	pkt.SetDts(1080000)
	pkt.SetDuration(3600)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()
	defer releasePendingPackets(segState)

	closeActiveSegmentForVideoAudioLead(segState, sc, 12.0, streams[videoIdx], pkt)

	if segState.Ctx != nil {
		t.Fatalf("active segment must be closed after video lead split")
	}
	if got := len(segState.PendingVideo[videoIdx]); got != 1 {
		t.Fatalf("pending video packets = %d, want 1", got)
	}
	if !segState.PendingDiscontinuity {
		t.Fatalf("video lead split must arm discontinuity")
	}
	if !segState.WaitingForKeyframe {
		t.Fatalf("video lead split must wait for a boundary restart")
	}
}

func TestHandleWritePacketDiscontinuityTransitionPolicyNoopWithoutNeed(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	videoIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			videoIdx = idx
			break
		}
	}
	if videoIdx < 0 {
		t.Fatalf("video stream not found")
	}

	segState := &hlswriter.SegmentState{}
	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	handled := handleWritePacketDiscontinuityTransitionPolicy(
		pkt,
		streams[videoIdx],
		segState,
		&config.StreamConfig{StreamUID: "uid_disc_noop"},
		true,
		false,
		true,
		true,
		false,
		false,
		0,
		0,
		false,
		0,
		time.Now(),
	)
	if handled {
		t.Fatalf("expected no-op when discontinuity is not requested")
	}
	if segState.PendingDiscontinuity {
		t.Fatalf("pending discontinuity must remain false")
	}
}

func TestHandleWritePacketSegmentLifecycleAndWriteStartsSegment(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	videoIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			videoIdx = idx
			break
		}
	}
	if videoIdx < 0 {
		t.Fatalf("video stream not found")
	}

	segState := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{
		StreamUID:       "uid_segment_phase",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	defer hlswriter.AbortCurrentSegment(segState)

	rt := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	pkt.SetPts(900000)
	pkt.SetDts(900000)
	pkt.SetDuration(3600)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	err := handleWritePacketSegmentLifecycleAndWrite(
		pkt,
		streams[videoIdx],
		rt,
		segState,
		sc,
		streams,
		true,
		true,
		true,
		10.0,
		900000,
		10.0,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if segState.Ctx == nil {
		t.Fatalf("expected segment mux context to be started")
	}
	if segState.SegmentVideoPkts == 0 {
		t.Fatalf("expected first video packet to be written")
	}
}
