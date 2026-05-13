package streamrunner

import (
	"testing"

	"videostream/internal/config"
	runnerrtsp "videostream/internal/streamrunner/rtsp"

	"github.com/asticode/go-astiav"
)

func TestRTSPHandlerEnqueuesPacketForAsyncWriter(t *testing.T) {
	runner := &StreamRunner{
		RTSPChan: make(chan runnerrtsp.PacketWithGen, 1),
		SC:       &config.StreamConfig{StreamUID: "uid_rtsp_async"},
	}
	runner.Generation.Store(7)

	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatal("AllocPacket() returned nil")
	}
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()
	pkt.SetStreamIndex(3)
	pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagKey))

	s := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDH264,
	}

	handler := &RTSPHandler{}
	handler.HandlePacket(pkt, s, runner)

	select {
	case queued := <-runner.RTSPChan:
		if queued.Pkt == nil {
			t.Fatal("queued packet must not be nil")
		}
		defer func() {
			queued.Pkt.Unref()
			queued.Pkt.Free()
		}()
		if queued.Gen != 7 {
			t.Fatalf("queued generation = %d, want 7", queued.Gen)
		}
		if queued.S == nil || queued.S == s {
			t.Fatalf("queued stream snapshot must be cloned")
		}
		if !queued.IsTranscode {
			if queued.Pkt.StreamIndex() != 3 {
				t.Fatalf("queued stream index = %d, want 3", queued.Pkt.StreamIndex())
			}
		}
	default:
		t.Fatal("RTSP handler must enqueue packet instead of writing synchronously")
	}
}

func TestRTSPHandlerQueueFullWaitsForKeyframe(t *testing.T) {
	runner := &StreamRunner{
		RTSPChan: make(chan runnerrtsp.PacketWithGen, 1),
		SC:       &config.StreamConfig{StreamUID: "uid_rtsp_queue_full"},
	}
	runner.Generation.Store(1)

	blocker := astiav.AllocPacket()
	if blocker == nil {
		t.Fatal("AllocPacket() returned nil for blocker")
	}
	runner.RTSPChan <- runnerrtsp.PacketWithGen{Pkt: blocker, Gen: 1}

	handler := &RTSPHandler{}
	streamIdx := 4
	key := handler.waitingKey(streamIdx)
	s := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDH264,
	}

	nonKey := astiav.AllocPacket()
	if nonKey == nil {
		t.Fatal("AllocPacket() returned nil for non-key packet")
	}
	defer func() {
		nonKey.Unref()
		nonKey.Free()
	}()
	nonKey.SetStreamIndex(streamIdx)

	handler.HandlePacket(nonKey, s, runner)
	if !handler.waitingForKeyframe[key] {
		t.Fatalf("queue full must arm keyframe recovery for %s", key)
	}

	queued := <-runner.RTSPChan
	if queued.Pkt != nil {
		queued.Pkt.Unref()
		queued.Pkt.Free()
	}

	handler.HandlePacket(nonKey, s, runner)
	if len(runner.RTSPChan) != 0 {
		t.Fatalf("non-key packet during recovery must not be enqueued")
	}
	if !handler.waitingForKeyframe[key] {
		t.Fatalf("recovery must remain armed until a keyframe is enqueued")
	}

	keyPkt := astiav.AllocPacket()
	if keyPkt == nil {
		t.Fatal("AllocPacket() returned nil for key packet")
	}
	defer func() {
		keyPkt.Unref()
		keyPkt.Free()
	}()
	keyPkt.SetStreamIndex(streamIdx)
	keyPkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagKey))

	handler.HandlePacket(keyPkt, s, runner)
	if handler.waitingForKeyframe[key] {
		t.Fatalf("keyframe enqueue must clear recovery for %s", key)
	}
	if len(runner.RTSPChan) != 1 {
		t.Fatalf("keyframe packet must be enqueued once recovery clears, len=%d", len(runner.RTSPChan))
	}

	queued = <-runner.RTSPChan
	if queued.Pkt != nil {
		queued.Pkt.Unref()
		queued.Pkt.Free()
	}
}
