package packet

import (
	"testing"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func newReconnectBoundaryVideoPacket(t *testing.T, pts, dts int64) *astiav.Packet {
	t.Helper()
	pkt := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	pkt.SetPts(pts)
	pkt.SetDts(dts)
	pkt.SetDuration(3600)
	return pkt
}

func newReconnectBoundaryState(t *testing.T, activatedAt time.Time) (*astiav.FormatContext, map[int]*StreamState, int, *hlswriter.SegmentState) {
	t.Helper()
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	streamIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			streamIdx = idx
			break
		}
	}
	if streamIdx < 0 {
		fc.Free()
		t.Fatalf("video stream not found")
	}
	segState := &hlswriter.SegmentState{
		Timeline: map[int]*hlswriter.TimelineState{
			streamIdx: {
				Init:            true,
				TimeBaseNum:     1,
				TimeBaseDen:     90000,
				LastInPts:       180000,
				LastOutPts:      180000,
				LastOutDelta:    3600,
				DiscActive:      true,
				DiscActivatedAt: activatedAt,
			},
		},
	}
	return fc, streams, streamIdx, segState
}

func TestReconnectBoundaryRecoveryHoldPreventsImmediateRecovery(t *testing.T) {
	activatedAt := time.Unix(7600, 0)
	fc, streams, streamIdx, segState := newReconnectBoundaryState(t, activatedAt)
	defer fc.Free()

	sc := &config.StreamConfig{StreamUID: "uid_recovery_hold_prevent_immediate"}
	tl := segState.Timeline[streamIdx]
	for i := 0; i < 20; i++ {
		base := tl.LastInPts + 3600
		pkt := newReconnectBoundaryVideoPacket(t, base, base)
		_, _, _, _ = applyWritePacketAVSyncPolicy(
			pkt,
			streams[streamIdx],
			segState,
			sc,
			true,
			true,
			false,
			1,
			90000,
			activatedAt.Add(2*time.Second+time.Duration(i)*10*time.Millisecond),
			false,
		)
		pkt.Unref()
		pkt.Free()
		if !tl.DiscActive {
			t.Fatalf("DiscActive = false at step %d, want true while hold window is not satisfied", i)
		}
	}
	if tl.DiscStablePackets != 20 {
		t.Fatalf("DiscStablePackets = %d, want 20 stable packets counted during hold", tl.DiscStablePackets)
	}
}

func TestReconnectBoundaryRecoveryHoldClearsAfterStableWindow(t *testing.T) {
	activatedAt := time.Unix(7700, 0)
	fc, streams, streamIdx, segState := newReconnectBoundaryState(t, activatedAt)
	defer fc.Free()

	sc := &config.StreamConfig{StreamUID: "uid_recovery_hold_clears_after_window"}
	tl := segState.Timeline[streamIdx]
	for i := 0; i < timeline_recovery_hold_packets; i++ {
		base := tl.LastInPts + 3600
		pkt := newReconnectBoundaryVideoPacket(t, base, base)
		_, _, _, _ = applyWritePacketAVSyncPolicy(
			pkt,
			streams[streamIdx],
			segState,
			sc,
			true,
			true,
			false,
			1,
			90000,
			activatedAt.Add(timeline_recovery_hold_min+100*time.Millisecond+time.Duration(i)*10*time.Millisecond),
			false,
		)
		pkt.Unref()
		pkt.Free()

		if i < timeline_recovery_hold_packets-1 && !tl.DiscActive {
			t.Fatalf("DiscActive = false at step %d before hold packet threshold", i)
		}
	}
	if tl.DiscActive {
		t.Fatalf("DiscActive = true, want false after stable packet and time hold thresholds are met")
	}
	if tl.DiscStablePackets != 0 {
		t.Fatalf("DiscStablePackets = %d, want 0 after recovery clear", tl.DiscStablePackets)
	}
}

func TestReconnectBoundaryPreventsNonMonotonicMux(t *testing.T) {
	activatedAt := time.Unix(7800, 0)
	fc, streams, streamIdx, segState := newReconnectBoundaryState(t, activatedAt)
	defer fc.Free()

	type sample struct {
		base int64
		now  time.Time
	}

	samples := []sample{
		// first packet after reconnect/timebase change
		{base: 4500, now: activatedAt.Add(2 * time.Second)},
		// backward input pts must still move forward
		{base: 2000, now: activatedAt.Add(2100 * time.Millisecond)},
		// no-timestamp fallback step must remain monotonic
		{base: -1, now: activatedAt.Add(2200 * time.Millisecond)},
		{base: 9000, now: activatedAt.Add(2300 * time.Millisecond)},
	}

	lastMuxDts := int64(0)
	lastMuxPts := int64(0)
	tl := segState.Timeline[streamIdx]
	for i, sample := range samples {
		pkt := newReconnectBoundaryVideoPacket(t, sample.base, sample.base)
		_, _, _, _ = applyWritePacketAVSyncPolicy(
			pkt,
			streams[streamIdx],
			segState,
			&config.StreamConfig{StreamUID: "uid_reconnect_boundary_monotonic_mux"},
			true,
			true,
			false,
			1,
			90000,
			sample.now,
			false,
		)
		pts, dts := normalizeMuxerTimestamps(pkt.Pts(), pkt.Dts(), lastMuxPts, lastMuxDts, true, 3600)
		if dts <= lastMuxDts {
			t.Fatalf("step=%d dts=%d last=%d: mux DTS must be strictly monotonic after reconnect", i, dts, lastMuxDts)
		}
		if pts < dts {
			t.Fatalf("step=%d pts=%d dts=%d: pts must stay >= dts", i, pts, dts)
		}
		if !tl.DiscActive {
			t.Fatalf("step=%d DiscActive = false, want true while recovery hold window is still active", i)
		}
		lastMuxDts = dts
		lastMuxPts = pts
		pkt.Unref()
		pkt.Free()
	}
}
