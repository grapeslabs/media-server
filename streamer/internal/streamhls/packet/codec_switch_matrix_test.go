package packet

import (
	"testing"
	"videostream/internal/hlswriter"
	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
)

func newPacketWithData(t *testing.T, pts, dts, dur int64, data []byte) *astiav.Packet {
	t.Helper()

	pkt := astiav.AllocPacket()
	if pkt == nil {
		t.Fatalf("AllocPacket() returned nil")
	}
	if len(data) > 0 {
		if err := pkt.FromData(data); err != nil {
			pkt.Free()
			t.Fatalf("FromData() failed: %v", err)
		}
	}
	pkt.SetPts(pts)
	pkt.SetDts(dts)
	pkt.SetDuration(dur)
	return pkt
}

func seedRuntimeState(streamState *StreamState) {
	streamState.SeenKeyFrame = true
	streamState.SentInitNALUs = true
	streamState.LastPts = 777
	streamState.TimelineInit = true
	streamState.TimeBaseNum = 1
	streamState.TimeBaseDen = 90000
	streamState.LastInPts = 500
	streamState.LastOutPts = 400
	streamState.LastOutDelta = 33
	streamState.PtsOffset = 9
	streamState.InitNALUs = [][]byte{{1, 2, 3}}
	streamState.NALULengthSize = 4
	streamState.ResetVideoParamSetState(streamState.CachedCodecID)
	if streamState.RequiredVideoParamSets != 0 {
		streamState.ObservedVideoParamSets = streamState.RequiredVideoParamSets
	}
}

func TestRefreshStreamStateFromInputChangeMatrix(t *testing.T) {
	testCases := []struct {
		name             string
		initialMedia     astiav.MediaType
		initialCodec     astiav.CodecID
		initialTB        astiav.Rational
		nextMedia        astiav.MediaType
		nextCodec        astiav.CodecID
		nextTB           astiav.Rational
		wantChangedFlag  bool
		wantResetRuntime bool
	}{
		{
			name:             "codec switch triggers reset",
			initialMedia:     astiav.MediaTypeVideo,
			initialCodec:     astiav.CodecIDH264,
			initialTB:        astiav.NewRational(1, 90000),
			nextMedia:        astiav.MediaTypeVideo,
			nextCodec:        astiav.CodecIDHevc,
			nextTB:           astiav.NewRational(1, 90000),
			wantChangedFlag:  true,
			wantResetRuntime: true,
		},
		{
			name:             "media switch triggers reset",
			initialMedia:     astiav.MediaTypeAudio,
			initialCodec:     astiav.CodecIDAac,
			initialTB:        astiav.NewRational(1, 48000),
			nextMedia:        astiav.MediaTypeVideo,
			nextCodec:        astiav.CodecIDH264,
			nextTB:           astiav.NewRational(1, 90000),
			wantChangedFlag:  true,
			wantResetRuntime: true,
		},
		{
			name:             "timebase switch triggers reset without changed flag",
			initialMedia:     astiav.MediaTypeVideo,
			initialCodec:     astiav.CodecIDH264,
			initialTB:        astiav.NewRational(1, 90000),
			nextMedia:        astiav.MediaTypeVideo,
			nextCodec:        astiav.CodecIDH264,
			nextTB:           astiav.NewRational(1, 45000),
			wantChangedFlag:  false,
			wantResetRuntime: true,
		},
		{
			name:             "no input change keeps runtime state",
			initialMedia:     astiav.MediaTypeVideo,
			initialCodec:     astiav.CodecIDH264,
			initialTB:        astiav.NewRational(1, 90000),
			nextMedia:        astiav.MediaTypeVideo,
			nextCodec:        astiav.CodecIDH264,
			nextTB:           astiav.NewRational(1, 90000),
			wantChangedFlag:  false,
			wantResetRuntime: false,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fc, streams := makeTestStreams(t, []testStreamDef{
				{
					media:    testCase.initialMedia,
					codec:    testCase.initialCodec,
					timeBase: testCase.initialTB,
				},
			})
			defer fc.Free()

			var streamState *StreamState
			for _, ss := range streams {
				streamState = ss
			}
			if streamState == nil || streamState.InputStream == nil {
				t.Fatalf("stream state not initialized")
			}
			seedRuntimeState(streamState)

			inputStream := streamState.InputStream
			inputStream.SetTimeBase(testCase.nextTB)
			inputStream.CodecParameters().SetMediaType(testCase.nextMedia)
			inputStream.CodecParameters().SetCodecID(testCase.nextCodec)

			changed, pending, oldMedia, oldCodec, newMedia, newCodec := RefreshStreamStateFromInput(streamState)
			if pending {
				t.Fatalf("pending switch unexpected in matrix case %q", testCase.name)
			}

			if changed != testCase.wantChangedFlag {
				t.Fatalf("changed flag = %v, want %v", changed, testCase.wantChangedFlag)
			}
			if oldMedia != testCase.initialMedia || oldCodec != testCase.initialCodec {
				t.Fatalf("old values mismatch: got %v/%v want %v/%v", oldMedia, oldCodec, testCase.initialMedia, testCase.initialCodec)
			}
			if newMedia != testCase.nextMedia || newCodec != testCase.nextCodec {
				t.Fatalf("new values mismatch: got %v/%v want %v/%v", newMedia, newCodec, testCase.nextMedia, testCase.nextCodec)
			}

			if testCase.wantResetRuntime {
				if streamState.SeenKeyFrame {
					t.Fatalf("SeenKeyFrame must be reset")
				}
				if streamState.SentInitNALUs {
					t.Fatalf("SentInitNALUs must be reset")
				}
				if streamState.LastPts != -1 {
					t.Fatalf("LastPts = %d, want -1", streamState.LastPts)
				}
				if streamState.TimelineInit {
					t.Fatalf("TimelineInit must be reset")
				}
				if streamState.TimeBaseNum != 0 || streamState.TimeBaseDen != 0 {
					t.Fatalf("timebase cache must be reset, got %d/%d", streamState.TimeBaseNum, streamState.TimeBaseDen)
				}
				if streamState.LastInPts != 0 || streamState.LastOutPts != 0 || streamState.LastOutDelta != 0 || streamState.PtsOffset != 0 {
					t.Fatalf("timeline runtime fields must be reset")
				}
				if streamState.NALULengthSize != 0 {
					t.Fatalf("NALULengthSize must be reset")
				}
				if streamState.InitNALUs != nil {
					t.Fatalf("InitNALUs must be reset")
				}
				wantRequiredMask := streamstate.RequiredVideoParamSets(testCase.nextCodec)
				if streamState.RequiredVideoParamSets != wantRequiredMask {
					t.Fatalf("RequiredVideoParamSets = %v, want %v", streamState.RequiredVideoParamSets, wantRequiredMask)
				}
				if streamState.ObservedVideoParamSets != 0 {
					t.Fatalf("ObservedVideoParamSets must be reset")
				}
				if wantRequiredMask != 0 && streamState.HasCompleteVideoParamSets(testCase.nextCodec) {
					t.Fatalf("video param-set completeness must be invalidated after reset")
				}
			} else {
				if !streamState.SeenKeyFrame || !streamState.SentInitNALUs || streamState.LastPts != 777 {
					t.Fatalf("runtime state unexpectedly changed")
				}
				if streamState.RequiredVideoParamSets != streamstate.RequiredVideoParamSets(testCase.nextCodec) {
					t.Fatalf("RequiredVideoParamSets unexpectedly changed")
				}
				if streamState.RequiredVideoParamSets != 0 && !streamState.HasCompleteVideoParamSets(testCase.nextCodec) {
					t.Fatalf("video param-set completeness unexpectedly changed")
				}
			}
		})
	}
}

func TestExpectedDeltaForPacketAudioCodecMatrix(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp2, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDMp3, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAc3, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDEac3, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDOpus, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	pkt := newPacketWithData(t, 1000, 1000, 0, nil)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	expected := map[astiav.CodecID]int64{
		astiav.CodecIDAac:  1920,
		astiav.CodecIDMp2:  2160,
		astiav.CodecIDMp3:  2160,
		astiav.CodecIDAc3:  2880,
		astiav.CodecIDEac3: 2880,
		astiav.CodecIDOpus: 1800,
	}

	for _, ss := range streams {
		got := expectedDeltaForPacket(pkt, ss, 1, 90000)
		want := expected[ss.CachedCodecID]
		if got != want {
			t.Fatalf("codec %v expectedDelta = %d, want %d", ss.CachedCodecID, got, want)
		}
	}
}

func TestExpectedDeltaForPacketVideoUsesFrameRate(t *testing.T) {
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

	pkt := newPacketWithData(t, 1000, 1000, 0, nil)
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	got := expectedDeltaForPacket(pkt, video, 1, 90000)
	if got != 3600 {
		t.Fatalf("video expectedDelta = %d, want 3600 for 25fps", got)
	}

	video.InputStream.SetAvgFrameRate(astiav.NewRational(300, 1))
	got = expectedDeltaForPacket(pkt, video, 1, 90000)
	if got != 0 {
		t.Fatalf("video expectedDelta for invalid fps = %d, want 0", got)
	}
}

func TestPacketHasParamSetsMatrix(t *testing.T) {
	h264WithSPSPPS := []byte{0, 0, 0, 1, 0x67, 0x64, 0, 0x1f, 0, 0, 0, 1, 0x68, 0xeb, 0xef, 0x20}
	h264NoParam := []byte{0, 0, 0, 1, 0x65, 0x88, 0x84}

	hevcWithVPS := []byte{0, 0, 0, 1, 0x40, 0x01, 0x0c} // type 32 (VPS)
	hevcNoParam := []byte{0, 0, 0, 1, 0x26, 0x01, 0x9a} // non VPS/SPS/PPS

	if !packetHasParamSets(h264WithSPSPPS, astiav.CodecIDH264, 0) {
		t.Fatalf("h264 SPS/PPS must be detected")
	}
	if packetHasParamSets(h264NoParam, astiav.CodecIDH264, 0) {
		t.Fatalf("h264 non-parameter NAL must not be treated as param set")
	}
	if !packetHasParamSets(hevcWithVPS, astiav.CodecIDHevc, 0) {
		t.Fatalf("hevc VPS must be detected")
	}
	if packetHasParamSets(hevcNoParam, astiav.CodecIDHevc, 0) {
		t.Fatalf("hevc non-parameter NAL must not be treated as param set")
	}
}

func TestVideoParamHashFromPacketDetectsResolutionChange(t *testing.T) {
	hashA, okA := videoParamHashFromPacket(astiav.CodecIDH264, astiav.ProfileH264Main, nil, 1920, 1080, 0)
	hashB, okB := videoParamHashFromPacket(astiav.CodecIDH264, astiav.ProfileH264Main, nil, 1280, 720, 0)
	if !okA || !okB {
		t.Fatalf("expected width/height based hashes to be available")
	}
	if hashA == hashB {
		t.Fatalf("resolution change must alter video param hash")
	}
}

func TestVideoParamHashFromPacketIgnoresParamSetRefreshWhenFormatStable(t *testing.T) {
	dataA := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
	}
	dataB := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x20,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3D, 0x80,
	}

	hashA, okA := videoParamHashFromPacket(astiav.CodecIDH264, astiav.ProfileH264Main, dataA, 1920, 1080, 0)
	hashB, okB := videoParamHashFromPacket(astiav.CodecIDH264, astiav.ProfileH264Main, dataB, 1920, 1080, 0)
	if !okA || !okB {
		t.Fatalf("expected stable format hashes to be available")
	}
	if hashA != hashB {
		t.Fatalf("param-set refresh with stable format must not alter video format hash")
	}
}

func TestVideoParamHashFromPacketDetectsProfileChange(t *testing.T) {
	hashA, okA := videoParamHashFromPacket(astiav.CodecIDH264, astiav.ProfileH264Main, nil, 1920, 1080, 0)
	hashB, okB := videoParamHashFromPacket(astiav.CodecIDH264, astiav.ProfileH264High, nil, 1920, 1080, 0)
	if !okA || !okB {
		t.Fatalf("expected profile-based hashes to be available")
	}
	if hashA == hashB {
		t.Fatalf("profile change must alter video format hash")
	}
}

func TestVideoConfigReadyForStartMatrix(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDH264, timeBase: astiav.NewRational(1, 90000)},
		{media: astiav.MediaTypeVideo, codec: astiav.CodecIDMpeg2Video, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var h264State *StreamState
	var mpeg2State *StreamState
	for _, ss := range streams {
		switch ss.CachedCodecID {
		case astiav.CodecIDH264:
			h264State = ss
		case astiav.CodecIDMpeg2Video:
			mpeg2State = ss
		}
	}
	if h264State == nil || h264State.InputStream == nil {
		t.Fatalf("h264 stream not initialized")
	}
	if mpeg2State == nil || mpeg2State.InputStream == nil {
		t.Fatalf("mpeg2 stream not initialized")
	}

	h264KeyPkt := newPacketWithData(t, 90000, 90000, 0, []byte{0, 0, 0, 1, 0x67, 0x64, 0, 0x1f, 0, 0, 0, 1, 0x68, 0xeb, 0xef, 0x20})
	defer func() {
		h264KeyPkt.Unref()
		h264KeyPkt.Free()
	}()
	if !videoConfigReadyForStart(&hlswriter.SegmentState{}, h264State, h264KeyPkt) {
		t.Fatalf("h264 packet with parameter sets must be start-ready")
	}

	h264NoParamPkt := newPacketWithData(t, 90000, 90000, 0, []byte{0, 0, 0, 1, 0x65, 0x88, 0x84})
	defer func() {
		h264NoParamPkt.Unref()
		h264NoParamPkt.Free()
	}()
	h264State.ResetVideoParamSetState(astiav.CodecIDH264)
	if videoConfigReadyForStart(&hlswriter.SegmentState{}, h264State, h264NoParamPkt) {
		t.Fatalf("h264 startup without parameter sets must not be start-ready")
	}

	// Cached in-band SPS/PPS prefix should allow clean startup without waiting
	// for a new param-set packet on every segment boundary.
	h264State.LastVideoParamSetPrefix = []byte{0, 0, 0, 1, 0x67, 0x64, 0, 0x1f, 0, 0, 0, 1, 0x68, 0xeb, 0xef, 0x20}
	h264State.LastVideoParamSetCodecID = astiav.CodecIDH264
	h264State.LastVideoParamSetProfile = h264State.InputStream.CodecParameters().Profile()
	h264State.LastVideoParamSetWidth = h264State.InputStream.CodecParameters().Width()
	h264State.LastVideoParamSetHeight = h264State.InputStream.CodecParameters().Height()
	h264State.MarkObservedVideoParamSetsFromNALUs(astiav.CodecIDH264, [][]byte{
		{0x67, 0x64, 0x00, 0x1f},
		{0x68, 0xeb, 0xef, 0x20},
	})
	if !videoConfigReadyForStart(&hlswriter.SegmentState{}, h264State, h264NoParamPkt) {
		t.Fatalf("h264 startup must accept usable cached parameter-set prefix")
	}
	if videoConfigReadyForStart(&hlswriter.SegmentState{PendingAudioSwitchTransition: true}, h264State, h264NoParamPkt) {
		t.Fatalf("transition startup must reject cached parameter-set prefix without in-band param sets")
	}

	// Prefix must be rejected when profile mismatches (e.g. Main -> High switch).
	h264State.InputStream.CodecParameters().SetProfile(astiav.ProfileH264High)
	if videoConfigReadyForStart(&hlswriter.SegmentState{}, h264State, h264NoParamPkt) {
		t.Fatalf("h264 startup must reject stale parameter-set prefix on profile mismatch")
	}
	h264State.InputStream.CodecParameters().SetProfile(astiav.ProfileH264Main)
	h264State.LastVideoParamSetPrefix = nil
	h264State.LastVideoParamSetCodecID = 0
	h264State.LastVideoParamSetProfile = astiav.ProfileUnknown
	h264State.LastVideoParamSetWidth = 0
	h264State.LastVideoParamSetHeight = 0
	h264State.ResetVideoParamSetState(astiav.CodecIDH264)

	h264State.UseTranscode = true
	h264State.TranscodeExtraData = []byte{
		0x01, 0x64, 0x00, 0x1F, 0xFF, 0xE1,
		0x00, 0x04, 0x67, 0x42, 0x00, 0x1E,
		0x01, 0x00, 0x04, 0x68, 0xCE, 0x06, 0xE2,
	}
	if !videoConfigReadyForStart(&hlswriter.SegmentState{}, h264State, h264NoParamPkt) {
		t.Fatalf("h264 startup must accept transcode codec config")
	}
	if videoConfigReadyForStart(&hlswriter.SegmentState{PendingAudioSwitchTransition: true}, h264State, h264NoParamPkt) {
		t.Fatalf("transition startup must reject transcode codec config without in-band param sets")
	}

	h264State.UseTranscode = false
	h264State.TranscodeExtraData = nil
	h264State.ResetVideoParamSetState(astiav.CodecIDH264)
	segStateDisc := &hlswriter.SegmentState{
		PendingDiscontinuity: true,
		ExtraDataOverride: map[int][]byte{
			h264State.InputStream.Index(): {
				0x01, 0x64, 0x00, 0x1F, 0xFF, 0xE1,
				0x00, 0x04, 0x67, 0x42, 0x00, 0x1E,
				0x01, 0x00, 0x04, 0x68, 0xCE, 0x06, 0xE2,
			},
		},
	}
	if !videoConfigReadyForStart(segStateDisc, h264State, h264NoParamPkt) {
		t.Fatalf("pending discontinuity must accept override codec config")
	}

	mpeg2State.InputStream.CodecParameters().SetWidth(0)
	mpeg2State.InputStream.CodecParameters().SetHeight(0)
	if videoConfigReadyForStart(&hlswriter.SegmentState{}, mpeg2State, nil) {
		t.Fatalf("mpeg2 without width/height must not be start-ready")
	}
	mpeg2State.InputStream.CodecParameters().SetWidth(1920)
	mpeg2State.InputStream.CodecParameters().SetHeight(1080)
	if !videoConfigReadyForStart(&hlswriter.SegmentState{}, mpeg2State, nil) {
		t.Fatalf("mpeg2 with width/height must be start-ready")
	}
}

func TestHasMuxableAudioInStreamsUsesCodecOverride(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, sampleRate: 48000, channels: 2, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream not initialized")
	}

	segState := &hlswriter.SegmentState{
		CodecOverride: map[int]astiav.CodecID{
			audio.InputStream.Index(): astiav.CodecIDPcmAlaw,
		},
	}
	if hasMuxableAudioInStreams(segState, streams) {
		t.Fatalf("override to pcm_alaw must disable muxable-audio sync path")
	}

	segState.CodecOverride[audio.InputStream.Index()] = astiav.CodecIDMp2
	if !hasMuxableAudioInStreams(segState, streams) {
		t.Fatalf("override to mp2 must enable muxable HLS audio sync path")
	}
}

func TestAudioConfigReadyUsesOverrides(t *testing.T) {
	fc, streams := makeTestStreams(t, []testStreamDef{
		{media: astiav.MediaTypeAudio, codec: astiav.CodecIDAac, timeBase: astiav.NewRational(1, 90000)},
	})
	defer fc.Free()

	var audio *StreamState
	for _, ss := range streams {
		audio = ss
	}
	if audio == nil || audio.InputStream == nil {
		t.Fatalf("audio stream not initialized")
	}

	segState := &hlswriter.SegmentState{
		AudioSampleRateOverride: map[int]int{
			audio.InputStream.Index(): 48000,
		},
		AudioChannelLayoutOverride: map[int]astiav.ChannelLayout{
			audio.InputStream.Index(): astiav.ChannelLayoutStereo,
		},
	}

	if !audioConfigReady(segState, streams) {
		t.Fatalf("audio config must be considered ready when overrides are present")
	}
}
