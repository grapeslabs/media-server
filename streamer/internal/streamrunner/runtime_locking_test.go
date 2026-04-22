package streamrunner

import (
	"testing"

	"github.com/bluenviron/gortsplib/v5"
)

func TestStreamStatesReturnsSnapshot(t *testing.T) {
	runner := &StreamRunner{
		Streams: map[int]*StreamState{
			1: {},
		},
	}

	snapshot := runner.StreamStates()
	if len(snapshot) != 1 {
		t.Fatalf("snapshot len=%d, want 1", len(snapshot))
	}

	runner.StreamsMu.Lock()
	delete(runner.Streams, 1)
	runner.StreamsMu.Unlock()

	if len(snapshot) != 1 {
		t.Fatalf("snapshot must be immutable from runner map changes, got len=%d", len(snapshot))
	}

	snapshot[2] = &StreamState{}
	if got := runner.LookupStreamState(2); got != nil {
		t.Fatalf("snapshot mutation must not alter runner state")
	}
}

func TestSwapRTSPStreamPointers(t *testing.T) {
	runner := &StreamRunner{}
	primary := &gortsplib.ServerStream{}
	transcode := &gortsplib.ServerStream{}

	if prev := runner.SwapPrimaryStream(primary); prev != nil {
		t.Fatalf("first primary swap must return nil previous stream")
	}
	if prev := runner.SwapTranscodeStream(transcode); prev != nil {
		t.Fatalf("first transcode swap must return nil previous stream")
	}
	if got := runner.PrimaryStream(); got != primary {
		t.Fatalf("primary pointer mismatch after swap")
	}
	if got := runner.TranscodeStream(); got != transcode {
		t.Fatalf("transcode pointer mismatch after swap")
	}

	if prev := runner.SwapPrimaryStream(nil); prev != primary {
		t.Fatalf("primary swap-to-nil must return previous pointer")
	}
	if prev := runner.SwapTranscodeStream(nil); prev != transcode {
		t.Fatalf("transcode swap-to-nil must return previous pointer")
	}
}

