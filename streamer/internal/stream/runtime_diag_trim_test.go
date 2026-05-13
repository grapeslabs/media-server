package stream

import (
	"testing"
	"time"
)

func TestMaybeTrimRuntimeMemoryAllowsReconnectingStreams(t *testing.T) {
	prevLastTrim := runtimeLastTrim
	runtimeLastTrim = time.Time{}
	t.Cleanup(func() {
		runtimeLastTrim = prevLastTrim
	})

	snap := runtimeDiagSnapshot{
		pssAnonKB:         runtimeTrimMinAnonKB,
		stateReconnecting: 1,
	}

	maybeTrimRuntimeMemory(snap)

	if runtimeLastTrim.IsZero() {
		t.Fatal("memory trim must not be blocked by a reconnecting stream")
	}
}

func TestMaybeTrimRuntimeMemorySkipsStoppingStreams(t *testing.T) {
	prevLastTrim := runtimeLastTrim
	runtimeLastTrim = time.Time{}
	t.Cleanup(func() {
		runtimeLastTrim = prevLastTrim
	})

	snap := runtimeDiagSnapshot{
		pssAnonKB:     runtimeTrimMinAnonKB,
		stateStopping: 1,
	}

	maybeTrimRuntimeMemory(snap)

	if !runtimeLastTrim.IsZero() {
		t.Fatal("memory trim must remain blocked while a stream is stopping")
	}
}
