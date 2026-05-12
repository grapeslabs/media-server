package packet

import (
	"strings"
	"testing"
	"time"
	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/mediaaudio"

	"github.com/asticode/go-astiav"
)

type testStreamDef struct {
	media      astiav.MediaType
	codec      astiav.CodecID
	sampleRate int
	channels   int
	timeBase   astiav.Rational
}

func makeTestStreams(t *testing.T, defs []testStreamDef) (*astiav.FormatContext, map[int]*StreamState) {
	t.Helper()

	fc := astiav.AllocFormatContext()
	if fc == nil {
		t.Fatalf("AllocFormatContext() returned nil")
	}

	streams := make(map[int]*StreamState, len(defs))
	for _, definition := range defs {
		in := fc.NewStream(nil)
		if in == nil {
			fc.Free()
			t.Fatalf("NewStream(nil) returned nil")
		}

		tb := definition.timeBase
		if tb.Num() == 0 && tb.Den() == 0 {
			tb = astiav.NewRational(1, 90000)
		}
		in.SetTimeBase(tb)

		cp := in.CodecParameters()
		cp.SetMediaType(definition.media)
		cp.SetCodecID(definition.codec)
		if definition.sampleRate > 0 {
			cp.SetSampleRate(definition.sampleRate)
		}
		if definition.channels > 0 {
			cp.SetChannelLayout(mediaaudio.ChannelLayoutFromCount(definition.channels))
		}

		streams[in.Index()] = &StreamState{
			InputStream:     in,
			CachedMediaType: definition.media,
			CachedCodecID:   definition.codec,
			CachedTimeBase:  tb,
		}
	}

	return fc, streams
}

func TestNormalizeTimelineMonotonicOnBackwardJump(t *testing.T) {
	timeline := &hlswriter.TimelineState{}

	first := normalizeTimeline(100, timeline, 1, 1000, 0, false)
	if first != 100 {
		t.Fatalf("first normalize = %d, want 100", first)
	}

	second := normalizeTimeline(90, timeline, 1, 1000, 30, false)
	if second != 130 {
		t.Fatalf("second normalize = %d, want 130", second)
	}
	if second <= first {
		t.Fatalf("timeline must stay monotonic: first=%d second=%d", first, second)
	}
}

func TestNormalizeTimelineHandlesTimeBaseChange(t *testing.T) {
	timeline := &hlswriter.TimelineState{}

	first := normalizeTimeline(9000, timeline, 1, 90000, 0, false)
	second := normalizeTimeline(18000, timeline, 1, 90000, 9000, false)
	if second <= first {
		t.Fatalf("timeline must stay monotonic before timebase switch: first=%d second=%d", first, second)
	}

	got := normalizeTimeline(9000, timeline, 1, 45000, 4500, false)
	if got != 13500 {
		t.Fatalf("normalize on tb change = %d, want 13500", got)
	}
	if got <= 9000 {
		t.Fatalf("timebase switch must keep forward progression in new units: got=%d previous_new_units=%d", got, 9000)
	}
	if timeline.TimeBaseNum != 1 || timeline.TimeBaseDen != 45000 {
		t.Fatalf("timeline timebase not updated: got %d/%d", timeline.TimeBaseNum, timeline.TimeBaseDen)
	}
}

func TestNormalizeTimelineNegativeBaseAdvancesByStep(t *testing.T) {
	timeline := &hlswriter.TimelineState{}

	_ = normalizeTimeline(1000, timeline, 1, 1000, 0, false)
	got := normalizeTimeline(-1, timeline, 1, 1000, 25, false)
	if got != 1025 {
		t.Fatalf("normalize negative base = %d, want 1025", got)
	}
}

func TestNormalizeTimelineClampsLargeForwardJump(t *testing.T) {
	timeline := &hlswriter.TimelineState{}

	first := normalizeTimeline(900000, timeline, 1, 90000, 3600, false)
	got := normalizeTimeline(54_000_000, timeline, 1, 90000, 3600, false)
	if got != first+3600 {
		t.Fatalf("large forward jump normalized to %d, want %d", got, first+3600)
	}
	if timeline.PtsOffset != got-54_000_000 {
		t.Fatalf("PtsOffset = %d, want %d", timeline.PtsOffset, got-54_000_000)
	}
}

func TestApplyWritePacketAVSyncPolicyKeepsMuxTimelineMonotonicOnValidDiscontinuity(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var video *StreamState
	for _, ss := range streams {
		video = ss
	}
	if video == nil {
		t.Fatalf("video stream state not initialized")
	}

	idx := video.InputStream.Index()
	segState := &hlswriter.SegmentState{
		Timeline: map[int]*hlswriter.TimelineState{
			idx: {
				Init:         true,
				TimeBaseNum:  1,
				TimeBaseDen:  90000,
				LastInPts:    900000,
				LastOutPts:   900000,
				LastOutDelta: 3600,
			},
		},
	}

	pkt := newPacketWithPayload(t, []byte{0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x20})
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()
	pkt.SetPts(450000)
	pkt.SetDts(450000)

	units, ptsSec, timingDiscontinuity, needDiscontinuity := applyWritePacketAVSyncPolicy(
		pkt,
		video,
		segState,
		&config.StreamConfig{StreamUID: "test", SegmentDuration: 10},
		true,
		true,
		false,
		1,
		90000,
		time.Now(),
		false,
	)

	if !timingDiscontinuity {
		t.Fatalf("expected timing discontinuity to be detected")
	}
	if !needDiscontinuity {
		t.Fatalf("expected playlist discontinuity to be scheduled")
	}
	if units <= 900000 {
		t.Fatalf("normalized units = %d, want > previous output 900000", units)
	}
	if pkt.Dts() != units || pkt.Pts() != units {
		t.Fatalf("packet timestamps = pts:%d dts:%d, want normalized %d", pkt.Pts(), pkt.Dts(), units)
	}
	if ptsSec <= 10.0 {
		t.Fatalf("ptsSec = %.3f, want monotonic continuation after 10s", ptsSec)
	}
}

func TestExpectedDeltaForPacketVideoReturnsZeroWhenRateAndDurationMissing(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDHevc, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	videoIdx := -1
	for idx, ss := range streams {
		if ss != nil && ss.CachedMediaType == astiav.MediaTypeVideo {
			videoIdx = idx
			break
		}
	}
	if videoIdx < 0 {
		t.Fatalf("video stream index not found")
	}

	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	defer pkt.Free()

	// Duration=0 and missing frame rate metadata should keep delta unknown.
	got := expectedDeltaForPacket(pkt, streams[videoIdx], 1, 90000)
	if got != 0 {
		t.Fatalf("video delta = %d, want 0 when metadata is missing", got)
	}
}

func TestExpectedDeltaForPacketVideoPrefersFrameRateOverNoisyDuration(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var video *StreamState
	for _, ss := range streams {
		video = ss
	}
	if video == nil || video.InputStream == nil {
		t.Fatalf("video stream state not initialized")
	}
	video.InputStream.SetAvgFrameRate(astiav.NewRational(25, 1))

	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	defer pkt.Free()

	// Noisy very small duration should not collapse timeline step to near-zero.
	pkt.SetDuration(1)
	got := expectedDeltaForPacket(pkt, video, 1, 90000)
	if got != 3600 {
		t.Fatalf("video delta = %d, want 3600 from 25fps frame rate", got)
	}
}

func TestExpectedDeltaForPacketAudioPrefersCodecFrameDuration(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream state not initialized")
	}

	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	defer pkt.Free()

	pkt.SetDuration(1044)
	got := expectedDeltaForPacket(pkt, audio, 1, 90000)
	if got != 1920 {
		t.Fatalf("audio delta = %d, want 1920 from AAC 1024/48000 frame duration", got)
	}
}

func TestExpectedDeltaForPacketAudioPrefersADTSRateOverStaleCodecParams(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 44100, channels: 2},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream state not initialized")
	}

	pkt := newPacketWithPayload(t, []byte{0xFF, 0xF1, 0x4C, 0x80, 0x00, 0xFF, 0xFC})
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()
	pkt.SetDuration(2089)

	got := expectedDeltaForPacket(pkt, audio, 1, 90000)
	if got != 1920 {
		t.Fatalf("audio delta = %d, want 1920 from AAC ADTS 48kHz instead of stale codec params", got)
	}
}

func TestProjectedPacketSecForSegmentStartKeepsOutputTimelineMonotonic(t *testing.T) {
	segState := &hlswriter.SegmentState{
		Timeline: map[int]*hlswriter.TimelineState{
			0: {
				Init:         true,
				TimeBaseNum:  1,
				TimeBaseDen:  100,
				LastInPts:    1000,
				LastOutPts:   900,
				LastOutDelta: 40,
				DiscActive:   true,
			},
		},
	}

	sec, ok := projectedPacketSecForSegmentStart(segState, 0, 3000, 50, 1, 100, false)
	if !ok {
		t.Fatalf("expected projection to be available")
	}
	if sec != 30 {
		t.Fatalf("projected sec = %.3f, want 30.000 for bounded forward source timestamp", sec)
	}

	sec, ok = projectedPacketSecForSegmentStart(segState, 0, 4000, 50, 1, 100, false)
	if !ok {
		t.Fatalf("expected projection to be available")
	}
	if sec != 9.5 {
		t.Fatalf("large forward jump projected sec = %.3f, want 9.500 after previous output", sec)
	}

	sec, ok = projectedPacketSecForSegmentStart(segState, 0, 100, 50, 1, 100, false)
	if !ok {
		t.Fatalf("expected rewind projection to be available")
	}
	if sec != 9.5 {
		t.Fatalf("rewind projected sec = %.3f, want 9.500 after previous output", sec)
	}
}

func TestApplyAudioAVSyncForcesStartAlignment(t *testing.T) {
	timeline := &hlswriter.TimelineState{Init: true, LastOutPts: 8000, LastOutDelta: 1000}
	segState := &hlswriter.SegmentState{
		StartPTS:        10.0,
		LastVideoSec:    10.0,
		LastAudioSec:    0.0,
		AVSyncOffsetSec: 3,
		AVSyncReady:     true,
	}

	got := applyAudioAVSync(9000, 9000, 8000, timeline, segState, 1, 1000, 1000)
	if got != 10000 {
		t.Fatalf("applyAudioAVSync forced units = %d, want 10000", got)
	}
	if segState.AVSyncOffsetSec != 0 {
		t.Fatalf("expected AVSyncOffsetSec reset, got %.3f", segState.AVSyncOffsetSec)
	}
	if segState.AVSyncReady {
		t.Fatalf("expected AVSyncReady reset")
	}
}

func TestApplyAudioAVSyncKeepsMonotonicProgress(t *testing.T) {
	timeline := &hlswriter.TimelineState{Init: true, LastOutPts: 6800, LastOutDelta: 100}
	segState := &hlswriter.SegmentState{
		LastVideoSec: 5.0,
		LastAudioSec: 4.9,
	}

	got := applyAudioAVSync(7000, 7000, 6800, timeline, segState, 1, 1000, 100)
	if got != 6900 {
		t.Fatalf("applyAudioAVSync units = %d, want 6900", got)
	}
	if got <= 6800 {
		t.Fatalf("audio pts must progress monotonically: got %d", got)
	}
}

func TestHasMuxableAudioInStreamsIgnoresUnsupportedAudio(t *testing.T) {
	streams := map[int]*StreamState{
		1: {
			CachedMediaType: astiav.MediaTypeAudio,
			CachedCodecID:   astiav.CodecIDPcmAlaw,
		},
	}

	if hasMuxableAudioInStreams(&hlswriter.SegmentState{}, streams) {
		t.Fatalf("pcm_alaw must not be treated as muxable HLS sync audio")
	}

	streams[2] = &StreamState{
		CachedMediaType: astiav.MediaTypeAudio,
		CachedCodecID:   astiav.CodecIDAac,
	}
	if !hasMuxableAudioInStreams(&hlswriter.SegmentState{}, streams) {
		t.Fatalf("aac must be treated as muxable HLS sync audio")
	}
}

func TestHasMuxableAudioInStreamsRespectsSuppressionWindow(t *testing.T) {
	streams := map[int]*StreamState{
		1: {
			CachedMediaType: astiav.MediaTypeAudio,
			CachedCodecID:   astiav.CodecIDAac,
		},
	}
	segState := &hlswriter.SegmentState{
		AudioSyncSuppressedUntil: time.Now().Add(20 * time.Second),
	}

	if hasMuxableAudioInStreams(segState, streams) {
		t.Fatalf("audio sync suppression must hide muxable audio during suppression window")
	}
}

func TestBuildSegmentInputStreamsDropsSyncableAudioDuringSuppression(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000), sampleRate: 48000, channels: 2},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDPcmAlaw, timeBase: astiav.NewRational(1, 90000), sampleRate: 8000, channels: 1},
	})
	defer fc.Free()

	segState := &hlswriter.SegmentState{
		AudioSyncSuppressedUntil: time.Now().Add(30 * time.Second),
	}

	inStreams := buildSegmentInputStreams(segState, streams, &config.StreamConfig{SegmentDuration: 10})

	var hasVideo bool
	var hasAAC bool
	var hasPCM bool

	for _, in := range inStreams {
		if in == nil || in.CodecParameters() == nil {
			continue
		}
		switch in.CodecParameters().CodecID() {
		case astiav.CodecIDH264:
			hasVideo = true
		case astiav.CodecIDAac:
			hasAAC = true
		case astiav.CodecIDPcmAlaw:
			hasPCM = true
		}
	}

	if !hasVideo {
		t.Fatalf("video stream must remain in segment input set")
	}
	if hasAAC {
		t.Fatalf("aac audio must be temporarily excluded during suppression")
	}
	if hasPCM {
		t.Fatalf("unsupported audio (pcm_alaw) must stay out of segment inputs")
	}
}

func TestBuildSegmentInputStreamsDropsStaleSyncableAudio(t *testing.T) {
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
		t.Fatalf("audio stream index not found")
	}

	segState := &hlswriter.SegmentState{
		AudioPacketSeenAt: map[int]time.Time{
			audioIdx: time.Now().Add(-30 * time.Second),
		},
	}

	inStreams := buildSegmentInputStreams(segState, streams, &config.StreamConfig{SegmentDuration: 10})
	if _, ok := inStreams[audioIdx]; ok {
		t.Fatalf("stale AAC stream must be excluded from new segment input set")
	}
}

func TestBuildSegmentInputStreamsKeepsSyncableAudioWhenPending(t *testing.T) {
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
		t.Fatalf("audio stream index not found")
	}

	p := astiav.AllocPacket()
	if p == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	p.SetPts(1)
	p.SetDts(1)
	defer func() {
		p.Unref()
		p.Free()
	}()

	segState := &hlswriter.SegmentState{
		AudioPacketSeenAt: map[int]time.Time{
			audioIdx: time.Now().Add(-30 * time.Second),
		},
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {p},
		},
	}

	inStreams := buildSegmentInputStreams(segState, streams, &config.StreamConfig{SegmentDuration: 10})
	if _, ok := inStreams[audioIdx]; !ok {
		t.Fatalf("AAC stream with pending packets must remain in new segment input set")
	}
}

func TestTryStartSegmentWithAudioSyncRequestsReconnectWhenAudioConfigMissing(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{
			media:    astiav.MediaTypeAudio,
			codec:    astiav.CodecIDAac,
			timeBase: astiav.NewRational(1, 90000),
			// intentionally no sampleRate/channels to keep audioConfigReady=false
		},
	})
	defer fc.Free()

	audioIdx := -1
	for idx := range streams {
		audioIdx = idx
		break
	}
	if audioIdx < 0 {
		t.Fatalf("audio stream index not found")
	}

	audioPkt := astiav.AllocPacket()
	if audioPkt == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	audioPkt.SetPts(90000)
	audioPkt.SetDts(90000)
	defer func() {
		audioPkt.Unref()
		audioPkt.Free()
	}()

	segState := &hlswriter.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       10.0,
		WaitingAudioSince:   time.Now().Add(-6 * time.Second),
		PendingAudio: map[int][]*astiav.Packet{
			audioIdx: {audioPkt},
		},
		PendingAudioTB: map[int]astiav.Rational{
			audioIdx: astiav.NewRational(1, 90000),
		},
	}

	runner := &testRuntime{
		running: true,
		sc: &config.StreamConfig{
			StreamUID:         "uid_audio_config_timeout",
			SegmentDuration:   4,
			EnableHLS:         true,
			OutputDir:         t.TempDir(),
			ArchiveDepthHours: 1,
		},
	}

	started := tryStartSegmentWithAudioSync(runner, segState, streams, runner.sc)
	if started {
		t.Fatalf("segment must not start while audio config is missing")
	}

	if !runner.reconnectRequested {
		t.Fatalf("expected reconnect request for audio config timeout")
	}
	if runner.lastReconnectHard {
		t.Fatalf("expected soft reconnect for audio config timeout")
	}
	if !strings.Contains(runner.lastReconnectReason, "audio config not ready") {
		t.Fatalf("unexpected reconnect reason: %q", runner.lastReconnectReason)
	}
}

func TestTryStartSegmentWithAudioSyncBacklogEnablesSuppression(t *testing.T) {
	originalWaitSince := time.Now().Add(-8 * time.Second)
	segState := &hlswriter.SegmentState{
		WaitingForAudioSync: true,
		PendingKeyPTS:       12.0,
		WaitingAudioSince:   originalWaitSince,
		PendingVideo: map[int][]*astiav.Packet{
			0: make([]*astiav.Packet, maxPendingVideoPackets),
		},
	}
	runner := &testRuntime{
		running: true,
		sc: &config.StreamConfig{
			StreamUID:       "uid_audio_backlog",
			SegmentDuration: 10,
			EnableHLS:       true,
			OutputDir:       t.TempDir(),
		},
	}

	started := tryStartSegmentWithAudioSync(runner, segState, map[int]*StreamState{}, runner.sc)
	if started {
		t.Fatalf("segment must not start with empty stream map")
	}
	if segState.AudioSyncSuppressedUntil.IsZero() {
		t.Fatalf("expected audio sync suppression to be enabled on backlog timeout")
	}
	if !segState.WaitingAudioSince.After(originalWaitSince) {
		t.Fatalf("expected waiting timestamp to be refreshed")
	}
}

func TestMaybeReconnectOnKeyframeTimeoutRequestsReconnect(t *testing.T) {
	runner := &testRuntime{
		running: true,
		sc:      &config.StreamConfig{StreamUID: "uid_key_timeout"},
	}
	segState := &hlswriter.SegmentState{}
	sc := &config.StreamConfig{StreamUID: "uid_key_timeout", SegmentDuration: 5}

	maybeReconnectOnKeyframeTimeout(runner, segState, sc)
	if segState.WaitingKeyframeSince.IsZero() {
		t.Fatalf("expected initial waiting timestamp to be initialized")
	}
	if runner.reconnectRequested {
		t.Fatalf("did not expect reconnect on first keyframe wait tick")
	}

	segState.WaitingKeyframeSince = time.Now().Add(-12 * time.Second)
	maybeReconnectOnKeyframeTimeout(runner, segState, sc)

	if !runner.reconnectRequested {
		t.Fatalf("expected reconnect request after keyframe timeout")
	}
	if runner.lastReconnectHard {
		t.Fatalf("expected soft reconnect for keyframe timeout")
	}
	if !strings.Contains(runner.lastReconnectReason, "no keyframe") {
		t.Fatalf("unexpected reconnect reason: %q", runner.lastReconnectReason)
	}
}

func TestAudioSyncSuppressionDurationBounds(t *testing.T) {
	if got := audioSyncSuppressionDuration(nil); got != 30*time.Second {
		t.Fatalf("nil config suppression = %s, want 30s", got)
	}

	short := &config.StreamConfig{SegmentDuration: 5}
	if got := audioSyncSuppressionDuration(short); got != 30*time.Second {
		t.Fatalf("short segment suppression = %s, want 30s", got)
	}

	long := &config.StreamConfig{SegmentDuration: 60}
	if got := audioSyncSuppressionDuration(long); got != 2*time.Minute {
		t.Fatalf("long segment suppression = %s, want 2m", got)
	}
}

func TestAudioAheadOfVideoTooFar(t *testing.T) {
	segState := &hlswriter.SegmentState{
		SegmentVideoPkts: 1,
		SegmentLastVideo: 10.0,
	}

	if audioAheadOfVideoTooFar(segState, 10.75) {
		t.Fatalf("audio exactly at lead limit must remain accepted")
	}
	if !audioAheadOfVideoTooFar(segState, 10.751) {
		t.Fatalf("audio beyond lead limit must be rejected before publication")
	}
}

func TestVideoAheadOfAudioTooFar(t *testing.T) {
	segState := &hlswriter.SegmentState{
		SegmentAudioPkts: 1,
		SegmentLastAudio: 20.0,
	}

	if videoAheadOfAudioTooFar(segState, 20.75) {
		t.Fatalf("video exactly at lead limit must remain in current segment")
	}
	if !videoAheadOfAudioTooFar(segState, 20.751) {
		t.Fatalf("video beyond lead limit must split the active segment before publication")
	}
}
