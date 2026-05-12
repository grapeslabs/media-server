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
	if segState.PendingAudio != nil {
		t.Fatalf("suppressed audio must not be buffered for immediate segment restart")
	}
	if segState.AudioSyncSuppressedUntil.IsZero() || !segState.AudioSyncSuppressedUntil.After(time.Now()) {
		t.Fatalf("audio suppression window must remain active")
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

func TestApplyWritePacketAVSyncPolicyRaisesNeedDiscontinuityOnLargeGap(t *testing.T) {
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

	segState := &hlswriter.SegmentState{
		Timeline: map[int]*hlswriter.TimelineState{
			videoIdx: {
				Init:         true,
				TimeBaseNum:  1,
				TimeBaseDen:  90000,
				LastInPts:    90000,
				LastOutPts:   90000,
				LastOutDelta: 9000,
			},
		},
	}

	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	pkt.SetPts(9000000)
	pkt.SetDts(9000000)
	pkt.SetDuration(9000)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	_, _, timingDiscontinuity, needDiscontinuity := applyWritePacketAVSyncPolicy(
		pkt,
		streams[videoIdx],
		segState,
		&config.StreamConfig{StreamUID: "uid_avsync_gap"},
		true,
		true,
		false,
		1,
		90000,
		time.Now(),
		false,
	)
	if !timingDiscontinuity {
		t.Fatalf("expected timing discontinuity on large timeline gap")
	}
	if !needDiscontinuity {
		t.Fatalf("expected discontinuity request to be raised on major video gap")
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
