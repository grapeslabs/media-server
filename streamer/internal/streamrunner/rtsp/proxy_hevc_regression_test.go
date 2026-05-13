package rtsp

import (
	"testing"

	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
)

func TestCASE_C_ProxyHEVC_RTSPProxyMustNotSurfaceFFmpegDecodeErrorsOrNonMonotonicDTS(t *testing.T) {
	t.Run("CASE-C proxy_hevc", func(t *testing.T) {
		t.Helper()

		// Production regression gate: RTSP proxy output must be blocked until HEVC
		// decoder init param-sets (VPS/SPS/PPS) are complete, and RTP timestamps must
		// remain strictly monotonic at the proxy boundary.

		pkt := astiav.AllocPacket()
		if pkt == nil {
			t.Fatal("AllocPacket returned nil")
		}
		defer func() {
			pkt.Unref()
			pkt.Free()
		}()
		// HEVC IDR (type 19) without in-band param sets.
		if err := pkt.FromData([]byte{0x00, 0x00, 0x01, 0x26, 0x01}); err != nil {
			t.Fatalf("FromData failed: %v", err)
		}

		s := &streamstate.StreamState{
			RTPEncoder:      struct{}{},
			DescMedia:       &description.Media{Type: description.MediaTypeVideo},
			CachedMediaType: astiav.MediaTypeVideo,
			CachedCodecID:   astiav.CodecIDHevc,
			CachedTimeBase:  astiav.NewRational(1, 90000),
			IngestReadiness: streamstate.IngestReady,
			SentInitNALUs:   true,
		}

		// Incomplete init param sets must block output emission.
		s.SentInitNALUs = false
		if hasCompleteRTSPInitNALUs(s, astiav.CodecIDHevc) {
			t.Fatalf("precondition failed: HEVC init param sets must start incomplete")
		}

		pkt.SetPts(100)
		pkt.SetDts(100)
		(&Handler{}).HandlePacket(pkt, s, rtspRuntimeStub{})
		if s.SentInitNALUs {
			t.Fatalf("CASE_C: init-NALs must not be consumed when param sets are incomplete")
		}

		// Timestamp progression must remain strictly monotonic even when inputs go backward.
		first := normalizeRTSPRtpTimestamp(s, 1000, 4)
		second := normalizeRTSPRtpTimestamp(s, 1000, 4)
		third := normalizeRTSPRtpTimestamp(s, 999, 4)
		if !(first < second && second < third) {
			t.Fatalf("CASE_C: RTP timestamp must be strictly monotonic; got first=%d second=%d third=%d", first, second, third)
		}

		// Complete HEVC param sets via in-band updates and ensure readiness becomes true.
		updateRTSPParamSets(s, astiav.CodecIDHevc, []byte{0x00, 0x00, 0x01, 0x42, 0x01}) // SPS
		updateRTSPParamSets(s, astiav.CodecIDHevc, []byte{0x00, 0x00, 0x01, 0x44, 0x01}) // PPS
		updateRTSPParamSets(s, astiav.CodecIDHevc, []byte{0x00, 0x00, 0x01, 0x40, 0x01}) // VPS
		if !hasCompleteRTSPInitNALUs(s, astiav.CodecIDHevc) {
			t.Fatalf("CASE_C: HEVC init param sets must be complete after VPS+SPS+PPS")
		}
	})
}
