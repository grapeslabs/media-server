package streamrunner

import "testing"

func TestTranscodeRuntimeReconnectRequestedUsesRunnerState(t *testing.T) {
	runner := &StreamRunner{}
	rt := transcodeRuntime{r: runner}

	if rt.ReconnectRequested() {
		t.Fatal("ReconnectRequested() must be false by default")
	}

	runner.HardReconnectReq.Store(1)
	if !rt.ReconnectRequested() {
		t.Fatal("ReconnectRequested() must include hard reconnect requests")
	}
}
