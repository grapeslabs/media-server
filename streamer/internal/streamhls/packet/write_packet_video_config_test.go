package packet

import (
	"fmt"
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func TestVideoConfigReadyForStartWithFallback_TranscodeBypassAfterTimeout(t *testing.T) {
	segState := &hlswriter.SegmentState{
		VideoConfigWaitSince: time.Now().Add(-15 * time.Second),
	}
	s := &StreamState{
		UseTranscode:     true,
		TranscodeCodecID: astiav.CodecIDH264,
		CachedMediaType:  astiav.MediaTypeVideo,
		CachedCodecID:    astiav.CodecIDH264,
	}
	sc := &config.StreamConfig{
		StreamUID:       "uid_video_cfg_bypass",
		SegmentDuration: 6,
	}

	got := videoConfigReadyForStartWithFallback(segState, s, sc, nil)
	if got {
		t.Fatalf("expected strict startup gate to stay false after timeout")
	}
	if segState.VideoConfigWaitSince.IsZero() {
		t.Fatalf("expected wait marker to remain set while strict gate is blocked")
	}
}

func TestVideoConfigReadyForStartWithFallback_TranscodeStillWaiting(t *testing.T) {
	segState := &hlswriter.SegmentState{
		VideoConfigWaitSince: time.Now().Add(-2 * time.Second),
	}
	s := &StreamState{
		UseTranscode:     true,
		TranscodeCodecID: astiav.CodecIDH264,
		CachedMediaType:  astiav.MediaTypeVideo,
		CachedCodecID:    astiav.CodecIDH264,
	}
	sc := &config.StreamConfig{
		StreamUID:       "uid_video_cfg_wait",
		SegmentDuration: 10,
	}

	got := videoConfigReadyForStartWithFallback(segState, s, sc, nil)
	if got {
		t.Fatalf("expected fallback readiness to stay false before timeout")
	}
}

func TestVideoConfigReadyForStartWithFallbackStartupGateStrictMatrix(t *testing.T) {
	cases := []struct {
		name    string
		codecID astiav.CodecID
		payload []byte
	}{
		{
			name:    "h264_non_ready_startup_packet",
			codecID: astiav.CodecIDH264,
			payload: []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84},
		},
		{
			name:    "hevc_non_ready_startup_packet",
			codecID: astiav.CodecIDHevc,
			payload: []byte{0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0x9A, 0x22},
		},
	}
	waits := []time.Duration{
		21 * time.Second,
		45 * time.Second,
	}

	for _, tc := range cases {
		tc := tc
		for _, waited := range waits {
			waited := waited
			t.Run(fmt.Sprintf("%s_wait_%ds", tc.name, int(waited.Seconds())), func(t *testing.T) {
				fc, streams := makeTestStreams(t, []testStreamDef{
					{media: astiav.MediaTypeVideo, codec: tc.codecID, timeBase: astiav.NewRational(1, 90000)},
				})
				defer fc.Free()

				video := (*StreamState)(nil)
				for _, ss := range streams {
					if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
						video = ss
						break
					}
				}
				if video == nil {
					t.Fatalf("video stream state missing")
				}
				video.UseTranscode = true
				video.TranscodeCodecID = tc.codecID
				video.CachedMediaType = astiav.MediaTypeVideo
				video.CachedCodecID = tc.codecID

				pkt := newPacketWithPayload(t, tc.payload)
				defer func() {
					pkt.Unref()
					pkt.Free()
				}()
				pkt.SetFlags(astiav.PacketFlags(1))

				segState := &hlswriter.SegmentState{
					VideoConfigWaitSince: time.Now().Add(-waited),
				}
				sc := &config.StreamConfig{
					StreamUID:       "uid_video_cfg_startup_gate_matrix",
					SegmentDuration: 10,
				}

				if videoConfigReadyForStart(segState, video, pkt) {
					t.Fatalf("strict startup config readiness must stay false for %s", tc.name)
				}
				if videoConfigReadyForStartWithFallback(segState, video, sc, pkt) {
					t.Fatalf("fallback must not bypass strict startup config readiness for %s", tc.name)
				}
				if segState.VideoConfigWaitSince.IsZero() {
					t.Fatalf("wait marker must remain set while fallback is blocked for %s", tc.name)
				}
			})
		}
	}
}
