package rtsp

import (
	"testing"
	"videostream/internal/streamstate"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
)

func TestOnPlayDoesNotResetSharedIngestState(t *testing.T) {
	h := &ServerHandler{}
	h.AddStream("cam", &gortsplib.ServerStream{}, "uid-1")
	beforeCount := h.StreamCount()
	shared := &streamstate.StreamState{
		SeenKeyFrame:         true,
		SentInitNALUs:        true,
		LastPts:              1234,
		LastRTSPRtpTs:        777,
		HasLastRTSPRtpTs:     true,
		PendingVideoAUReady:  true,
		PendingVideoAUBaseTS: 1234,
		PendingVideoAUData:   []byte{0x00, 0x00, 0x01, 0x65},
	}

	resp, err := h.OnPlay(&gortsplib.ServerHandlerOnPlayCtx{Path: "/cam"})
	if err != nil {
		t.Fatalf("OnPlay failed: %v", err)
	}
	if resp == nil || resp.StatusCode != base.StatusOK {
		t.Fatalf("unexpected OnPlay response: %#v", resp)
	}
	if _, err := h.OnPlay(&gortsplib.ServerHandlerOnPlayCtx{Path: "cam"}); err != nil {
		t.Fatalf("OnPlay failed: %v", err)
	}
	if got := h.StreamCount(); got != beforeCount {
		t.Fatalf("stream count changed after PLAY: got=%d want=%d", got, beforeCount)
	}
	if shared.LastPts != 1234 || !shared.SeenKeyFrame || !shared.SentInitNALUs {
		t.Fatalf("shared ingest state changed after PLAY: %#v", shared)
	}
	if !shared.HasLastRTSPRtpTs || shared.LastRTSPRtpTs != 777 {
		t.Fatalf("shared RTP clock state changed after PLAY: has=%t ts=%d", shared.HasLastRTSPRtpTs, shared.LastRTSPRtpTs)
	}
	if !shared.PendingVideoAUReady || shared.PendingVideoAUBaseTS != 1234 || len(shared.PendingVideoAUData) == 0 {
		t.Fatalf("shared pending AU state changed after PLAY: %#v", shared)
	}
}
