package packet

import (
	"strings"
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func findSeverityTestStreamByMedia(t *testing.T, streams map[int]*StreamState, media astiav.MediaType) *StreamState {
	t.Helper()
	for _, ss := range streams {
		if ss != nil && ss.CachedMediaType == media {
			return ss
		}
	}
	t.Fatalf("stream with media=%v not found", media)
	return nil
}

func newCorruptBoundarySeverityPacket(t *testing.T, seq int) *astiav.Packet {
	t.Helper()
	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	pts := int64((seq + 1) * 90000)
	pkt.SetPts(pts)
	pkt.SetDts(pts)
	pkt.SetDuration(3600)
	pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagKey | astiav.PacketFlagCorrupt))
	return pkt
}

func newCorruptNonBoundarySeverityPacket(t *testing.T, seq int) *astiav.Packet {
	t.Helper()
	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x41, byte(0x80 + seq), 0x22,
	})
	pts := int64((seq + 1) * 90000)
	pkt.SetPts(pts)
	pkt.SetDts(pts)
	pkt.SetDuration(3600)
	pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagCorrupt))
	return pkt
}

func newCorruptAudioSeverityPacket(t *testing.T, seq int) *astiav.Packet {
	t.Helper()
	pkt := newPacketWithPayload(t, []byte{
		0xFF, 0xF1, 0x4C, 0x80, 0x00, 0x1F, 0xFC,
	})
	pts := int64((seq + 1) * 90000)
	pkt.SetPts(pts)
	pkt.SetDts(pts)
	pkt.SetDuration(1920)
	pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagCorrupt))
	return pkt
}

func TestWritePacketCorruptBoundarySeverityMatrix(t *testing.T) {
	type severityCase struct {
		name           string
		streamDefs     []testStreamDef
		targetMedia    astiav.MediaType
		setupState     func(*testing.T, *hlswriter.SegmentState)
		packetFactory  func(*testing.T, int) *astiav.Packet
		reconnectAfter int
		severity       string
		threshold      string
	}

	cases := []severityCase{
		{
			name: "high: startup boundary corruption escalates at 2/5s",
			streamDefs: []testStreamDef{
				{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
				{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
			},
			targetMedia: astiav.MediaTypeVideo,
			setupState: func(_ *testing.T, segState *hlswriter.SegmentState) {
				segState.WaitingForAudioSync = true
				segState.WaitingAudioSince = time.Now().Add(-2 * time.Second)
				segState.PendingKeyPTS = 10.0
			},
			packetFactory:  newCorruptBoundarySeverityPacket,
			reconnectAfter: 2,
			severity:       "high",
			threshold:      "2/5s",
		},
		{
			name: "medium: non-boundary video corruption escalates at 4/10s",
			streamDefs: []testStreamDef{
				{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
			},
			targetMedia: astiav.MediaTypeVideo,
			setupState: func(t *testing.T, segState *hlswriter.SegmentState) {
				segState.Ctx = astiav.AllocFormatContext()
				if segState.Ctx == nil {
					t.Fatalf("AllocFormatContext() returned nil")
				}
			},
			packetFactory:  newCorruptNonBoundarySeverityPacket,
			reconnectAfter: 4,
			severity:       "medium",
			threshold:      "4/10s",
		},
		{
			name: "low: audio corruption keeps conservative baseline at 8/15s",
			streamDefs: []testStreamDef{
				{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
			},
			targetMedia:    astiav.MediaTypeAudio,
			packetFactory:  newCorruptAudioSeverityPacket,
			reconnectAfter: 8,
			severity:       "low",
			threshold:      "8/15s",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc, streams := makeTestStreams(t, tc.streamDefs)
			defer fc.Free()

			target := findSeverityTestStreamByMedia(t, streams, tc.targetMedia)
			segState := &hlswriter.SegmentState{}
			if tc.setupState != nil {
				tc.setupState(t, segState)
			}
			if segState.Ctx != nil {
				defer segState.Ctx.Free()
			}

			rt := &testRuntime{
				running: true,
				sc: &config.StreamConfig{
					StreamUID:       "uid_corrupt_boundary_severity_matrix",
					OutputDir:       t.TempDir(),
					SegmentDuration: 10,
				},
				segState: segState,
				streams:  streams,
			}

			for i := 0; i < tc.reconnectAfter-1; i++ {
				pkt := tc.packetFactory(t, i)
				_ = WritePacket(pkt, target, rt)
				pkt.Unref()
				pkt.Free()
			}
			if segState.NeedInputReconnect {
				t.Fatalf("reconnect must not be armed before threshold, reason=%q", segState.NeedInputReconnectInfo)
			}

			pkt := tc.packetFactory(t, tc.reconnectAfter-1)
			_ = WritePacket(pkt, target, rt)
			pkt.Unref()
			pkt.Free()

			if !segState.NeedInputReconnect {
				t.Fatalf("reconnect must arm at threshold=%s", tc.threshold)
			}
			if segState.CorruptInputStreak != tc.reconnectAfter {
				t.Fatalf("CorruptInputStreak=%d, want %d", segState.CorruptInputStreak, tc.reconnectAfter)
			}
			if !strings.Contains(segState.NeedInputReconnectInfo, "repeated corrupt input packets") {
				t.Fatalf("unexpected reconnect reason: %q", segState.NeedInputReconnectInfo)
			}
			if !strings.Contains(segState.NeedInputReconnectInfo, "severity="+tc.severity) {
				t.Fatalf("reconnect reason must include severity metadata, got: %q", segState.NeedInputReconnectInfo)
			}
			if !strings.Contains(segState.NeedInputReconnectInfo, tc.threshold) {
				t.Fatalf("reconnect reason must include threshold %s, got: %q", tc.threshold, segState.NeedInputReconnectInfo)
			}
		})
	}
}
