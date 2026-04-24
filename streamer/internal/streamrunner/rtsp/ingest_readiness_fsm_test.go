package rtsp

import (
	"testing"
	streamhlsruntime "videostream/internal/streamhls/runtime"
	"videostream/internal/streamstate"
)

func TestIngestReadinessTransitions(t *testing.T) {
	s := &streamstate.StreamState{}

	if s.IngestReadiness != streamstate.IngestNotReady {
		t.Fatalf("initial ingest readiness = %v, want %v", s.IngestReadiness, streamstate.IngestNotReady)
	}
	if s.IsIngestReady() {
		t.Fatal("initial ingest state must not be ready")
	}

	s.AdvanceIngestReadinessOnVideoPacket(false)
	if s.IngestReadiness != streamstate.IngestWaitBoundary {
		t.Fatalf("after first non-boundary packet = %v, want %v", s.IngestReadiness, streamstate.IngestWaitBoundary)
	}
	if s.IsIngestReady() {
		t.Fatal("WAIT_BOUNDARY must not be ready")
	}

	s.AdvanceIngestReadinessOnVideoPacket(false)
	if s.IngestReadiness != streamstate.IngestWaitBoundary {
		t.Fatalf("after repeated non-boundary packet = %v, want %v", s.IngestReadiness, streamstate.IngestWaitBoundary)
	}

	s.AdvanceIngestReadinessOnVideoPacket(true)
	if s.IngestReadiness != streamstate.IngestReady {
		t.Fatalf("after boundary packet = %v, want %v", s.IngestReadiness, streamstate.IngestReady)
	}
	if !s.IsIngestReady() {
		t.Fatal("READY state must report ingest ready")
	}
}

func TestIngestReadinessResetsOnStreamRefresh(t *testing.T) {
	s := &streamstate.StreamState{IngestReadiness: streamstate.IngestReady}

	streamhlsruntime.ResetStreamRuntimeState(s)
	if s.IngestReadiness != streamstate.IngestNotReady {
		t.Fatalf("ingest readiness after refresh = %v, want %v", s.IngestReadiness, streamstate.IngestNotReady)
	}
	if s.IsIngestReady() {
		t.Fatal("ingest readiness must be non-ready after refresh")
	}
}
