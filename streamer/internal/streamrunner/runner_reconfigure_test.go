package streamrunner

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/mediaaudio"

	"github.com/asticode/go-astiav"
)

type reconfigureTrackDef struct {
	mediaType  astiav.MediaType
	codecID    astiav.CodecID
	width      int
	height     int
	fpsNum     int
	fpsDen     int
	sampleRate int
	channels   int
}

func newReconfigureTestContext(t *testing.T, defs ...reconfigureTrackDef) *astiav.FormatContext {
	t.Helper()

	ctx := astiav.AllocFormatContext()
	if ctx == nil {
		t.Fatal("AllocFormatContext() returned nil")
	}
	for _, def := range defs {
		stream := ctx.NewStream(nil)
		if stream == nil {
			ctx.Free()
			t.Fatal("NewStream() returned nil")
		}
		stream.SetTimeBase(astiav.NewRational(1, 90000))
		if def.fpsNum > 0 && def.fpsDen > 0 {
			stream.SetAvgFrameRate(astiav.NewRational(def.fpsNum, def.fpsDen))
			stream.SetRFrameRate(astiav.NewRational(def.fpsNum, def.fpsDen))
		}

		cp := stream.CodecParameters()
		if cp == nil {
			ctx.Free()
			t.Fatal("CodecParameters() returned nil")
		}
		cp.SetMediaType(def.mediaType)
		cp.SetCodecID(def.codecID)
		if def.mediaType == astiav.MediaTypeVideo {
			cp.SetWidth(def.width)
			cp.SetHeight(def.height)
		}
		if def.mediaType == astiav.MediaTypeAudio {
			cp.SetSampleRate(def.sampleRate)
			cp.SetChannelLayout(mediaaudio.ChannelLayoutFromCount(def.channels))
		}
	}

	t.Cleanup(func() {
		ctx.Free()
	})
	return ctx
}

func streamStatesFromContext(ifc *astiav.FormatContext) map[int]*StreamState {
	streams := make(map[int]*StreamState)
	if ifc == nil {
		return streams
	}
	for _, is := range ifc.Streams() {
		if is == nil || is.CodecParameters() == nil {
			continue
		}
		mt := is.CodecParameters().MediaType()
		if mt != astiav.MediaTypeVideo && mt != astiav.MediaTypeAudio {
			continue
		}
		streams[is.Index()] = &StreamState{
			InputStream:     is,
			CachedMediaType: mt,
			CachedCodecID:   is.CodecParameters().CodecID(),
			CachedTimeBase:  is.TimeBase(),
		}
	}
	return streams
}

func TestClassifyInputProfileTransitionDetectsAcceptedReconfiguration(t *testing.T) {
	previousCtx := newReconfigureTestContext(t,
		reconfigureTrackDef{mediaType: astiav.MediaTypeVideo, codecID: astiav.CodecIDH264, width: 1920, height: 1080, fpsNum: 25, fpsDen: 1},
		reconfigureTrackDef{mediaType: astiav.MediaTypeAudio, codecID: astiav.CodecIDAac, sampleRate: 48000, channels: 2},
	)
	currentCtx := newReconfigureTestContext(t,
		reconfigureTrackDef{mediaType: astiav.MediaTypeVideo, codecID: astiav.CodecIDHevc, width: 704, height: 576, fpsNum: 20, fpsDen: 1},
		reconfigureTrackDef{mediaType: astiav.MediaTypeData, codecID: astiav.CodecIDNone},
	)

	change := classifyInputProfileTransition(
		snapshotInputProfileWithWeakHints(previousCtx, streamStatesFromContext(previousCtx)),
		outputSignatureFromStreamStates(streamStatesFromContext(previousCtx)),
		snapshotInputProfileWithWeakHints(currentCtx, streamStatesFromContext(currentCtx)),
		outputSignatureFromStreamStates(streamStatesFromContext(currentCtx)),
	)
	if change == nil {
		t.Fatal("expected accepted input reconfiguration")
	}
	if change.Kind != inputProfileTransitionAcceptedReconfiguration {
		t.Fatalf("expected accepted reconfiguration kind, got %v", change.Kind)
	}

	summary := change.Summary()
	for _, want := range []string{"video_codec", "video_geometry", "video_fps", "audio_presence", "auxiliary_streams"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary %q must contain %q", summary, want)
		}
	}
	if !strings.Contains(summary, "1920x1080") || !strings.Contains(summary, "704x576") {
		t.Fatalf("summary %q must mention old and new input profile", summary)
	}
}

func TestClassifyInputProfileTransitionTreatsWeakBaselineRefinementAsMaturation(t *testing.T) {
	previousCtx := newReconfigureTestContext(t,
		reconfigureTrackDef{mediaType: astiav.MediaTypeVideo, codecID: astiav.CodecIDH264, width: 0, height: 0, fpsNum: 30, fpsDen: 1},
		reconfigureTrackDef{mediaType: astiav.MediaTypeAudio, codecID: astiav.CodecIDPcmMulaw, sampleRate: 8000, channels: 1},
	)
	currentCtx := newReconfigureTestContext(t,
		reconfigureTrackDef{mediaType: astiav.MediaTypeVideo, codecID: astiav.CodecIDH264, width: 1920, height: 1080, fpsNum: 24833, fpsDen: 1000},
		reconfigureTrackDef{mediaType: astiav.MediaTypeAudio, codecID: astiav.CodecIDPcmMulaw, sampleRate: 8000, channels: 1},
	)

	previousStreams := streamStatesFromContext(previousCtx)
	previousStreams[0].FrameRateSanitized = true

	change := classifyInputProfileTransition(
		snapshotInputProfileWithWeakHints(previousCtx, previousStreams),
		outputSignatureFromStreamStates(previousStreams),
		snapshotInputProfileWithWeakHints(currentCtx, streamStatesFromContext(currentCtx)),
		outputSignatureFromStreamStates(streamStatesFromContext(currentCtx)),
	)
	if change == nil {
		t.Fatal("expected transition")
	}
	if change.Kind != inputProfileTransitionMatured {
		t.Fatalf("expected maturation kind, got %v", change.Kind)
	}
	summary := change.Summary()
	for _, want := range []string{"video_geometry", "video_fps"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary %q must contain %q", summary, want)
		}
	}
}

func TestClassifyInputProfileTransitionKeepsStructuralChangeAcceptedFromWeakBaseline(t *testing.T) {
	previousCtx := newReconfigureTestContext(t,
		reconfigureTrackDef{mediaType: astiav.MediaTypeVideo, codecID: astiav.CodecIDH264, width: 0, height: 0, fpsNum: 30, fpsDen: 1},
		reconfigureTrackDef{mediaType: astiav.MediaTypeAudio, codecID: astiav.CodecIDPcmMulaw, sampleRate: 8000, channels: 1},
	)
	currentCtx := newReconfigureTestContext(t,
		reconfigureTrackDef{mediaType: astiav.MediaTypeVideo, codecID: astiav.CodecIDHevc, width: 704, height: 576, fpsNum: 20, fpsDen: 1},
		reconfigureTrackDef{mediaType: astiav.MediaTypeData, codecID: astiav.CodecIDNone},
	)

	previousStreams := streamStatesFromContext(previousCtx)
	previousStreams[0].FrameRateSanitized = true

	change := classifyInputProfileTransition(
		snapshotInputProfileWithWeakHints(previousCtx, previousStreams),
		outputSignatureFromStreamStates(previousStreams),
		snapshotInputProfileWithWeakHints(currentCtx, streamStatesFromContext(currentCtx)),
		outputSignatureFromStreamStates(streamStatesFromContext(currentCtx)),
	)
	if change == nil {
		t.Fatal("expected transition")
	}
	if change.Kind != inputProfileTransitionAcceptedReconfiguration {
		t.Fatalf("expected accepted reconfiguration kind, got %v", change.Kind)
	}
}

func TestValidateRecoverableInputProfileRejectsNoAV(t *testing.T) {
	ctx := newReconfigureTestContext(t,
		reconfigureTrackDef{mediaType: astiav.MediaTypeData, codecID: astiav.CodecIDNone},
	)

	err := validateRecoverableInputProfile(snapshotInputProfileFromFormatContext(ctx))
	if err == nil {
		t.Fatal("expected error for no recoverable audio/video streams")
	}
	if !strings.Contains(err.Error(), "no recoverable audio/video streams") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestObserveRecoveryProgressLogsAcceptedInputReconfiguration(t *testing.T) {
	prevLevel := logging.GetLevel()
	logging.SetLevel(logging.LevelInfo)
	defer logging.SetLevel(prevLevel)

	var buf bytes.Buffer
	prevWriter := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prevWriter)

	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_reconfigure_recovery", EnableHLS: true},
		SegState: &hlswriter.SegmentState{
			SegmentPublicationState: hlswriter.SegmentPublicationState{
				CompletedSegments: 1,
			},
		},
	}
	runner.setInputProfileTransition(&inputProfileTransition{
		Kind:                 inputProfileTransitionAcceptedReconfiguration,
		PreviousInputSummary: "0:video/h264@1920x1080@25.000fps,1:audio/86018@48000Hz/2ch",
		CurrentInputSummary:  "0:video/hevc@704x576@20.000fps,1:other/0",
		PreviousOutputSig:    "a:86018:48000:2|v:27:1920:1080",
		CurrentOutputSig:     "v:173:704:576",
		Reasons:              []string{"video_codec", "audio_presence"},
	})

	rs := newReconnectSupervisor(runner, nil, "http://example.test/259")
	rs.awaitingRecovery = true
	rs.recoveryAttempts = 1
	rs.lastCompletedSegments = 0

	rs.observeRecoveryProgress(time.Now())

	logged := buf.String()
	if !strings.Contains(logged, "recovery stabilized after accepted input reconfiguration") {
		t.Fatalf("expected accepted reconfiguration recovery log, got %q", logged)
	}
	if !strings.Contains(logged, "video_codec") || !strings.Contains(logged, "audio_presence") {
		t.Fatalf("expected change reasons in log, got %q", logged)
	}
	if runner.consumeInputProfileTransition() != nil {
		t.Fatal("transition must be consumed after recovery success log")
	}
}

func TestObserveRecoveryProgressLogsInputProfileMaturation(t *testing.T) {
	prevLevel := logging.GetLevel()
	logging.SetLevel(logging.LevelInfo)
	defer logging.SetLevel(prevLevel)

	var buf bytes.Buffer
	prevWriter := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prevWriter)

	runner := &StreamRunner{
		SC: &config.StreamConfig{StreamUID: "uid_profile_matured_recovery", EnableHLS: true},
		SegState: &hlswriter.SegmentState{
			SegmentPublicationState: hlswriter.SegmentPublicationState{
				CompletedSegments: 1,
			},
		},
	}
	runner.setInputProfileTransition(&inputProfileTransition{
		Kind:                 inputProfileTransitionMatured,
		PreviousInputSummary: "0:video/h264@30.000fps,1:audio/65542@8000Hz/1ch",
		CurrentInputSummary:  "0:video/h264@1920x1080@24.833fps,1:audio/65542@8000Hz/1ch",
		PreviousOutputSig:    "a:65542:8000:1|v:27:0:0",
		CurrentOutputSig:     "a:65542:8000:1|v:27:1920:1080:100",
		Reasons:              []string{"video_geometry", "video_fps"},
	})

	rs := newReconnectSupervisor(runner, nil, "rtsp://example.test/1000")
	rs.awaitingRecovery = true
	rs.recoveryAttempts = 1
	rs.lastCompletedSegments = 0

	rs.observeRecoveryProgress(time.Now())

	logged := buf.String()
	if !strings.Contains(logged, "recovery stabilized after input profile matured on reopen") {
		t.Fatalf("expected profile maturation recovery log, got %q", logged)
	}
	if !strings.Contains(logged, "video_geometry") || !strings.Contains(logged, "video_fps") {
		t.Fatalf("expected maturation reasons in log, got %q", logged)
	}
	if runner.consumeInputProfileTransition() != nil {
		t.Fatal("transition must be consumed after recovery success log")
	}
}
