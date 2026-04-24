package streamrunner

import (
	"bytes"
	"errors"
	"testing"

	"github.com/asticode/go-astiav"
)

type stubBSFContext struct {
	sendCalls int
	recvCalls int
	recvErr   error
}

func (s *stubBSFContext) SendPacket(pkt *astiav.Packet) error {
	s.sendCalls++
	return nil
}

func (s *stubBSFContext) ReceivePacket(pkt *astiav.Packet) error {
	s.recvCalls++
	if err := pkt.FromData([]byte{0x01, 0x02, 0x03}); err != nil {
		return err
	}
	return s.recvErr
}

type sequenceBSFContext struct {
	sendCalls int
	packets   []*astiav.Packet
	next      int
}

func (s *sequenceBSFContext) SendPacket(pkt *astiav.Packet) error {
	s.sendCalls++
	return nil
}

func (s *sequenceBSFContext) ReceivePacket(pkt *astiav.Packet) error {
	if s.next >= len(s.packets) {
		return astiav.ErrEagain
	}
	src := s.packets[s.next]
	s.next++
	return pkt.Ref(src)
}

type capturePacketHandler struct {
	dts  []int64
	data [][]byte
}

func (h *capturePacketHandler) HandlePacket(pkt *astiav.Packet, _ *StreamState, _ *StreamRunner) {
	if pkt == nil {
		return
	}
	h.dts = append(h.dts, pkt.Dts())
	data := pkt.Data()
	cp := make([]byte, len(data))
	copy(cp, data)
	h.data = append(h.data, cp)
}

func (h *capturePacketHandler) Flush(_ *StreamRunner) {}

func TestBitstreamFilterUnrefsPacketOnReceiveError(t *testing.T) {
	ctx := &stubBSFContext{recvErr: errors.New("receive failed")}
	state := &StreamState{
		BSFPkt: astiav.AllocPacket(),
	}
	if state.BSFPkt == nil {
		t.Fatal("AllocPacket() returned nil")
	}
	t.Cleanup(func() {
		if state.BSFPkt != nil {
			state.BSFPkt.Free()
		}
	})

	inputPkt := astiav.AllocPacket()
	if inputPkt == nil {
		t.Fatal("AllocPacket() returned nil")
	}
	defer inputPkt.Free()

	err := filterBitStreamWithContext(ctx, inputPkt, state, nil, nil)
	if err == nil {
		t.Fatal("filterBitStream() must return ReceivePacket error")
	}
	if !errors.Is(err, ctx.recvErr) {
		t.Fatalf("filterBitStream() error = %v, want %v", err, ctx.recvErr)
	}
	if got := state.BSFPkt.Data(); got != nil {
		t.Fatalf("BSFPkt must be unref'd after receive error, got %v", got)
	}
	if ctx.sendCalls != 1 || ctx.recvCalls != 1 {
		t.Fatalf("expected one send and one receive call, got send=%d recv=%d", ctx.sendCalls, ctx.recvCalls)
	}
}

func TestAUAggregationAppendsPacketsWithSameTimestamp(t *testing.T) {
	makePkt := func(t *testing.T, dts int64, data []byte) *astiav.Packet {
		t.Helper()
		p := astiav.AllocPacket()
		if p == nil {
			t.Fatal("AllocPacket() returned nil")
		}
		if err := p.FromData(data); err != nil {
			p.Free()
			t.Fatalf("FromData failed: %v", err)
		}
		p.SetDts(dts)
		p.SetPts(dts)
		return p
	}

	p1 := makePkt(t, 100, []byte{0x00, 0x00, 0x00, 0x01, 0x26, 0x01})
	p2 := makePkt(t, 100, []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x02})
	p3 := makePkt(t, 200, []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x03})
	t.Cleanup(func() {
		for _, p := range []*astiav.Packet{p1, p2, p3} {
			if p == nil {
				continue
			}
			p.Unref()
			p.Free()
		}
	})

	ctx := &sequenceBSFContext{
		packets: []*astiav.Packet{p1, p2, p3},
	}
	state := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
	}
	state.BSFPkt = astiav.AllocPacket()
	if state.BSFPkt == nil {
		t.Fatal("AllocPacket() returned nil")
	}
	t.Cleanup(func() {
		if state.BSFPkt != nil {
			state.BSFPkt.Free()
		}
	})

	capture := &capturePacketHandler{}
	runner := &StreamRunner{
		Handlers: []StreamHandler{capture},
	}

	inputPkt := astiav.AllocPacket()
	if inputPkt == nil {
		t.Fatal("AllocPacket() returned nil")
	}
	defer inputPkt.Free()

	if err := filterBitStreamWithContext(ctx, inputPkt, state, nil, runner); err != nil {
		t.Fatalf("filterBitStreamWithContext() returned error: %v", err)
	}

	if got := len(capture.data); got != 1 {
		t.Fatalf("dispatched packets = %d, want 1", got)
	}
	if got := capture.dts[0]; got != 100 {
		t.Fatalf("dispatched DTS = %d, want 100", got)
	}

	want := []byte{
		0x00, 0x00, 0x00, 0x01, 0x26, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x02, 0x02,
	}
	if !bytes.Equal(capture.data[0], want) {
		t.Fatalf("aggregated payload mismatch: got %v want %v", capture.data[0], want)
	}
	if !state.PendingVideoAUReady {
		t.Fatal("expected latest video AU to remain pending")
	}
	if state.PendingVideoAUBaseTS != 200 {
		t.Fatalf("pending base timestamp = %d, want 200", state.PendingVideoAUBaseTS)
	}
}

func newAUPacketForCollect(t *testing.T, pts, dts int64, data []byte, flags astiav.PacketFlags) *astiav.Packet {
	t.Helper()
	p := astiav.AllocPacket()
	if p == nil {
		t.Fatal("AllocPacket() returned nil")
	}
	if err := p.FromData(data); err != nil {
		p.Free()
		t.Fatalf("FromData failed: %v", err)
	}
	p.SetPts(pts)
	p.SetDts(dts)
	p.SetFlags(flags)
	return p
}

func TestAUAggregationFlushesOnBoundaryStartAndSplitsPayload(t *testing.T) {
	state := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDH264,
	}
	streamIndex := 0

	nonBoundary1 := newAUPacketForCollect(t, 100, 100, []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x01}, 0)
	boundary := newAUPacketForCollect(t, 100, 100, []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x02}, 0)
	nonBoundary2 := newAUPacketForCollect(t, 100, 100, []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x03}, 0)
	nextTimestamp := newAUPacketForCollect(t, 101, 101, []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x04}, 0)

	t.Cleanup(func() {
		for _, p := range []*astiav.Packet{nonBoundary1, boundary, nonBoundary2, nextTimestamp} {
			if p == nil {
				continue
			}
			p.Unref()
			p.Free()
		}
	})

	if out, consumed, err := collectVideoAUPacketForDispatch(state, nonBoundary1, streamIndex); err != nil {
		t.Fatalf("collect nonBoundary1 failed: %v", err)
	} else if out != nil || !consumed {
		t.Fatalf("collect nonBoundary1 = (out=%v consumed=%t), want (nil true)", out, consumed)
	}

	outBoundary, consumedBoundary, err := collectVideoAUPacketForDispatch(state, boundary, streamIndex)
	if err != nil {
		t.Fatalf("collect boundary failed: %v", err)
	}
	if !consumedBoundary {
		t.Fatalf("boundary packet must be consumed by AU aggregator")
	}
	if outBoundary == nil {
		t.Fatal("boundary packet must flush previous AU")
	}
	if got := outBoundary.Data(); !bytes.Equal(got, nonBoundary1.Data()) {
		t.Fatalf("flushed AU data = %v, want %v", got, nonBoundary1.Data())
	}
	outBoundary.Unref()
	outBoundary.Free()

	if out, consumed, err := collectVideoAUPacketForDispatch(state, nonBoundary2, streamIndex); err != nil {
		t.Fatalf("collect nonBoundary2 failed: %v", err)
	} else if out != nil || !consumed {
		t.Fatalf("collect nonBoundary2 = (out=%v consumed=%t), want (nil true)", out, consumed)
	}

	outNext, consumedNext, err := collectVideoAUPacketForDispatch(state, nextTimestamp, streamIndex)
	if err != nil {
		t.Fatalf("collect nextTimestamp failed: %v", err)
	}
	if !consumedNext {
		t.Fatalf("next timestamp packet must be consumed by AU aggregator")
	}
	if outNext == nil {
		t.Fatal("next timestamp packet must flush current AU")
	}
	wantBoundaryAU := append([]byte{}, boundary.Data()...)
	wantBoundaryAU = append(wantBoundaryAU, nonBoundary2.Data()...)
	if got := outNext.Data(); !bytes.Equal(got, wantBoundaryAU) {
		t.Fatalf("boundary AU data = %v, want %v", got, wantBoundaryAU)
	}
	outNext.Unref()
	outNext.Free()
}

func TestAUAggregationDropsTimestampUnknownPacketWithoutPoisoningPendingAU(t *testing.T) {
	state := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDH264,
	}
	streamIndex := 0

	first := newAUPacketForCollect(t, 200, 200, []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x11}, 0)
	missingTS := newAUPacketForCollect(t, -1, -1, []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x22}, 0)

	t.Cleanup(func() {
		for _, p := range []*astiav.Packet{first, missingTS} {
			if p == nil {
				continue
			}
			p.Unref()
			p.Free()
		}
	})

	if out, consumed, err := collectVideoAUPacketForDispatch(state, first, streamIndex); err != nil {
		t.Fatalf("collect first failed: %v", err)
	} else if out != nil || !consumed {
		t.Fatalf("collect first = (out=%v consumed=%t), want (nil true)", out, consumed)
	}

	outMissing, consumedMissing, err := collectVideoAUPacketForDispatch(state, missingTS, streamIndex)
	if err != nil {
		t.Fatalf("collect missing timestamp failed: %v", err)
	}
	if !consumedMissing {
		t.Fatalf("timestamp-unknown packet must be consumed and dropped")
	}
	if outMissing == nil {
		t.Fatal("timestamp-unknown packet must flush pending AU")
	}
	if got := outMissing.Data(); !bytes.Equal(got, first.Data()) {
		t.Fatalf("flushed data = %v, want %v", got, first.Data())
	}
	if bytes.Contains(outMissing.Data(), missingTS.Data()) {
		t.Fatalf("timestamp-unknown payload must not be merged into flushed AU")
	}
	if state.PendingVideoAUReady {
		t.Fatalf("pending AU must be cleared after timestamp-unknown flush")
	}
	outMissing.Unref()
	outMissing.Free()
}
