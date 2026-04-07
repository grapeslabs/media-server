package streamrunner

import (
	"bytes"
	"log"
	"strings"
	"sync/atomic"
	"testing"
	"videostream/internal/logging"

	"github.com/asticode/go-astiav"
)

type panicHandleHandler struct{}

func (h *panicHandleHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {
	panic("boom-handle")
}

func (h *panicHandleHandler) Flush(r *StreamRunner) {}

type panicFlushHandler struct{}

func (h *panicFlushHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {}

func (h *panicFlushHandler) Flush(r *StreamRunner) {
	panic("boom-flush")
}

type countHandler struct {
	packetCalls *int32
	flushCalls  *int32
}

func (h *countHandler) HandlePacket(pkt *astiav.Packet, s *StreamState, r *StreamRunner) {
	if h.packetCalls != nil {
		atomic.AddInt32(h.packetCalls, 1)
	}
}

func (h *countHandler) Flush(r *StreamRunner) {
	if h.flushCalls != nil {
		atomic.AddInt32(h.flushCalls, 1)
	}
}

func withCapturedLogs(t *testing.T) (*bytes.Buffer, func()) {
	t.Helper()

	var buf bytes.Buffer
	prevWriter := log.Writer()
	prevFlags := log.Flags()
	prevPrefix := log.Prefix()
	prevLevel := logging.GetLevel()

	log.SetOutput(&buf)
	log.SetFlags(0)
	log.SetPrefix("")
	logging.SetLevel(logging.LevelDebug)

	return &buf, func() {
		log.SetOutput(prevWriter)
		log.SetFlags(prevFlags)
		log.SetPrefix(prevPrefix)
		logging.SetLevel(prevLevel)
	}
}

func TestCompositeHandlerHandlePacketRecoversAndLogsPanic(t *testing.T) {
	logBuf, restore := withCapturedLogs(t)
	defer restore()

	var packetCalls int32
	c := NewCompositeHandler([]StreamHandler{
		&panicHandleHandler{},
		&countHandler{packetCalls: &packetCalls},
	})

	c.HandlePacket(nil, nil, nil)

	if got := atomic.LoadInt32(&packetCalls); got != 1 {
		t.Fatalf("expected next handler to be called once after panic recovery, got %d", got)
	}

	out := logBuf.String()
	if !strings.Contains(out, "streamrunner.composite panic recovered") {
		t.Fatalf("expected panic recovery log, got: %q", out)
	}
	if !strings.Contains(out, "op=HandlePacket") {
		t.Fatalf("expected operation name in log, got: %q", out)
	}
	if !strings.Contains(out, "handler=*streamrunner.panicHandleHandler") {
		t.Fatalf("expected handler type in log, got: %q", out)
	}
	if !strings.Contains(out, "panic=boom-handle") {
		t.Fatalf("expected panic payload in log, got: %q", out)
	}
	if !strings.Contains(out, "goroutine") {
		t.Fatalf("expected stack trace in log, got: %q", out)
	}
}

func TestCompositeHandlerFlushRecoversAndLogsPanic(t *testing.T) {
	logBuf, restore := withCapturedLogs(t)
	defer restore()

	var flushCalls int32
	c := NewCompositeHandler([]StreamHandler{
		&panicFlushHandler{},
		&countHandler{flushCalls: &flushCalls},
	})

	c.Flush(nil)

	if got := atomic.LoadInt32(&flushCalls); got != 1 {
		t.Fatalf("expected next handler flush to be called once after panic recovery, got %d", got)
	}

	out := logBuf.String()
	if !strings.Contains(out, "streamrunner.composite panic recovered") {
		t.Fatalf("expected panic recovery log, got: %q", out)
	}
	if !strings.Contains(out, "op=Flush") {
		t.Fatalf("expected operation name in log, got: %q", out)
	}
	if !strings.Contains(out, "handler=*streamrunner.panicFlushHandler") {
		t.Fatalf("expected handler type in log, got: %q", out)
	}
	if !strings.Contains(out, "panic=boom-flush") {
		t.Fatalf("expected panic payload in log, got: %q", out)
	}
	if !strings.Contains(out, "goroutine") {
		t.Fatalf("expected stack trace in log, got: %q", out)
	}
}
