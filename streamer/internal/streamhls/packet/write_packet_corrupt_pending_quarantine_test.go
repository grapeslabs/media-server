package packet

import (
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func mustFindVideoStream(t *testing.T, streams map[int]*StreamState) (int, *StreamState) {
	t.Helper()
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			return idx, ss
		}
	}
	t.Fatal("video stream not found")
	return -1, nil
}

func newH264BoundaryPacketWithFlags(t *testing.T, pts int64, flags astiav.PacketFlags) *astiav.Packet {
	t.Helper()
	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	pkt.SetPts(pts)
	pkt.SetDts(pts)
	pkt.SetDuration(3600)
	pkt.SetFlags(flags)
	return pkt
}

func startPendingFlushTestSegment(t *testing.T, streams map[int]*StreamState, videoIdx int, sc *config.StreamConfig, segState *hlswriter.SegmentState) {
	t.Helper()
	inStreams := map[int]*astiav.Stream{
		videoIdx: streams[videoIdx].InputStream,
	}
	if err := hlswriter.StartNewSegment(10.0, inStreams, sc, segState); err != nil {
		t.Fatalf("StartNewSegment() failed: %v", err)
	}
}

func TestCorruptPendingQuarantineStartupPhaseDoesNotBufferCorruptVideo(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	videoIdx, video := mustFindVideoStream(t, streams)
	segState := &hlswriter.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       10.0,
		WaitingAudioSince:   time.Now().Add(-2 * time.Second),
	}
	defer releasePendingPackets(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_corrupt_pending_startup_phase",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	rt := &testRuntime{
		running:  true,
		sc:       sc,
		segState: segState,
		streams:  streams,
	}

	corrupt := newH264BoundaryPacketWithFlags(t, 900000, astiav.NewPacketFlags(astiav.PacketFlagKey|astiav.PacketFlagCorrupt))
	defer func() {
		corrupt.Unref()
		corrupt.Free()
	}()

	handled, _, _, _ := handleWritePacketStartupPhase(
		corrupt,
		video,
		rt,
		segState,
		sc,
		streams,
		true,
		true,
		true,
		true,
		time.Now(),
	)
	if !handled {
		t.Fatalf("corrupt startup video packet must be handled by startup phase")
	}
	if got := len(segState.PendingVideo[videoIdx]); got != 0 {
		t.Fatalf("corrupt startup packet must not be buffered into pending video, got %d", got)
	}
}

func TestCorruptPendingQuarantineFlushPendingVideoSkipsCorruptPackets(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	videoIdx, _ := mustFindVideoStream(t, streams)
	sc := &config.StreamConfig{
		StreamUID:       "uid_corrupt_pending_flush_only_corrupt",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	segState := &hlswriter.SegmentState{}
	defer releasePendingPackets(segState)
	defer hlswriter.AbortCurrentSegment(segState)
	startPendingFlushTestSegment(t, streams, videoIdx, sc, segState)

	corrupt := newH264BoundaryPacketWithFlags(t, 900000, astiav.NewPacketFlags(astiav.PacketFlagKey|astiav.PacketFlagCorrupt))
	segState.PendingVideo = map[int][]*astiav.Packet{
		videoIdx: {corrupt},
	}
	segState.PendingVideoTB = map[int]astiav.Rational{
		videoIdx: streams[videoIdx].CachedTimeBase,
	}
	segState.PendingVideoAt = map[int][]time.Time{
		videoIdx: {time.Now()},
	}

	flushPendingVideo(segState, streams, sc)

	if segState.SegmentVideoPkts != 0 {
		t.Fatalf("flush must skip corrupt pending video packets, got SegmentVideoPkts=%d", segState.SegmentVideoPkts)
	}
	if segState.SegmentFirstVideoWritten {
		t.Fatalf("flush must not record first video for corrupt-only pending list")
	}
}

func TestCorruptPendingQuarantineFlushPendingVideoWritesCleanAfterCorruptDrop(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	videoIdx, _ := mustFindVideoStream(t, streams)
	sc := &config.StreamConfig{
		StreamUID:       "uid_corrupt_pending_flush_mixed",
		OutputDir:       t.TempDir(),
		SegmentDuration: 10,
	}
	segState := &hlswriter.SegmentState{}
	defer releasePendingPackets(segState)
	defer hlswriter.AbortCurrentSegment(segState)
	startPendingFlushTestSegment(t, streams, videoIdx, sc, segState)

	corrupt := newH264BoundaryPacketWithFlags(t, 900000, astiav.NewPacketFlags(astiav.PacketFlagKey|astiav.PacketFlagCorrupt))
	clean := newH264BoundaryPacketWithFlags(t, 903600, astiav.NewPacketFlags(astiav.PacketFlagKey))
	segState.PendingVideo = map[int][]*astiav.Packet{
		videoIdx: {corrupt, clean},
	}
	segState.PendingVideoTB = map[int]astiav.Rational{
		videoIdx: streams[videoIdx].CachedTimeBase,
	}
	segState.PendingVideoAt = map[int][]time.Time{
		videoIdx: {time.Now(), time.Now().Add(40 * time.Millisecond)},
	}

	flushPendingVideo(segState, streams, sc)

	if segState.SegmentVideoPkts != 1 {
		t.Fatalf("flush must keep only clean pending video packet, got SegmentVideoPkts=%d", segState.SegmentVideoPkts)
	}
	if !segState.SegmentFirstVideoWritten || !segState.SegmentFirstVideoIsKey || !segState.SegmentFirstVideoHasParamSets {
		t.Fatalf("first written packet must be clean boundary video, got written=%t key=%t param_sets=%t",
			segState.SegmentFirstVideoWritten, segState.SegmentFirstVideoIsKey, segState.SegmentFirstVideoHasParamSets)
	}
}
