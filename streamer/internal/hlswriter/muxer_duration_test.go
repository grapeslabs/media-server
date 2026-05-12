package hlswriter

import (
	"math"
	"strings"
	"testing"
	"time"
	"videostream/internal/config"
)

func TestUpdateWallclockVideoTimestampPreferenceReportsMismatchWithoutEnablingWallclock(t *testing.T) {
	state := &SegmentState{}
	sc := &config.StreamConfig{StreamUID: "uid_wall_enable"}

	now := time.Unix(10_000, 0)
	start := now.Add(-20 * time.Second)

	if updateWallclockVideoTimestampPreference(state, sc, "seg.ts", 13.333, 1024, start, now) {
		t.Fatalf("clean mismatch must not force segment drop")
	}
	if state.PreferWallclockVideoTS {
		t.Fatalf("clean mismatch must not enable wall-clock video mode")
	}
}

func TestUpdateWallclockVideoTimestampPreferenceStaysEnabledWhenDurationsRecover(t *testing.T) {
	state := &SegmentState{
		PreferWallclockVideoTS: true,
	}
	sc := &config.StreamConfig{StreamUID: "uid_wall_sticky"}

	now := time.Unix(20_000, 0)
	for i := 0; i < 5; i++ {
		start := now.Add(-10 * time.Second)
		if updateWallclockVideoTimestampPreference(state, sc, "seg.ts", 10.0, 1024, start, now) {
			t.Fatalf("clean steady segment must not force segment drop")
		}
		now = now.Add(11 * time.Second)
	}
	if !state.PreferWallclockVideoTS {
		t.Fatalf("wall-clock mode must remain enabled until explicit state reset")
	}
}

func TestUpdateWallclockVideoTimestampPreferenceNoDataDoesNothing(t *testing.T) {
	state := &SegmentState{
		PreferWallclockVideoTS: true,
	}
	now := time.Unix(30_000, 0)
	start := now.Add(-20 * time.Second)

	if updateWallclockVideoTimestampPreference(state, nil, "seg.ts", 13.333, 0, start, now) {
		t.Fatalf("no-data segment must not force segment drop")
	}
	if !state.PreferWallclockVideoTS {
		t.Fatalf("state changed unexpectedly")
	}
}

func TestUpdateWallclockVideoTimestampPreferenceDropsDirtyRecoveryMismatch(t *testing.T) {
	state := &SegmentState{
		PendingDiscontinuity: true,
	}
	sc := &config.StreamConfig{StreamUID: "uid_wall_drop"}

	now := time.Unix(40_000, 0)
	start := now.Add(-22 * time.Second)

	if !updateWallclockVideoTimestampPreference(state, sc, "seg.ts", 11.0, 1024, start, now) {
		t.Fatalf("dirty recovery mismatch must request segment drop")
	}
	if state.PreferWallclockVideoTS {
		t.Fatalf("dirty recovery mismatch must not enable wall-clock salvage mode")
	}
}

func TestUpdateWallclockVideoTimestampPreferenceDropsStrictRecoveryMismatchBelowLegacyRatio(t *testing.T) {
	state := &SegmentState{
		PostMismatchRecoveryGuard: true,
	}
	sc := &config.StreamConfig{StreamUID: "uid_wall_strict_drop"}

	now := time.Unix(45_000, 0)
	start := now.Add(-14 * time.Second)

	if !updateWallclockVideoTimestampPreference(state, sc, "seg.ts", 11.692, 1024, start, now) {
		t.Fatalf("strict recovery mismatch must request segment drop below legacy 1.2 ratio threshold")
	}
	if state.PreferWallclockVideoTS {
		t.Fatalf("strict recovery mismatch must not enable wall-clock salvage mode")
	}
}

func TestDeriveSegmentDurationUsesNextStartForNormalRotation(t *testing.T) {
	state := &SegmentState{
		FirstPTS:         100,
		LastPTS:          109.2,
		SegmentStartTime: time.Unix(50_000, 0).Add(-10 * time.Second),
	}
	sc := &config.StreamConfig{SegmentDuration: 10}
	now := time.Unix(50_000, 0)

	got := deriveSegmentDuration(state, sc, 110.0, 2048, now)
	if math.Abs(got.value-10.0) > 1e-6 {
		t.Fatalf("duration = %.3f, want 10.000", got.value)
	}
	if got.source != "next_start_pts" {
		t.Fatalf("source = %q, want next_start_pts", got.source)
	}
	if !got.canSnapToTarget {
		t.Fatalf("expected canSnapToTarget=true for next_start source")
	}
}

func TestDeriveSegmentDurationUsesWallClockWhenNoPTS(t *testing.T) {
	now := time.Unix(60_000, 0)
	state := &SegmentState{
		FirstPTS:         200,
		LastPTS:          200,
		SegmentStartTime: now.Add(-3 * time.Second),
	}
	sc := &config.StreamConfig{SegmentDuration: 10}

	got := deriveSegmentDuration(state, sc, 0, 1024, now)
	if math.Abs(got.value-3.0) > 1e-6 {
		t.Fatalf("duration = %.3f, want 3.000", got.value)
	}
	if got.source != "wall_clock_no_pts" {
		t.Fatalf("source = %q, want wall_clock_no_pts", got.source)
	}
	if got.canSnapToTarget {
		t.Fatalf("unexpected canSnapToTarget=true for wall-clock fallback")
	}
}

func TestDeriveSegmentDurationUsesMuxSpanOverrideWhenNextStartTooShort(t *testing.T) {
	now := time.Unix(70_000, 0)
	state := &SegmentState{
		FirstPTS:          100,
		LastPTS:           103,
		SegmentStartTime:  now.Add(-12 * time.Second),
		SegmentVideoPkts:  300,
		SegmentFirstVideo: 100,
		SegmentLastVideo:  112,
	}
	sc := &config.StreamConfig{SegmentDuration: 10}

	got := deriveSegmentDuration(state, sc, 102.0, 4096, now)
	if math.Abs(got.value-12.0) > 1e-6 {
		t.Fatalf("duration = %.3f, want 12.000", got.value)
	}
	if !strings.HasPrefix(got.source, "mux_span_override_") {
		t.Fatalf("source = %q, want mux_span_override_*", got.source)
	}
	if got.canSnapToTarget {
		t.Fatalf("unexpected canSnapToTarget=true after override")
	}
}

func TestDeriveSegmentDurationUsesMuxSpanWhenNextStartHidesExtraMedia(t *testing.T) {
	now := time.Unix(75_000, 0)
	state := &SegmentState{
		FirstPTS:          100,
		LastPTS:           110,
		SegmentStartTime:  now.Add(-14 * time.Second),
		SegmentVideoPkts:  250,
		SegmentFirstVideo: 100,
		SegmentLastVideo:  110,
		SegmentAudioPkts:  460,
		SegmentFirstAudio: 103.9,
		SegmentLastAudio:  113.9,
	}
	sc := &config.StreamConfig{SegmentDuration: 10}

	got := deriveSegmentDuration(state, sc, 110.0, 4096, now)
	if math.Abs(got.value-13.9) > 1e-6 {
		t.Fatalf("duration = %.3f, want 13.900", got.value)
	}
	if !strings.HasPrefix(got.source, "mux_span_override_") {
		t.Fatalf("source = %q, want mux_span_override_*", got.source)
	}
	if got.canSnapToTarget {
		t.Fatalf("unexpected canSnapToTarget=true after mux-span override")
	}
}

func TestDeriveSegmentDurationUsesMuxSpanWhenNextStartExtendsPastMedia(t *testing.T) {
	now := time.Unix(77_000, 0)
	state := &SegmentState{
		FirstPTS:          200,
		LastPTS:           212.5,
		SegmentStartTime:  now.Add(-12 * time.Second),
		SegmentVideoPkts:  250,
		SegmentFirstVideo: 200,
		SegmentLastVideo:  210,
		SegmentAudioPkts:  460,
		SegmentFirstAudio: 200.04,
		SegmentLastAudio:  210.04,
	}
	sc := &config.StreamConfig{SegmentDuration: 10}

	got := deriveSegmentDuration(state, sc, 212.5, 4096, now)
	if math.Abs(got.value-10.04) > 1e-6 {
		t.Fatalf("duration = %.3f, want 10.040", got.value)
	}
	if got.source != "mux_span_override_next_start_pts" {
		t.Fatalf("source = %q, want mux_span_override_next_start_pts", got.source)
	}
	if got.canSnapToTarget {
		t.Fatalf("unexpected canSnapToTarget=true after factual mux-span override")
	}
}

func TestDeriveSegmentDurationKeepsVideoOnlyNearTargetSnapCandidate(t *testing.T) {
	now := time.Unix(77_250, 0)
	state := &SegmentState{
		FirstPTS:          156.353333,
		LastPTS:           166.393333,
		SegmentStartTime:  now.Add(-10 * time.Second),
		SegmentVideoPkts:  249,
		SegmentFirstVideo: 156.353333,
		SegmentLastVideo:  166.313333,
	}
	sc := &config.StreamConfig{SegmentDuration: 10}

	got := deriveSegmentDuration(state, sc, 166.393333, 4096, now)
	if math.Abs(got.value-10.040) > 1e-6 {
		t.Fatalf("duration = %.3f, want next-start candidate 10.040", got.value)
	}
	if got.source != "next_start_pts" {
		t.Fatalf("source = %q, want next_start_pts", got.source)
	}
	if !segmentDurationCanSnapVideoOnlyTarget(state, sc, got, got.value) {
		t.Fatalf("near-target video-only duration must be eligible for final target snap")
	}
}

func TestDeriveSegmentDurationUsesMuxSpanForSmallFactualDrift(t *testing.T) {
	now := time.Unix(77_500, 0)
	state := &SegmentState{
		FirstPTS:          300,
		LastPTS:           310,
		SegmentStartTime:  now.Add(-10 * time.Second),
		SegmentVideoPkts:  250,
		SegmentFirstVideo: 300,
		SegmentLastVideo:  310,
		SegmentAudioPkts:  469,
		SegmentFirstAudio: 300.134,
		SegmentLastAudio:  310.144,
	}
	sc := &config.StreamConfig{SegmentDuration: 10}

	got := deriveSegmentDuration(state, sc, 310.0, 4096, now)
	if math.Abs(got.value-10.144) > 1e-6 {
		t.Fatalf("duration = %.3f, want factual mux span 10.144", got.value)
	}
	if got.source != "mux_span_override_next_start_pts" {
		t.Fatalf("source = %q, want mux_span_override_next_start_pts", got.source)
	}
	if got.canSnapToTarget {
		t.Fatalf("unexpected canSnapToTarget=true after factual mux-span override")
	}
}

func TestSegmentDurationSnapWouldCutMediaUsesObservedPacketEnd(t *testing.T) {
	state := &SegmentState{
		FirstPTS:          156.313333,
		SegmentVideoPkts:  246,
		SegmentFirstVideo: 156.353333,
		SegmentLastVideo:  166.193333,
		SegmentAudioPkts:  298,
		SegmentFirstAudio: 156.313333,
		SegmentLastAudio:  166.905400,
	}

	if !segmentDurationSnapWouldCutMedia(state, 10.0) {
		t.Fatalf("target snap must not cut observed audio packet end beyond tolerance")
	}

	state.SegmentLastAudio = 166.804000
	if segmentDurationSnapWouldCutMedia(state, 10.0) {
		t.Fatalf("target snap within tolerance should remain allowed")
	}
}

func TestDeriveSegmentDurationUsesMuxSpanWhenWallClockRejectsSparseNextStart(t *testing.T) {
	now := time.Unix(78_000, 0)
	state := &SegmentState{
		FirstPTS:          10.074,
		LastPTS:           20.148,
		SegmentStartTime:  now.Add(-10 * time.Second),
		SegmentVideoPkts:  201,
		SegmentFirstVideo: 10.074,
		SegmentLastVideo:  20.148,
	}
	sc := &config.StreamConfig{SegmentDuration: 10}

	got := deriveSegmentDuration(state, sc, 30.222, 4096, now)
	if math.Abs(got.value-10.074) > 1e-6 {
		t.Fatalf("duration = %.3f, want 10.074", got.value)
	}
	if got.source != "mux_span_override_next_start_pts" {
		t.Fatalf("source = %q, want mux_span_override_next_start_pts", got.source)
	}
	if got.canSnapToTarget {
		t.Fatalf("unexpected canSnapToTarget=true after factual mux-span override")
	}
}

func TestDeriveSegmentDurationKeepsConsistentLongSegment(t *testing.T) {
	now := time.Unix(80_000, 0)
	state := &SegmentState{
		FirstPTS:          500,
		LastPTS:           515,
		SegmentStartTime:  now.Add(-15 * time.Second),
		SegmentVideoPkts:  450,
		SegmentFirstVideo: 500,
		SegmentLastVideo:  515,
	}
	sc := &config.StreamConfig{SegmentDuration: 10}

	got := deriveSegmentDuration(state, sc, 0, 8192, now)
	if math.Abs(got.value-15.0) > 1e-6 {
		t.Fatalf("duration = %.3f, want 15.000", got.value)
	}
	if got.source != "pts_span" {
		t.Fatalf("source = %q, want pts_span", got.source)
	}
}

func TestDeriveSegmentDurationSkipsWallOverrideOnPendingDiscontinuity(t *testing.T) {
	now := time.Unix(90_000, 0)
	state := &SegmentState{
		FirstPTS:             100,
		LastPTS:              112,
		SegmentStartTime:     now.Add(-5 * time.Second),
		PendingDiscontinuity: true,
	}
	sc := &config.StreamConfig{SegmentDuration: 10}

	got := deriveSegmentDuration(state, sc, 0, 4096, now)
	if got.source != "pts_span" {
		t.Fatalf("source = %q, want pts_span", got.source)
	}
	if math.Abs(got.value-12.0) > 1e-6 {
		t.Fatalf("duration = %.3f, want 12.000", got.value)
	}
}

func TestShouldForceDiscontinuityByCodecSignature(t *testing.T) {
	state := &SegmentState{
		SegmentPublicationState: SegmentPublicationState{
			LastPublishedCodecSignature:    "a:86017:48000:2|v:27:1920:1080",
			HasLastPublishedCodecSignature: true,
		},
	}

	if !shouldForceDiscontinuityByCodecSignature(state, "a:86016:44100:2|v:27:1280:720") {
		t.Fatalf("expected discontinuity for signature change")
	}
	if shouldForceDiscontinuityByCodecSignature(state, "a:86017:48000:2|v:27:1920:1080") {
		t.Fatalf("did not expect discontinuity for identical signature")
	}

	state.PendingDiscontinuity = true
	if shouldForceDiscontinuityByCodecSignature(state, "a:86016:44100:2|v:27:1280:720") {
		t.Fatalf("pending discontinuity must suppress extra forced discontinuity")
	}
}

func TestShouldForceDiscontinuityByCodecSignatureSuppressesAudioPresenceFlap(t *testing.T) {
	state := &SegmentState{
		SegmentPublicationState: SegmentPublicationState{
			LastPublishedCodecSignature:    "a:86017:48000:2|v:27:1920:1080",
			HasLastPublishedCodecSignature: true,
		},
	}

	if shouldForceDiscontinuityByCodecSignature(state, "v:27:1920:1080") {
		t.Fatalf("audio presence flap with stable video must not force discontinuity")
	}
	// Simulate segment publish: signature cache now reflects a temporary
	// video-only segment. Returning audio in the next segment must still stay
	// discontinuity-free while video format is unchanged.
	state.LastPublishedCodecSignature = "v:27:1920:1080"
	if shouldForceDiscontinuityByCodecSignature(state, "a:86016:44100:2|v:27:1920:1080") {
		t.Fatalf("audio return or audio-only codec change with stable video must not force discontinuity")
	}
}

func TestShouldForceDiscontinuityByCodecSignatureIgnoresUnknownVideoProfileJitter(t *testing.T) {
	state := &SegmentState{
		SegmentPublicationState: SegmentPublicationState{
			LastPublishedCodecSignature:    "a:86017:48000:2|v:173:2560:1440",
			HasLastPublishedCodecSignature: true,
		},
	}

	if shouldForceDiscontinuityByCodecSignature(state, "a:86017:48000:2|v:173:2560:1440:1") {
		t.Fatalf("unknown->known profile jitter with unchanged codec/geometry must not force discontinuity")
	}
	if shouldForceDiscontinuityByCodecSignature(state, "a:86017:48000:2|v:173:2560:1440:2") {
		t.Fatalf("unknown->known profile jitter must remain discontinuity-free")
	}
}

func TestCleanDiscontinuitiesHeaderBoundaryDeduplicates(t *testing.T) {
	pl := []string{
		"#EXTM3U",
		"#EXT-X-VERSION:8",
		"#EXT-X-DISCONTINUITY",
		"#EXT-X-MEDIA-SEQUENCE:1",
		"#EXT-X-DISCONTINUITY",
		"#EXTINF:10.000,",
		"a.ts",
	}
	got := cleanDiscontinuities(pl, findFirstExtinfIndex(pl))

	disCnt := 0
	for _, l := range got {
		if l == "#EXT-X-DISCONTINUITY" {
			disCnt++
		}
	}
	if disCnt != 1 {
		t.Fatalf("discontinuity lines = %d, want 1; playlist=%v", disCnt, got)
	}
}
