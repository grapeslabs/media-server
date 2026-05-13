package rtsp

import (
	"testing"
	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
)

func TestSafeTimeBaseUsesFallbackForInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		tb      astiav.Rational
		wantNum int64
		wantDen int64
	}{
		{
			name:    "zero values",
			tb:      astiav.NewRational(0, 0),
			wantNum: 1,
			wantDen: 90000,
		},
		{
			name:    "zero denominator",
			tb:      astiav.NewRational(1, 0),
			wantNum: 1,
			wantDen: 90000,
		},
		{
			name:    "negative numerator",
			tb:      astiav.NewRational(-1, 90000),
			wantNum: 1,
			wantDen: 90000,
		},
		{
			name:    "valid timebase",
			tb:      astiav.NewRational(1, 90000),
			wantNum: 1,
			wantDen: 90000,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			num, den := safeTimeBase(testCase.tb)
			if num != testCase.wantNum || den != testCase.wantDen {
				t.Fatalf("safeTimeBase() = (%d, %d), want (%d, %d)", num, den, testCase.wantNum, testCase.wantDen)
			}
		})
	}
}

func TestIsVideoBoundaryPacketForHevcIgnoresContainerKeyFlagWithoutIRAP(t *testing.T) {
	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatal("alloc packet failed")
	}
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	// HEVC non-IRAP (type 1), but container key flag is set.
	if err := pkt.FromData([]byte{0x00, 0x00, 0x01, 0x02, 0x01}); err != nil {
		t.Fatalf("FromData failed: %v", err)
	}
	pkt.SetFlags(astiav.PacketFlags(1))

	if isVideoBoundaryPacket(pkt, astiav.CodecIDHevc) {
		t.Fatal("expected non-IRAP HEVC payload to be non-boundary even with key flag")
	}
}

func TestIsVideoBoundaryPacketRejectsHevcCRA(t *testing.T) {
	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatal("alloc packet failed")
	}
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	// HEVC CRA (type 21).
	if err := pkt.FromData([]byte{0x00, 0x00, 0x01, 0x2a, 0x01}); err != nil {
		t.Fatalf("FromData failed: %v", err)
	}
	if isVideoBoundaryPacket(pkt, astiav.CodecIDHevc) {
		t.Fatal("expected HEVC CRA payload to be non-boundary")
	}
}

func TestNormalizeRTSPRtpTimestampForcesStrictMonotonicAndHealsBackwardJump(t *testing.T) {
	s := &streamstate.StreamState{}

	first := normalizeRTSPRtpTimestamp(s, 100, 4)
	second := normalizeRTSPRtpTimestamp(s, 100, 4)
	third := normalizeRTSPRtpTimestamp(s, 99, 4)

	if first != 100 {
		t.Fatalf("first = %d, want 100", first)
	}
	if second != 104 {
		t.Fatalf("second = %d, want 104", second)
	}
	if third != 108 {
		t.Fatalf("third = %d, want 108", third)
	}
}

type rtspRuntimeStub struct{}

func (rtspRuntimeStub) StreamUID() string                        { return "uid" }
func (rtspRuntimeStub) PrimaryStream() *gortsplib.ServerStream   { return nil }
func (rtspRuntimeStub) TranscodeStream() *gortsplib.ServerStream { return nil }
func (rtspRuntimeStub) LockPrimaryStream()                       {}
func (rtspRuntimeStub) UnlockPrimaryStream()                     {}
func (rtspRuntimeStub) LockTranscodeStream()                     {}
func (rtspRuntimeStub) UnlockTranscodeStream()                   {}

func TestHandlePacketSessionIsolationKeepsStateWhenIngestNotReady(t *testing.T) {
	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatal("alloc packet failed")
	}
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()
	if err := pkt.FromData([]byte{0x00, 0x00, 0x01, 0x01, 0x80}); err != nil {
		t.Fatalf("FromData failed: %v", err)
	}
	pkt.SetPts(42)
	pkt.SetDts(42)

	s := &streamstate.StreamState{
		RTPEncoder:          struct{}{},
		DescMedia:           &description.Media{Type: description.MediaTypeVideo},
		CachedMediaType:     astiav.MediaTypeVideo,
		CachedCodecID:       astiav.CodecIDH264,
		CachedTimeBase:      astiav.NewRational(1, 90000),
		IngestReadiness:     streamstate.IngestWaitBoundary,
		LastPts:             777,
		LastRTSPRtpTs:       888,
		HasLastRTSPRtpTs:    true,
		SentInitNALUs:       true,
		PendingVideoAUReady: true,
	}

	(&Handler{}).HandlePacket(pkt, s, rtspRuntimeStub{})

	if s.IngestReadiness != streamstate.IngestWaitBoundary {
		t.Fatalf("ingest readiness changed: got=%v want=%v", s.IngestReadiness, streamstate.IngestWaitBoundary)
	}
	if s.LastPts != 777 {
		t.Fatalf("LastPts changed while ingest not ready: got=%d want=777", s.LastPts)
	}
	if !s.HasLastRTSPRtpTs || s.LastRTSPRtpTs != 888 {
		t.Fatalf("RTP timestamp state changed while ingest not ready: has=%t ts=%d", s.HasLastRTSPRtpTs, s.LastRTSPRtpTs)
	}
	if !s.SentInitNALUs {
		t.Fatal("SentInitNALUs changed while ingest not ready")
	}
	if !s.PendingVideoAUReady {
		t.Fatal("PendingVideoAUReady changed while ingest not ready")
	}
}

func TestHandlePacketDropsCorruptVideoAndRearmsIngestReadiness(t *testing.T) {
	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatal("alloc packet failed")
	}
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()
	if err := pkt.FromData([]byte{0x00, 0x00, 0x01, 0x01, 0x80}); err != nil {
		t.Fatalf("FromData failed: %v", err)
	}
	pkt.SetPts(42)
	pkt.SetDts(42)
	pkt.SetFlags(astiav.NewPacketFlags(astiav.PacketFlagCorrupt))

	s := &streamstate.StreamState{
		RTPEncoder:       struct{}{},
		DescMedia:        &description.Media{Type: description.MediaTypeVideo},
		CachedMediaType:  astiav.MediaTypeVideo,
		CachedCodecID:    astiav.CodecIDH264,
		CachedTimeBase:   astiav.NewRational(1, 90000),
		IngestReadiness:  streamstate.IngestReady,
		LastPts:          777,
		LastRTSPRtpTs:    888,
		HasLastRTSPRtpTs: true,
		SentInitNALUs:    true,
	}

	(&Handler{}).HandlePacket(pkt, s, rtspRuntimeStub{})

	if s.IngestReadiness != streamstate.IngestNotReady {
		t.Fatalf("ingest readiness = %v, want %v", s.IngestReadiness, streamstate.IngestNotReady)
	}
	if s.LastPts != 777 {
		t.Fatalf("LastPts changed while dropping corrupt packet: got=%d want=777", s.LastPts)
	}
	if !s.HasLastRTSPRtpTs || s.LastRTSPRtpTs != 888 {
		t.Fatalf("RTP timestamp state changed while dropping corrupt packet: has=%t ts=%d", s.HasLastRTSPRtpTs, s.LastRTSPRtpTs)
	}
	if !s.SentInitNALUs {
		t.Fatal("SentInitNALUs changed while dropping corrupt packet")
	}
}
