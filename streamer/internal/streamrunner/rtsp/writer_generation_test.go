package rtsp

import (
	"testing"
	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
)

type writerGenerationHost struct {
	queue       chan PacketWithGen
	stop        chan struct{}
	generation  int64
	lockCalls   int
	unlockCalls int
}

func (h *writerGenerationHost) StreamUID() string                        { return "uid_writer_generation" }
func (h *writerGenerationHost) PrimaryStream() *gortsplib.ServerStream   { return nil }
func (h *writerGenerationHost) TranscodeStream() *gortsplib.ServerStream { return nil }
func (h *writerGenerationHost) LockPrimaryStream()                       { h.lockCalls++ }
func (h *writerGenerationHost) UnlockPrimaryStream()                     { h.unlockCalls++ }
func (h *writerGenerationHost) LockTranscodeStream()                     { h.lockCalls++ }
func (h *writerGenerationHost) UnlockTranscodeStream()                   { h.unlockCalls++ }
func (h *writerGenerationHost) RTSPStopChan() <-chan struct{}            { return h.stop }
func (h *writerGenerationHost) RTSPQueue() <-chan PacketWithGen          { return h.queue }
func (h *writerGenerationHost) GenerationValue() int64                   { return h.generation }

func newWriterTestVideoState(t *testing.T) *streamstate.StreamState {
	t.Helper()

	enc := &rtph264.Encoder{PayloadType: 96}
	if err := enc.Init(); err != nil {
		t.Fatalf("rtph264 encoder init failed: %v", err)
	}

	state := &streamstate.StreamState{
		RTPEncoder:      enc,
		DescMedia:       &description.Media{Type: description.MediaTypeVideo},
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDH264,
		CachedTimeBase:  astiav.NewRational(1, 90000),
		IngestReadiness: streamstate.IngestReady,
	}
	updateRTSPParamSets(state, astiav.CodecIDH264, []byte{0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F})
	updateRTSPParamSets(state, astiav.CodecIDH264, []byte{0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80})
	return state
}

func newWriterTestBoundaryPacket(t *testing.T) *astiav.Packet {
	t.Helper()

	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatal("AllocPacket() returned nil")
	}
	if err := pkt.FromData([]byte{0x00, 0x00, 0x01, 0x65, 0x88}); err != nil {
		pkt.Unref()
		pkt.Free()
		t.Fatalf("FromData failed: %v", err)
	}
	pkt.SetPts(900)
	pkt.SetDts(900)
	return pkt
}

func TestRunWriterDropsStalePacketByGeneration(t *testing.T) {
	queue := make(chan PacketWithGen, 1)
	queue <- PacketWithGen{
		Pkt: newWriterTestBoundaryPacket(t),
		Gen: 1,
		S:   newWriterTestVideoState(t),
	}
	close(queue)

	host := &writerGenerationHost{
		queue:      queue,
		stop:       make(chan struct{}),
		generation: 2,
	}

	RunWriter(host)

	if host.lockCalls != 0 || host.unlockCalls != 0 {
		t.Fatalf("stale packet must be dropped before RTSP output locks, got lock=%d unlock=%d", host.lockCalls, host.unlockCalls)
	}
}

func TestRunWriterProcessesCurrentPacketAsynchronously(t *testing.T) {
	queue := make(chan PacketWithGen, 1)
	queue <- PacketWithGen{
		Pkt: newWriterTestBoundaryPacket(t),
		Gen: 3,
		S:   newWriterTestVideoState(t),
	}
	close(queue)

	host := &writerGenerationHost{
		queue:      queue,
		stop:       make(chan struct{}),
		generation: 3,
	}

	RunWriter(host)

	if host.lockCalls == 0 || host.unlockCalls == 0 {
		t.Fatalf("current packet must go through RTSP output path asynchronously, got lock=%d unlock=%d", host.lockCalls, host.unlockCalls)
	}
}
