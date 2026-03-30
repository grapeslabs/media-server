package stream

import (
	"errors"
	"strings"
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hls"

	"github.com/asticode/go-astiav"
)

func TestReportStartSegmentFailureEscalatesToHardReconnect(t *testing.T) {
	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_start_segment_fail"},
	}
	segState := &hls.SegmentState{}
	errBoom := errors.New("write header failed")

	reportStartSegmentFailure(runner, segState, runner.SC, 12.34, "initial", errBoom)
	reportStartSegmentFailure(runner, segState, runner.SC, 12.34, "initial", errBoom)
	reportStartSegmentFailure(runner, segState, runner.SC, 12.34, "initial", errBoom)

	if segState.StartSegmentFailStreak < 3 {
		t.Fatalf("expected fail streak >=3, got %d", segState.StartSegmentFailStreak)
	}

	reason, hard, ok := runner.popReconnectRequest()
	if !ok {
		t.Fatalf("expected reconnect request")
	}
	if !hard {
		t.Fatalf("expected hard reconnect request")
	}
	if !strings.Contains(reason, "start segment failed") {
		t.Fatalf("unexpected reconnect reason: %q", reason)
	}
}

func TestClearStartSegmentFailure(t *testing.T) {
	segState := &hls.SegmentState{
		StartSegmentFailStreak:  4,
		LastStartSegmentFailLog: mustNow(),
		LastStartSegmentFail:    mustNow(),
	}

	clearStartSegmentFailure(segState)

	if segState.StartSegmentFailStreak != 0 {
		t.Fatalf("expected fail streak reset, got %d", segState.StartSegmentFailStreak)
	}
	if !segState.LastStartSegmentFail.IsZero() || !segState.LastStartSegmentFailLog.IsZero() {
		t.Fatalf("expected failure timestamps reset")
	}
}

func TestTryStartSegmentWithAudioSyncAllowsZeroPendingKeyPTS(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	audioIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeAudio {
			audioIdx = idx
			break
		}
	}
	if audioIdx < 0 {
		t.Fatalf("audio stream not found")
	}

	audioPkt := astiav.AllocPacket()
	if audioPkt == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	audioPkt.SetPts(0)
	audioPkt.SetDts(0)
	audioPkt.SetDuration(1920)

	segState := &hls.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       0, // valid start timestamp
		WaitingAudioSince:   time.Now().Add(-2 * time.Second),
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {audioPkt},
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: streams[audioIdx].CachedTimeBase,
		},
	}
	defer hls.AbortCurrentSegment(segState)

	sc := &config.StreamConfig{
		StreamUID:       "uid_zero_pending_key",
		OutputDir:       t.TempDir(),
		SegmentDuration: 12,
	}
	runner := &StreamRunner{
		SC:       sc,
		SegState: segState,
		Streams:  streams,
	}

	started := tryStartSegmentWithAudioSync(runner, segState, streams, sc)
	if !started {
		t.Fatalf("expected startup to succeed when PendingKeyPTS is zero")
	}
	if segState.Ctx == nil {
		t.Fatalf("expected muxer context to be initialized")
	}
	if segState.WaitingForAudioSync {
		t.Fatalf("expected audio sync wait flag to be cleared")
	}
}

func mustNow() (tVal time.Time) {
	return time.Now()
}
