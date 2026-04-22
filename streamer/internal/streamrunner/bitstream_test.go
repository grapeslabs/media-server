package streamrunner

import (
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

func TestFilterBitStreamUnrefsPacketOnReceiveError(t *testing.T) {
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
