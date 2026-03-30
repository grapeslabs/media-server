package stream

import (
	"strings"
	"testing"
	"videostream/internal/config"
	"videostream/internal/hls"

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

	segState := &hls.SegmentState{}
	runner := &StreamRunner{
		SC: &config.StreamConfig{
			StreamUID:       "uid_single_corrupt_packet",
			OutputDir:       t.TempDir(),
			SegmentDuration: 10,
		},
		SegState: segState,
		Streams:  streams,
		State:    StateRunning,
	}

	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x22,
	})
	pkt.SetPts(90000)
	pkt.SetDts(90000)
	pkt.SetDuration(3600)
	pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagCorrupt))
	_ = writePacket(pkt, video, runner)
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

	segState := &hls.SegmentState{}
	runner := &StreamRunner{
		SC: &config.StreamConfig{
			StreamUID:       "uid_repeated_corrupt_packets",
			OutputDir:       t.TempDir(),
			SegmentDuration: 10,
		},
		SegState: segState,
		Streams:  streams,
		State:    StateRunning,
	}

	for i := 0; i < 8; i++ {
		pkt := newPacketWithPayload(t, []byte{
			0x00, 0x00, 0x00, 0x01, 0x41, byte(0x80 + i), 0x22,
		})
		pts := int64((i + 1) * 90000)
		pkt.SetPts(pts)
		pkt.SetDts(pts)
		pkt.SetDuration(3600)
		pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagCorrupt))
		_ = writePacket(pkt, video, runner)
		pkt.Unref()
		pkt.Free()
	}

	if !segState.NeedInputReconnect {
		t.Fatalf("repeated corrupt packets must schedule reconnect")
	}
	if !strings.Contains(segState.NeedInputReconnectInfo, "repeated corrupt input packets") {
		t.Fatalf("unexpected reconnect reason: %q", segState.NeedInputReconnectInfo)
	}
	if segState.CorruptInputStreak != 8 {
		t.Fatalf("CorruptInputStreak = %d, want 8", segState.CorruptInputStreak)
	}
}
