package streamrunner

import (
	"strings"
	"testing"
	"time"

	"videostream/internal/config"

	"github.com/asticode/go-astiav"
)

func newUnknownStreamTestContext(t *testing.T, mediaType astiav.MediaType, codecID astiav.CodecID) *astiav.FormatContext {
	t.Helper()

	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatal("AllocFormatContext() returned nil")
	}

	stream := ctx.NewStream(nil)
	if stream == nil {
		ctx.Free()
		t.Fatal("NewStream() returned nil")
	}
	stream.SetTimeBase(astiav.NewRational(1, 90000))

	cp := stream.CodecParameters()
	if cp == nil {
		ctx.Free()
		t.Fatal("CodecParameters() returned nil")
	}
	cp.SetMediaType(mediaType)
	cp.SetCodecID(codecID)
	if mediaType == astiav.MediaTypeVideo {
		cp.SetWidth(1920)
		cp.SetHeight(1080)
	}

	t.Cleanup(func() {
		ctx.Free()
	})
	return ctx
}

func TestLookupOrRecoverStreamStateDiscoversLateIndex(t *testing.T) {
	ctx := newUnknownStreamTestContext(t, astiav.MediaTypeVideo, astiav.CodecIDH264)
	runner := &StreamRunner{
		IFC:     ctx,
		Streams: make(map[int]*StreamState),
		SC:      &config.StreamConfig{StreamUID: "uid_unknown_discover"},
	}

	state, dropPacket, reconnectReason := runner.lookupOrRecoverStreamState(0, time.Now())
	if reconnectReason != "" {
		t.Fatalf("reconnectReason = %q, want empty", reconnectReason)
	}
	if dropPacket {
		t.Fatal("dropPacket = true, want false")
	}
	if state == nil {
		t.Fatal("state = nil, want discovered stream")
	}
	if got := runner.LookupStreamState(0); got == nil {
		t.Fatal("runner stream map must contain discovered index 0")
	}
}

func TestLookupOrRecoverStreamStateSuppressesReconnectDuringGrace(t *testing.T) {
	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_unknown_grace"},
	}
	runner.startUnknownStreamGraceWindow()

	state, dropPacket, reconnectReason := runner.lookupOrRecoverStreamState(0, time.Now())
	if state != nil {
		t.Fatal("state must stay nil when discovery fails during grace")
	}
	if !dropPacket {
		t.Fatal("dropPacket = false, want true during grace")
	}
	if reconnectReason != "" {
		t.Fatalf("reconnectReason = %q, want empty during grace", reconnectReason)
	}
	if got := runner.UnknownStreamGraceMissCount[0]; got != 1 {
		t.Fatalf("miss count = %d, want 1", got)
	}
}

func TestLookupOrRecoverStreamStateEscalatesAfterGraceExpiry(t *testing.T) {
	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_unknown_expired"},
	}
	runner.UnknownStreamPostReopenActive = true
	runner.UnknownStreamGraceUntil = time.Now().Add(-time.Second)

	state, dropPacket, reconnectReason := runner.lookupOrRecoverStreamState(0, time.Now())
	if state != nil {
		t.Fatal("state must stay nil when discovery fails")
	}
	if dropPacket {
		t.Fatal("dropPacket = true, want false after grace expiry")
	}
	if !strings.Contains(reconnectReason, "unknown stream index persisted after open/reopen grace") {
		t.Fatalf("unexpected reconnectReason: %q", reconnectReason)
	}
	if runner.UnknownStreamPostReopenActive {
		t.Fatal("post-reopen grace must be disabled after escalation")
	}
}

func TestLookupOrRecoverStreamStateEscalatesAfterMissLimit(t *testing.T) {
	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_unknown_limit"},
	}
	runner.UnknownStreamPostReopenActive = true
	runner.UnknownStreamGraceUntil = time.Now().Add(time.Second)
	runner.UnknownStreamGraceMissCount = map[int]int{0: postReopenUnknownStreamMissLimit}

	state, dropPacket, reconnectReason := runner.lookupOrRecoverStreamState(0, time.Now())
	if state != nil {
		t.Fatal("state must stay nil when discovery fails")
	}
	if dropPacket {
		t.Fatal("dropPacket = true, want escalation after miss limit")
	}
	if !strings.Contains(reconnectReason, "misses=") {
		t.Fatalf("unexpected reconnectReason: %q", reconnectReason)
	}
}

func TestLookupOrRecoverStreamStateIgnoresKnownNonAVIndexWithoutReconnect(t *testing.T) {
	ctx := newUnknownStreamTestContext(t, astiav.MediaTypeData, astiav.CodecIDNone)
	runner := &StreamRunner{
		IFC:     ctx,
		Streams: make(map[int]*StreamState),
		SC:      &config.StreamConfig{StreamUID: "uid_unknown_non_av"},
	}

	state, dropPacket, reconnectReason := runner.lookupOrRecoverStreamState(0, time.Now())
	if state != nil {
		t.Fatal("state must stay nil for known non-A/V stream")
	}
	if !dropPacket {
		t.Fatal("dropPacket = false, want true for known non-A/V stream")
	}
	if reconnectReason != "" {
		t.Fatalf("reconnectReason = %q, want empty for known non-A/V stream", reconnectReason)
	}
	if runner.UnknownStreamGraceMissCount != nil {
		if got := runner.UnknownStreamGraceMissCount[0]; got != 0 {
			t.Fatalf("miss count = %d, want 0 for ignored non-A/V stream", got)
		}
	}
	if runner.UnknownStreamIgnoredInputLogged == nil || !runner.UnknownStreamIgnoredInputLogged[0] {
		t.Fatal("ignored non-A/V stream must be logged once")
	}
}
