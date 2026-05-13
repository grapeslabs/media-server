package hlswriter

import (
	"fmt"
	"testing"
	"time"
	"videostream/internal/config"

	"github.com/asticode/go-astiav"
)

func TestShouldDropTransitionSegmentKeepsValidSegment(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:  true,
		SegmentFirstVideoWritten:      true,
		SegmentFirstVideoIsKey:        true,
		SegmentFirstVideoHasParamSets: true,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
		SegmentAudioValidPackets: map[int]int64{
			1: 320,
		},
		SegmentAudioInvalidPackets: map[int]int64{
			1: 0,
		},
	}

	drop, reason := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 15.0)
	if drop {
		t.Fatalf("valid transition segment must be kept, got drop reason=%q", reason)
	}
}

func TestShouldDropTransitionSegmentDropsInvalidAudio(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:  true,
		SegmentFirstVideoWritten:      true,
		SegmentFirstVideoIsKey:        true,
		SegmentFirstVideoHasParamSets: true,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
		SegmentAudioValidPackets: map[int]int64{
			1: 64,
		},
		SegmentAudioInvalidPackets: map[int]int64{
			1: 5,
		},
	}

	drop, reason := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 2.3)
	if !drop {
		t.Fatalf("invalid transition segment must be dropped")
	}
	if reason == "" {
		t.Fatalf("expected non-empty drop reason")
	}
}

func TestShouldDropTransitionSegmentKeepsTimingDiscontinuityWithValidAudio(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:    true,
		SegmentAudioTimingDiscontinuity: true,
		SegmentFirstVideoWritten:        true,
		SegmentFirstVideoIsKey:          true,
		SegmentFirstVideoHasParamSets:   true,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
		SegmentAudioValidPackets: map[int]int64{
			1: 128,
		},
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 5.0)
	if drop {
		t.Fatalf("timing-only transition segment with valid audio must be kept")
	}
}

func TestShouldDropTransitionSegmentDropsTooShortTransitionStart(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:  true,
		SegmentFirstVideoWritten:      true,
		SegmentFirstVideoIsKey:        true,
		SegmentFirstVideoHasParamSets: true,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
		SegmentAudioValidPackets: map[int]int64{
			1: 160,
		},
	}

	drop, reason := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 2.4)
	if !drop {
		t.Fatalf("too short transition-start segment must be dropped")
	}
	if reason == "" {
		t.Fatalf("expected non-empty drop reason")
	}
}

func TestShouldDropTransitionSegmentDropsTimingDiscontinuityWithoutValidAudio(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:    true,
		SegmentAudioTimingDiscontinuity: true,
		SegmentFirstVideoWritten:        true,
		SegmentFirstVideoIsKey:          true,
		SegmentFirstVideoHasParamSets:   true,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 5.0)
	if !drop {
		t.Fatalf("timing-only transition segment without valid audio must be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsWithoutCleanVideoStart(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:  true,
		SegmentFirstVideoWritten:      true,
		SegmentFirstVideoIsKey:        true,
		SegmentFirstVideoHasParamSets: false,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
		SegmentAudioValidPackets: map[int]int64{
			1: 256,
		},
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 6.0)
	if !drop {
		t.Fatalf("transition segment without clean video start must be dropped")
	}
}

func TestShouldDropTransitionSegmentKeepsMidSegmentAudioSwitchBoundary(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:  false,
		SegmentEndedByAudioSwitch:     true,
		SegmentFirstVideoWritten:      true,
		SegmentFirstVideoIsKey:        false,
		SegmentFirstVideoHasParamSets: false,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 2.2)
	if drop {
		t.Fatalf("mid-segment audio switch boundary must not be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsShortDirtyAudioSwitchTail(t *testing.T) {
	state := &SegmentState{
		SegmentEndedByAudioSwitch: true,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap:                    map[int]*astiav.Stream{},
		SegmentVideoTSCorrections:    2,
		SegmentStartSignatureChanged: false,
	}

	drop, reason := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 5.4)
	if !drop {
		t.Fatalf("short dirty audio-switch tail must be dropped")
	}
	if reason == "" {
		t.Fatalf("expected non-empty drop reason")
	}
}

func TestShouldDropTransitionSegmentDropsAudioSwitchTailWithInvalidAudioPackets(t *testing.T) {
	state := &SegmentState{
		SegmentEndedByAudioSwitch: true,
		SegmentAudioValidPackets: map[int]int64{
			1: 48,
		},
		SegmentAudioInvalidPackets: map[int]int64{
			1: 3,
		},
	}

	drop, reason := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("audio-switch tail with invalid audio packets must be dropped")
	}
	if reason == "" {
		t.Fatalf("expected non-empty drop reason")
	}
}

func TestShouldDropTransitionSegmentKeepsLongAudioSwitchTailWithoutDamageSignals(t *testing.T) {
	state := &SegmentState{
		SegmentEndedByAudioSwitch: true,
		SegmentAudioValidPackets: map[int]int64{
			1: 256,
		},
	}

	drop, reason := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 14.1)
	if drop {
		t.Fatalf("long clean audio-switch tail must be kept, got reason=%q", reason)
	}
}

func TestShouldDropTransitionSegmentDropsShortTimingDirtyAudioSwitchTail(t *testing.T) {
	state := &SegmentState{
		SegmentEndedByAudioSwitch:       true,
		SegmentAudioTimingDiscontinuity: true,
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 5.4)
	if !drop {
		t.Fatalf("short audio-switch tail with timing discontinuity must be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsShortAudioSwitchTailWithEndSkew(t *testing.T) {
	state := &SegmentState{
		SegmentEndedByAudioSwitch: true,
		SegmentVideoPkts:          100,
		SegmentAudioPkts:          100,
		SegmentLastVideo:          135.233,
		SegmentLastAudio:          135.644,
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 2.67)
	if !drop {
		t.Fatalf("short audio-switch tail with large end skew must be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsSignatureChangedAudioSwitchTail(t *testing.T) {
	state := &SegmentState{
		SegmentEndedByAudioSwitch:    true,
		SegmentStartSignatureChanged: true,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.1)
	if !drop {
		t.Fatalf("signature-changed audio-switch tail must be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsTransitionSegmentWithVideoTSCorrections(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:  true,
		SegmentFirstVideoWritten:      true,
		SegmentFirstVideoIsKey:        true,
		SegmentFirstVideoHasParamSets: true,
		SegmentVideoTSCorrections:     1,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
		SegmentAudioValidPackets: map[int]int64{
			1: 128,
		},
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("transition segment with corrected video DTS/PTS must be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsTransitionSegmentWithAudioTSCorrections(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:  true,
		SegmentFirstVideoWritten:      true,
		SegmentFirstVideoIsKey:        true,
		SegmentFirstVideoHasParamSets: true,
		SegmentAudioTSCorrections:     3,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
		SegmentAudioValidPackets: map[int]int64{
			1: 128,
		},
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("transition segment with audio correction density >= 3 must be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsAudioSwitchTailWithAudioTSCorrections(t *testing.T) {
	state := &SegmentState{
		SegmentEndedByAudioSwitch: true,
		SegmentAudioTSCorrections: 3,
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("audio-switch tail with audio correction density >= 3 must be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsAudioSwitchTailWithTotalTSCorrections(t *testing.T) {
	state := &SegmentState{
		SegmentEndedByAudioSwitch: true,
		SegmentVideoTSCorrections: 2,
		SegmentAudioTSCorrections: 2,
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("audio-switch tail with total correction density >= 4 must be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsTransitionSegmentWithActiveVideoFormatChange(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch:    true,
		SegmentFirstVideoWritten:        true,
		SegmentFirstVideoIsKey:          true,
		SegmentFirstVideoHasParamSets:   true,
		SegmentActiveVideoFormatChanged: true,
		OutStreamMedia: map[int]astiav.MediaType{
			0: astiav.MediaTypeVideo,
		},
		StreamMap: map[int]*astiav.Stream{},
		SegmentAudioValidPackets: map[int]int64{
			1: 128,
		},
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("transition segment with active video format change must be dropped")
	}
}

func TestShouldDropTransitionSegmentDropsNonTransitionSegmentWithActiveVideoFormatChange(t *testing.T) {
	state := &SegmentState{
		SegmentActiveVideoFormatChanged: true,
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("segment with active video format change must be dropped even outside audio transition")
	}
}

func TestShouldAbortTransitionSegmentEarlyOnTransitionCorrectionStorm(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch: true,
		SegmentVideoTSCorrections:    transitionEarlyAbortVideoCorrections,
	}

	abort, reason := shouldAbortTransitionSegmentEarly(state, &config.StreamConfig{SegmentDuration: 10}, 1.2)
	if !abort {
		t.Fatalf("transition correction storm must trigger early abort")
	}
	if reason == "" {
		t.Fatalf("expected non-empty early abort reason")
	}
}

func TestShouldAbortTransitionSegmentEarlyOnDirtyRollbackCorrection(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch: true,
		SegmentTransitionRollback:    true,
		SegmentVideoTSCorrections:    1,
	}

	abort, reason := shouldAbortTransitionSegmentEarly(state, &config.StreamConfig{SegmentDuration: 10}, 1.2)
	if !abort {
		t.Fatalf("dirty rollback correction must trigger early abort")
	}
	if reason == "" {
		t.Fatalf("expected non-empty early abort reason")
	}
}

func TestShouldAbortOpenTransitionSegmentUsesElapsedSegmentAge(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	now := time.Now()
	state := &SegmentState{
		Ctx:                          ctx,
		SegmentStartTime:             now.Add(-2 * time.Second),
		SegmentTransitionAudioSwitch: true,
		SegmentTransitionRollback:    true,
		SegmentVideoTSCorrections:    1,
	}

	abort, reason := ShouldAbortOpenTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, now)
	if !abort {
		t.Fatalf("open dirty rollback transition must become abortable from elapsed runtime state")
	}
	if reason == "" {
		t.Fatalf("expected non-empty early abort reason")
	}
}

func TestShouldAbortTransitionSegmentEarlyOnInvalidTransitionAudio(t *testing.T) {
	state := &SegmentState{
		SegmentTransitionAudioSwitch: true,
		SegmentAudioValidPackets: map[int]int64{
			1: 4,
		},
		SegmentAudioInvalidPackets: map[int]int64{
			1: 1,
		},
	}

	abort, reason := shouldAbortTransitionSegmentEarly(state, &config.StreamConfig{SegmentDuration: 10}, 0.2)
	if !abort {
		t.Fatalf("invalid transition audio must trigger early abort")
	}
	if reason == "" {
		t.Fatalf("expected non-empty early abort reason")
	}
}

func TestShouldDropTransitionSegmentDropsMixedVideoRollbackDuringAudioTransition(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	video := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeVideo, astiav.CodecIDH264)
	video.CodecParameters().SetWidth(1920)
	video.CodecParameters().SetHeight(1080)
	video.CodecParameters().SetProfile(astiav.ProfileH264Main)

	audio := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeAudio, astiav.CodecIDMp2)
	audio.CodecParameters().SetSampleRate(44100)
	audio.CodecParameters().SetChannelLayout(astiav.ChannelLayoutStereo)

	state := &SegmentState{
		SegmentTransitionAudioSwitch:  true,
		SegmentFirstVideoWritten:      true,
		SegmentFirstVideoIsKey:        true,
		SegmentFirstVideoHasParamSets: true,
		StreamMap: map[int]*astiav.Stream{
			0: video,
			1: audio,
		},
		OutStreamMedia: map[int]astiav.MediaType{
			video.Index(): astiav.MediaTypeVideo,
			audio.Index(): astiav.MediaTypeAudio,
		},
		SegmentAudioValidPackets: map[int]int64{
			1: 128,
		},
		AudioTransitionBaseAudioSignature:   fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDAac, 48000, 2),
		AudioTransitionBaseVideoSignature:   fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1920, 1080, astiav.ProfileH264Main),
		AudioTransitionTargetAudioSignature: fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDMp2, 44100, 2),
		AudioTransitionTargetVideoSignature: fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1280, 720, astiav.ProfileH264High),
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("mixed video rollback during audio transition must be dropped")
	}
}

func TestShouldDropTransitionSegmentKeepsAudioOnlyStableTransition(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	video := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeVideo, astiav.CodecIDH264)
	video.CodecParameters().SetWidth(1920)
	video.CodecParameters().SetHeight(1080)
	video.CodecParameters().SetProfile(astiav.ProfileH264Main)

	audio := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeAudio, astiav.CodecIDMp2)
	audio.CodecParameters().SetSampleRate(44100)
	audio.CodecParameters().SetChannelLayout(astiav.ChannelLayoutStereo)

	state := &SegmentState{
		SegmentTransitionAudioSwitch:  true,
		SegmentFirstVideoWritten:      true,
		SegmentFirstVideoIsKey:        true,
		SegmentFirstVideoHasParamSets: true,
		StreamMap: map[int]*astiav.Stream{
			0: video,
			1: audio,
		},
		OutStreamMedia: map[int]astiav.MediaType{
			video.Index(): astiav.MediaTypeVideo,
			audio.Index(): astiav.MediaTypeAudio,
		},
		SegmentAudioValidPackets: map[int]int64{
			1: 128,
		},
		AudioTransitionBaseAudioSignature:   fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDAac, 48000, 2),
		AudioTransitionBaseVideoSignature:   fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1920, 1080, astiav.ProfileH264Main),
		AudioTransitionTargetAudioSignature: fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDMp2, 44100, 2),
		AudioTransitionTargetVideoSignature: fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1920, 1080, astiav.ProfileH264Main),
	}

	drop, reason := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if drop {
		t.Fatalf("audio-only stable transition must be kept, got reason=%q", reason)
	}
}

func TestShouldDropTransitionSegmentDropsMixedTransitionSequenceWithoutTransitionFlag(t *testing.T) {
	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}
	defer ctx.Free()

	video := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeVideo, astiav.CodecIDH264)
	video.CodecParameters().SetWidth(1920)
	video.CodecParameters().SetHeight(1080)
	video.CodecParameters().SetProfile(astiav.ProfileH264Main)

	audio := newCodecSignatureTestStream(t, ctx, astiav.MediaTypeAudio, astiav.CodecIDMp2)
	audio.CodecParameters().SetSampleRate(44100)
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
		AudioTransitionBaseAudioSignature:   fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDAac, 48000, 2),
		AudioTransitionBaseVideoSignature:   fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1920, 1080, astiav.ProfileH264Main),
		AudioTransitionTargetAudioSignature: fmt.Sprintf("a:%d:%d:%d", astiav.CodecIDMp2, 44100, 2),
		AudioTransitionTargetVideoSignature: fmt.Sprintf("v:%d:%d:%d:%d", astiav.CodecIDH264, 1280, 720, astiav.ProfileH264High),
	}

	drop, _ := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("mixed transition sequence segment must be dropped even without transition flag")
	}
}

func TestShouldDropTransitionSegmentDropsTransitionSequenceWithInvalidAudio(t *testing.T) {
	state := &SegmentState{
		AudioTransitionBaseAudioSignature:   "a:86017:48000:2",
		AudioTransitionBaseVideoSignature:   "v:27:1920:1080:77",
		AudioTransitionTargetAudioSignature: "a:86016:44100:2",
		AudioTransitionTargetVideoSignature: "v:27:1280:720:100",
		SegmentAudioValidPackets: map[int]int64{
			1: 32,
		},
		SegmentAudioInvalidPackets: map[int]int64{
			1: 2,
		},
	}

	drop, reason := shouldDropTransitionSegment(state, &config.StreamConfig{SegmentDuration: 10}, 10.0)
	if !drop {
		t.Fatalf("transition sequence segment with invalid audio must be dropped")
	}
	if reason == "" {
		t.Fatalf("expected non-empty drop reason")
	}
}

func TestSuppressReconnectForTransitionDrop(t *testing.T) {
	state := &SegmentState{
		SegmentHealthState: SegmentHealthState{
			NeedInputReconnect:     true,
			NeedInputReconnectInfo: "unstable switch transition",
		},
	}

	suppressReconnectForTransitionDrop(state)
	if state.NeedInputReconnect {
		t.Fatalf("NeedInputReconnect must be false after suppression")
	}
	if state.NeedInputReconnectInfo != "" {
		t.Fatalf("NeedInputReconnectInfo must be cleared after suppression")
	}
}
