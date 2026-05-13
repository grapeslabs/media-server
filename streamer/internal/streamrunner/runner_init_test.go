package streamrunner

import (
	"errors"
	"strings"
	"testing"

	"videostream/internal/config"
	"videostream/internal/streamio"

	"github.com/asticode/go-astiav"
)

func TestInitStreamOpenInputErrorLogsStreamUID(t *testing.T) {
	logBuf, restore := withCapturedLogs(t)
	defer restore()

	sc := &config.StreamConfig{
		StreamUID: "stream_102",
		InputURL:  "rtsp://user:pass@81.23.113.46:557/ISAPI/Streaming/Channels/101",
	}
	runtime := runnerRuntimeContainer{
		defaultRTSPTransportForInput: func(string) string {
			return "tcp"
		},
		openInputWithFallback: func(string, string) (*astiav.FormatContext, string, streamio.InputOpenStats, error) {
			return nil, "", streamio.InputOpenStats{}, errors.New("all RTSP transports failed (tcp,udp): Connection timed out")
		},
	}

	_, _, _, _, _, _, err := initStream(sc, nil, nil, runtime)
	if err == nil {
		t.Fatalf("expected initStream to return open error")
	}

	logs := logBuf.String()
	if !strings.Contains(logs, "initStream failed (uid:stream_102): open input") {
		t.Fatalf("expected uid in initStream open-input error log, got:\n%s", logs)
	}
	if strings.Contains(logs, "user:pass") {
		t.Fatalf("expected input credentials to be redacted, got:\n%s", logs)
	}
}
