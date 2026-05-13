package streamrunner

import (
	"errors"
	"testing"
)

func TestShouldSoftReopenHTTPReadError(t *testing.T) {
	if !shouldSoftReopenHTTPReadError("http://example.local/live.ts", false, errors.New("End of file")) {
		t.Fatal("HTTP EOF must use soft input reopen")
	}
	if !shouldSoftReopenHTTPReadError("https://example.local/live.ts", false, errors.New("unexpected EOF")) {
		t.Fatal("HTTPS EOF must use soft input reopen")
	}
}

func TestShouldSoftReopenHTTPReadErrorRejectsRTSPAndNonEOF(t *testing.T) {
	if shouldSoftReopenHTTPReadError("http://example.local/live.ts", true, errors.New("End of file")) {
		t.Fatal("RTSP-enabled streams must keep existing reconnect path")
	}
	if shouldSoftReopenHTTPReadError("rtsp://example.local/live", false, errors.New("End of file")) {
		t.Fatal("non-HTTP input must keep existing reconnect path")
	}
	if shouldSoftReopenHTTPReadError("http://example.local/live.ts", false, errors.New("connection refused")) {
		t.Fatal("non-EOF HTTP failures must keep existing reconnect path")
	}
}
