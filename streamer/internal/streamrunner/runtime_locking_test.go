package streamrunner

import (
	"sync"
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

func TestLookupStreamStateConcurrentWithReplacement(t *testing.T) {
	const (
		readers     = 8
		readerIters = 2000
		writeIters  = 4000
	)

	runner := &StreamRunner{
		Streams: map[int]*StreamState{
			0: {},
		},
	}

	var wg sync.WaitGroup
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < readerIters; j++ {
				_ = runner.LookupStreamState(0)
				_ = runner.LookupStreamState(1)
				_ = runner.StreamStates()
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < writeIters; i++ {
			runner.StreamsMu.Lock()
			if i%2 == 0 {
				runner.Streams = map[int]*StreamState{
					0: {},
					1: {},
				}
			} else {
				runner.Streams = map[int]*StreamState{
					0: {},
				}
			}
			runner.StreamsMu.Unlock()
		}
	}()

	wg.Wait()
}

func TestWithHLSWriteLockReleasesOnPanic(t *testing.T) {
	runner := &StreamRunner{}

	defer func() {
		rec := recover()
		if rec == nil {
			t.Fatal("expected panic from guarded section")
		}
		if !runner.TryLockHLSWrite() {
			t.Fatal("HLSWriteMu must be released after panic")
		}
		runner.UnlockHLSWrite()
	}()

	runner.withHLSWriteLock(func() {
		panic("boom")
	})
}
