package hlswriter

import (
	"fmt"
	"strings"
	"testing"

	"github.com/asticode/go-astiav"
)

func TestSegmentViolatesAudioTransitionSequence(t *testing.T) {
	audioSig := func(codec astiav.CodecID, sampleRate int) string {
		return fmt.Sprintf("a:%d:%d:%d", codec, sampleRate, 2)
	}
	videoSig := func(codec astiav.CodecID, width, height int, profile astiav.Profile) string {
		return fmt.Sprintf("v:%d:%d:%d:%d", codec, width, height, profile)
	}

	cases := []struct {
		name         string
		audioCodec   astiav.CodecID
		audioRate    int
		videoWidth   int
		videoHeight  int
		videoProfile astiav.Profile
		baseAudio    string
		baseVideo    string
		targetAudio  string
		targetVideo  string
		wantDrop     bool
		wantReason   string
	}{
		{
			name:         "drops when audio is target but video diverged from target",
			audioCodec:   astiav.CodecIDMp2,
			audioRate:    44100,
			videoWidth:   1920,
			videoHeight:  1080,
			videoProfile: astiav.ProfileH264Main,
			targetAudio:  audioSig(astiav.CodecIDMp2, 44100),
			targetVideo:  videoSig(astiav.CodecIDH264, 1280, 720, astiav.ProfileH264High),
			wantDrop:     true,
			wantReason:   "audio target stable but video signature diverged",
		},
		{
			name:         "drops when audio is base rollback but video diverged from base",
			audioCodec:   astiav.CodecIDAac,
			audioRate:    48000,
			videoWidth:   1280,
			videoHeight:  720,
			videoProfile: astiav.ProfileH264High,
			baseAudio:    audioSig(astiav.CodecIDAac, 48000),
			baseVideo:    videoSig(astiav.CodecIDH264, 1920, 1080, astiav.ProfileH264Main),
			wantDrop:     true,
			wantReason:   "audio base rollback with mismatched video signature",
		},
		{
			name:         "keeps segment when current signatures match target pair",
			audioCodec:   astiav.CodecIDMp2,
			audioRate:    44100,
			videoWidth:   1280,
			videoHeight:  720,
			videoProfile: astiav.ProfileH264High,
			targetAudio:  audioSig(astiav.CodecIDMp2, 44100),
			targetVideo:  videoSig(astiav.CodecIDH264, 1280, 720, astiav.ProfileH264High),
			wantDrop:     false,
		},
		{
			name:         "keeps segment when current signatures match base pair",
			audioCodec:   astiav.CodecIDAac,
			audioRate:    48000,
			videoWidth:   1920,
			videoHeight:  1080,
			videoProfile: astiav.ProfileH264Main,
			baseAudio:    audioSig(astiav.CodecIDAac, 48000),
			baseVideo:    videoSig(astiav.CodecIDH264, 1920, 1080, astiav.ProfileH264Main),
			wantDrop:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := astiav.AllocFormatContext()
			if ctx == nil {
				t.Fatalf("AllocFormatContext() returned nil")
			}
			defer ctx.Free()

			video := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeVideo, astiav.CodecIDH264)
			video.CodecParameters().SetWidth(tc.videoWidth)
			video.CodecParameters().SetHeight(tc.videoHeight)
			video.CodecParameters().SetProfile(tc.videoProfile)

			audio := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeAudio, tc.audioCodec)
			audio.CodecParameters().SetSampleRate(tc.audioRate)
			audio.CodecParameters().SetChannelLayout(astiav.ChannelLayoutStereo)

			state := &SegmentState{
				StreamMap: map[int]*astiav.Stream{
					0: video,
					1: audio,
				},
				OutStreamMedia: map[int]astiav.MediaType{
					video.Index(): astiav.MediaTypeVideo,
					audio.Index(): astiav.MediaTypeAudio,
				},
				AudioTransitionBaseAudioSignature:   tc.baseAudio,
				AudioTransitionBaseVideoSignature:   tc.baseVideo,
				AudioTransitionTargetAudioSignature: tc.targetAudio,
				AudioTransitionTargetVideoSignature: tc.targetVideo,
			}

			drop, reason := segmentViolatesAudioTransitionSequence(state)
			if drop != tc.wantDrop {
				t.Fatalf("drop = %t, want %t (reason=%q)", drop, tc.wantDrop, reason)
			}
			if tc.wantReason != "" && !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("reason %q must contain %q", reason, tc.wantReason)
			}
		})
	}
}
