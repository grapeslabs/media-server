package streamrunner

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

type inputProfileTrack struct {
	Index        int
	MediaType    astiav.MediaType
	CodecID      astiav.CodecID
	Width        int
	Height       int
	FrameRateNum int
	FrameRateDen int
	FPSWeak      bool
	SampleRate   int
	Channels     int
}

type inputProfileSnapshot struct {
	Summary          string
	AVSummary        string
	AuxSummary       string
	RecoverableCount int
	VideoTracks      []inputProfileTrack
	AudioTracks      []inputProfileTrack
	AuxTracks        []inputProfileTrack
}

type inputProfileTransitionKind string

const (
	inputProfileTransitionAcceptedReconfiguration inputProfileTransitionKind = "accepted_reconfiguration"
	inputProfileTransitionMatured                 inputProfileTransitionKind = "input_profile_matured"
)

type inputProfileTransition struct {
	Kind                 inputProfileTransitionKind
	PreviousInputSummary string
	CurrentInputSummary  string
	PreviousOutputSig    string
	CurrentOutputSig     string
	Reasons              []string
}

func dashIfEmpty(v string) string {
	if strings.TrimSpace(v) == "" {
		return "-"
	}
	return v
}

func (c *inputProfileTransition) Summary() string {
	if c == nil {
		return ""
	}
	return fmt.Sprintf(
		"changes=%s input=%s -> %s output=%s -> %s",
		strings.Join(c.Reasons, ","),
		dashIfEmpty(c.PreviousInputSummary),
		dashIfEmpty(c.CurrentInputSummary),
		dashIfEmpty(c.PreviousOutputSig),
		dashIfEmpty(c.CurrentOutputSig),
	)
}

func (c *inputProfileTransition) ReopenLogLabel() string {
	if c == nil {
		return ""
	}
	if c.Kind == inputProfileTransitionMatured {
		return "input profile matured on reopen"
	}
	return "accepted input reconfiguration on reopen"
}

func (c *inputProfileTransition) RecoveryLogLabel() string {
	if c == nil {
		return ""
	}
	if c.Kind == inputProfileTransitionMatured {
		return "recovery stabilized after input profile matured on reopen"
	}
	return "recovery stabilized after accepted input reconfiguration"
}

func frameRateForStream(is *astiav.Stream) astiav.Rational {
	if is == nil {
		return astiav.NewRational(0, 0)
	}
	fr := is.AvgFrameRate()
	if fr.Den() > 0 && fr.Num() > 0 {
		return fr
	}
	rfr := is.RFrameRate()
	if rfr.Den() > 0 && rfr.Num() > 0 {
		return rfr
	}
	return astiav.NewRational(0, 0)
}

func inputProfileTrackFromStream(is *astiav.Stream) inputProfileTrack {
	track := inputProfileTrack{}
	if is == nil {
		return track
	}
	track.Index = is.Index()
	track.FrameRateNum = frameRateForStream(is).Num()
	track.FrameRateDen = frameRateForStream(is).Den()
	if cp := is.CodecParameters(); cp != nil {
		track.MediaType = cp.MediaType()
		track.CodecID = cp.CodecID()
		track.Width = cp.Width()
		track.Height = cp.Height()
		track.SampleRate = int(cp.SampleRate())
		track.Channels = int(cp.ChannelLayout().Channels())
	}
	return track
}

func inputProfileTrackFromStreamState(ss *StreamState) inputProfileTrack {
	if ss == nil {
		return inputProfileTrack{}
	}
	track := inputProfileTrackFromStream(ss.InputStream)
	track.FPSWeak = ss.FrameRateSanitized
	return track
}

func formatTrackFPS(track inputProfileTrack) string {
	if track.FrameRateNum <= 0 || track.FrameRateDen <= 0 {
		return ""
	}
	fps := float64(track.FrameRateNum) / float64(track.FrameRateDen)
	if fps <= 0 || math.IsNaN(fps) || math.IsInf(fps, 0) {
		return ""
	}
	return fmt.Sprintf("@%.3ffps", fps)
}

func (t inputProfileTrack) summary() string {
	base := fmt.Sprintf("%d:%s/%v", t.Index, mediaTypeLabel(t.MediaType), t.CodecID)
	switch t.MediaType {
	case astiav.MediaTypeVideo:
		if t.Width > 0 && t.Height > 0 {
			base += fmt.Sprintf("@%dx%d", t.Width, t.Height)
		}
		base += formatTrackFPS(t)
	case astiav.MediaTypeAudio:
		if t.SampleRate > 0 || t.Channels > 0 {
			base += fmt.Sprintf("@%dHz/%dch", t.SampleRate, t.Channels)
		}
	}
	return base
}

func summarizeTracks(tracks []inputProfileTrack) string {
	if len(tracks) == 0 {
		return ""
	}
	parts := make([]string, 0, len(tracks))
	for _, track := range tracks {
		parts = append(parts, track.summary())
	}
	return strings.Join(parts, ",")
}

func snapshotInputProfileFromFormatContext(ifc *astiav.FormatContext) inputProfileSnapshot {
	if ifc == nil {
		return inputProfileSnapshot{}
	}
	profile := inputProfileSnapshot{}
	tracks := make([]inputProfileTrack, 0, len(ifc.Streams()))
	for _, is := range ifc.Streams() {
		tracks = append(tracks, inputProfileTrackFromStream(is))
	}
	sort.Slice(tracks, func(i, j int) bool { return tracks[i].Index < tracks[j].Index })
	for _, track := range tracks {
		switch track.MediaType {
		case astiav.MediaTypeVideo:
			profile.VideoTracks = append(profile.VideoTracks, track)
			profile.RecoverableCount++
		case astiav.MediaTypeAudio:
			profile.AudioTracks = append(profile.AudioTracks, track)
			profile.RecoverableCount++
		default:
			profile.AuxTracks = append(profile.AuxTracks, track)
		}
	}
	av := append(append([]inputProfileTrack{}, profile.VideoTracks...), profile.AudioTracks...)
	sort.Slice(av, func(i, j int) bool { return av[i].Index < av[j].Index })
	profile.AVSummary = summarizeTracks(av)
	profile.AuxSummary = summarizeTracks(profile.AuxTracks)
	parts := make([]string, 0, 2)
	if profile.AVSummary != "" {
		parts = append(parts, profile.AVSummary)
	}
	if profile.AuxSummary != "" {
		parts = append(parts, profile.AuxSummary)
	}
	profile.Summary = strings.Join(parts, ",")
	return profile
}

func snapshotInputProfileFromStreamStates(streams map[int]*StreamState) inputProfileSnapshot {
	if len(streams) == 0 {
		return inputProfileSnapshot{}
	}
	profile := inputProfileSnapshot{}
	tracks := make([]inputProfileTrack, 0, len(streams))
	for _, ss := range streams {
		tracks = append(tracks, inputProfileTrackFromStreamState(ss))
	}
	sort.Slice(tracks, func(i, j int) bool { return tracks[i].Index < tracks[j].Index })
	for _, track := range tracks {
		switch track.MediaType {
		case astiav.MediaTypeVideo:
			profile.VideoTracks = append(profile.VideoTracks, track)
			profile.RecoverableCount++
		case astiav.MediaTypeAudio:
			profile.AudioTracks = append(profile.AudioTracks, track)
			profile.RecoverableCount++
		default:
			profile.AuxTracks = append(profile.AuxTracks, track)
		}
	}
	av := append(append([]inputProfileTrack{}, profile.VideoTracks...), profile.AudioTracks...)
	sort.Slice(av, func(i, j int) bool { return av[i].Index < av[j].Index })
	profile.AVSummary = summarizeTracks(av)
	profile.AuxSummary = summarizeTracks(profile.AuxTracks)
	parts := make([]string, 0, 2)
	if profile.AVSummary != "" {
		parts = append(parts, profile.AVSummary)
	}
	if profile.AuxSummary != "" {
		parts = append(parts, profile.AuxSummary)
	}
	profile.Summary = strings.Join(parts, ",")
	return profile
}

func snapshotInputProfileWithWeakHints(ifc *astiav.FormatContext, streams map[int]*StreamState) inputProfileSnapshot {
	if ifc == nil {
		return snapshotInputProfileFromStreamStates(streams)
	}
	profile := snapshotInputProfileFromFormatContext(ifc)
	if len(streams) == 0 {
		return profile
	}
	for i := range profile.VideoTracks {
		if ss := streams[profile.VideoTracks[i].Index]; ss != nil {
			profile.VideoTracks[i].FPSWeak = ss.FrameRateSanitized
		}
	}
	for i := range profile.AudioTracks {
		if ss := streams[profile.AudioTracks[i].Index]; ss != nil {
			profile.AudioTracks[i].FPSWeak = ss.FrameRateSanitized
		}
	}
	return profile
}

func validateRecoverableInputProfile(profile inputProfileSnapshot) error {
	if profile.RecoverableCount > 0 {
		return nil
	}
	return fmt.Errorf("input profile has no recoverable audio/video streams: %s", dashIfEmpty(profile.Summary))
}

func outputSignatureFromStreamStates(streams map[int]*StreamState) string {
	return hlswriter.BuildCodecSignatureFromStreamStates(streams)
}

func firstTrack(tracks []inputProfileTrack) (inputProfileTrack, bool) {
	if len(tracks) == 0 {
		return inputProfileTrack{}, false
	}
	return tracks[0], true
}

func sameFPS(a, b inputProfileTrack) bool {
	if a.FrameRateNum <= 0 || a.FrameRateDen <= 0 || b.FrameRateNum <= 0 || b.FrameRateDen <= 0 {
		return a.FrameRateNum == b.FrameRateNum && a.FrameRateDen == b.FrameRateDen
	}
	left := float64(a.FrameRateNum) / float64(a.FrameRateDen)
	right := float64(b.FrameRateNum) / float64(b.FrameRateDen)
	return math.Abs(left-right) < 0.01
}

func appendReasonIfMissing(reasons []string, reason string) []string {
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

func canTreatAsWeakBaselineMaturation(previousInput inputProfileSnapshot, reasons []string) bool {
	if len(reasons) == 0 {
		return false
	}
	prevVideo, hasPrevVideo := firstTrack(previousInput.VideoTracks)
	if !hasPrevVideo {
		return false
	}

	for _, reason := range reasons {
		switch reason {
		case "video_geometry":
			if prevVideo.Width > 0 && prevVideo.Height > 0 {
				return false
			}
		case "video_fps":
			if !prevVideo.FPSWeak && prevVideo.FrameRateNum > 0 && prevVideo.FrameRateDen > 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func classifyInputProfileTransition(previousInput inputProfileSnapshot, previousOutputSig string, currentInput inputProfileSnapshot, currentOutputSig string) *inputProfileTransition {
	avChanged := previousInput.AVSummary != currentInput.AVSummary
	auxChanged := previousInput.AuxSummary != currentInput.AuxSummary
	outputChanged := previousOutputSig != currentOutputSig
	if previousOutputSig != "" && currentOutputSig != "" {
		prevAudio, prevVideo := hlswriter.SplitCodecSignature(previousOutputSig)
		curAudio, curVideo := hlswriter.SplitCodecSignature(currentOutputSig)
		outputChanged = prevAudio != curAudio || !hlswriter.VideoSignaturesEquivalent(prevVideo, curVideo)
	}
	if !avChanged && !outputChanged {
		return nil
	}

	reasons := make([]string, 0, 6)
	prevVideo, hasPrevVideo := firstTrack(previousInput.VideoTracks)
	curVideo, hasCurVideo := firstTrack(currentInput.VideoTracks)
	switch {
	case hasPrevVideo != hasCurVideo:
		reasons = appendReasonIfMissing(reasons, "video_presence")
	case hasPrevVideo && hasCurVideo:
		if prevVideo.CodecID != curVideo.CodecID {
			reasons = appendReasonIfMissing(reasons, "video_codec")
		}
		if prevVideo.Width != curVideo.Width || prevVideo.Height != curVideo.Height {
			reasons = appendReasonIfMissing(reasons, "video_geometry")
		}
		if !sameFPS(prevVideo, curVideo) {
			reasons = appendReasonIfMissing(reasons, "video_fps")
		}
	}

	prevAudio, hasPrevAudio := firstTrack(previousInput.AudioTracks)
	curAudio, hasCurAudio := firstTrack(currentInput.AudioTracks)
	switch {
	case hasPrevAudio != hasCurAudio:
		reasons = appendReasonIfMissing(reasons, "audio_presence")
	case hasPrevAudio && hasCurAudio:
		if prevAudio.CodecID != curAudio.CodecID {
			reasons = appendReasonIfMissing(reasons, "audio_codec")
		}
		if prevAudio.SampleRate != curAudio.SampleRate || prevAudio.Channels != curAudio.Channels {
			reasons = appendReasonIfMissing(reasons, "audio_layout")
		}
	}

	if auxChanged {
		reasons = appendReasonIfMissing(reasons, "auxiliary_streams")
	}
	if len(reasons) == 0 {
		return nil
	}

	kind := inputProfileTransitionAcceptedReconfiguration
	if canTreatAsWeakBaselineMaturation(previousInput, reasons) {
		kind = inputProfileTransitionMatured
	}

	return &inputProfileTransition{
		Kind:                 kind,
		PreviousInputSummary: previousInput.Summary,
		CurrentInputSummary:  currentInput.Summary,
		PreviousOutputSig:    previousOutputSig,
		CurrentOutputSig:     currentOutputSig,
		Reasons:              reasons,
	}
}

func (r *StreamRunner) lastKnownInputProfile() inputProfileSnapshot {
	if r == nil {
		return inputProfileSnapshot{}
	}
	r.ProfileMu.Lock()
	defer r.ProfileMu.Unlock()
	return r.LastInputProfile
}

func (r *StreamRunner) lastKnownOutputSignature() string {
	if r == nil {
		return ""
	}
	r.HLSWriteMu.Lock()
	if r.SegState != nil && r.SegState.HasLastPublishedCodecSignature && r.SegState.LastPublishedCodecSignature != "" {
		sig := r.SegState.LastPublishedCodecSignature
		r.HLSWriteMu.Unlock()
		return sig
	}
	r.HLSWriteMu.Unlock()

	r.ProfileMu.Lock()
	if r.LastOutputSignature != "" {
		sig := r.LastOutputSignature
		r.ProfileMu.Unlock()
		return sig
	}
	r.ProfileMu.Unlock()

	r.StreamsMu.RLock()
	defer r.StreamsMu.RUnlock()
	return outputSignatureFromStreamStates(r.Streams)
}

func (r *StreamRunner) updateKnownProfiles(inputProfile inputProfileSnapshot, outputSig string) {
	if r == nil {
		return
	}
	r.ProfileMu.Lock()
	r.LastInputProfile = inputProfile
	r.LastOutputSignature = outputSig
	r.ProfileMu.Unlock()
}

func (r *StreamRunner) setInputProfileTransition(change *inputProfileTransition) {
	if r == nil {
		return
	}
	r.ProfileMu.Lock()
	r.PendingInputProfileTransition = change
	r.ProfileMu.Unlock()
}

func (r *StreamRunner) consumeInputProfileTransition() *inputProfileTransition {
	if r == nil {
		return nil
	}
	r.ProfileMu.Lock()
	defer r.ProfileMu.Unlock()
	change := r.PendingInputProfileTransition
	r.PendingInputProfileTransition = nil
	return change
}

func (r *StreamRunner) clearInputProfileTransition() {
	if r == nil {
		return
	}
	r.ProfileMu.Lock()
	r.PendingInputProfileTransition = nil
	r.ProfileMu.Unlock()
}
