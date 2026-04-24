package packet

import (
	"strings"
	"testing"
	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func TestWritePacketSingleCorruptPacketDoesNotScheduleReconnect(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var video *StreamState
	for _, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			video = ss
			break
		}
	}
	if video == nil {
		t.Fatalf("video stream not found")
	}

	segState := &hlswriter.SegmentState{}
	rt := &testRuntime{
		running: true,
		sc: &config.StreamConfig{
			StreamUID:       "uid_single_corrupt_packet",
			OutputDir:       t.TempDir(),
			SegmentDuration: 10,
		},
		segState: segState,
		streams:  streams,
	}

	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x22,
	})
	pkt.SetPts(90000)
	pkt.SetDts(90000)
	pkt.SetDuration(3600)
	pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagCorrupt))
	_ = WritePacket(pkt, video, rt)
	pkt.Unref()
	pkt.Free()

	if segState.NeedInputReconnect {
		t.Fatalf("single corrupt packet must not schedule reconnect")
	}
	if segState.CorruptInputStreak != 1 {
		t.Fatalf("CorruptInputStreak = %d, want 1", segState.CorruptInputStreak)
	}
}

func TestWritePacketRepeatedCorruptPacketsScheduleReconnect(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var video *StreamState
	for _, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			video = ss
			break
		}
	}
	if video == nil {
		t.Fatalf("video stream not found")
	}

	segState := &hlswriter.SegmentState{
		Ctx: astiav.AllocFormatContext(),
	}
	if segState.Ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer segState.Ctx.Free()
	rt := &testRuntime{
		running: true,
		sc: &config.StreamConfig{
			StreamUID:       "uid_repeated_corrupt_packets",
			OutputDir:       t.TempDir(),
			SegmentDuration: 10,
		},
		segState: segState,
		streams:  streams,
	}

	for i := 0; i < 4; i++ {
		pkt := newPacketWithPayload(t, []byte{
			0x00, 0x00, 0x00, 0x01, 0x41, byte(0x80 + i), 0x22,
		})
		pts := int64((i + 1) * 90000)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(3600)
		pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagCorrupt))
		_ = WritePacket(pkt, video, rt)
		pkt.Unref()
		pkt.Free()
	}

	if !segState.NeedInputReconnect {
		t.Fatalf("repeated corrupt packets must schedule reconnect")
	}
	if !strings.Contains(segState.NeedInputReconnectInfo, "repeated corrupt input packets") {
		t.Fatalf("unexpected reconnect reason: %q", segState.NeedInputReconnectInfo)
	}
	if !strings.Contains(segState.NeedInputReconnectInfo, "severity=medium") {
		t.Fatalf("reconnect reason must include medium severity, got: %q", segState.NeedInputReconnectInfo)
	}
	if !strings.Contains(segState.NeedInputReconnectInfo, "4/10s") {
		t.Fatalf("reconnect reason must include medium threshold 4/10s, got: %q", segState.NeedInputReconnectInfo)
	}
	if segState.CorruptInputStreak != 4 {
		t.Fatalf("CorruptInputStreak = %d, want 4", segState.CorruptInputStreak)
	}
}

func TestWritePacketCorruptVideoArmsDiscontinuityForBoundaryRecovery(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var video *StreamState
	for _, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			video = ss
			break
		}
	}
	if video == nil {
		t.Fatalf("video stream not found")
	}

	segState := &hlswriter.SegmentState{
		Ctx: astiav.AllocFormatContext(),
	}
	if segState.Ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer segState.Ctx.Free()

	rt := &testRuntime{
		running: true,
		sc: &config.StreamConfig{
			StreamUID:       "uid_corrupt_video_discontinuity_resync",
			OutputDir:       t.TempDir(),
			SegmentDuration: 10,
		},
		segState: segState,
		streams:  streams,
	}
	video.AdvanceIngestReadinessOnVideoPacket(true)
	if !video.IsIngestReady() {
		t.Fatalf("ingest readiness precondition must be ready")
	}

	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x22,
	})
	pkt.SetPts(90000)
	pkt.SetDts(90000)
	pkt.SetDuration(3600)
	pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagCorrupt))
	_ = WritePacket(pkt, video, rt)
	pkt.Unref()
	pkt.Free()

	if !segState.PendingDiscontinuity {
		t.Fatalf("corrupt video packet must arm discontinuity for boundary recovery")
	}
	if !segState.WaitingForKeyframe {
		t.Fatalf("corrupt video packet must re-arm keyframe wait state")
	}
	if segState.NeedInputReconnect {
		t.Fatalf("single corrupt packet must not schedule reconnect")
	}
	if video.IsIngestReady() {
		t.Fatalf("corrupt video packet must reset ingest readiness")
	}
}
