package hlswriter

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"videostream/internal/streamstate"

	"github.com/asticode/go-astiav"
)

type videoSignatureParts struct {
	codecID    int
	width      int
	height     int
	profile    int
	hasProfile bool
}

func parseVideoSignature(signature string) (videoSignatureParts, bool) {
	if !strings.HasPrefix(signature, "v:") {
		return videoSignatureParts{}, false
	}
	raw := strings.TrimPrefix(signature, "v:")
	parts := strings.Split(raw, ":")
	if len(parts) != 3 && len(parts) != 4 {
		return videoSignatureParts{}, false
	}

	codecID, err := strconv.Atoi(parts[0])
	if err != nil {
		return videoSignatureParts{}, false
	}
	width, err := strconv.Atoi(parts[1])
	if err != nil {
		return videoSignatureParts{}, false
	}
	height, err := strconv.Atoi(parts[2])
	if err != nil {
		return videoSignatureParts{}, false
	}

	parsed := videoSignatureParts{
		codecID: codecID,
		width:   width,
		height:  height,
	}
	if len(parts) == 4 {
		profile, err := strconv.Atoi(parts[3])
		if err != nil {
			return videoSignatureParts{}, false
		}
		parsed.profile = profile
		parsed.hasProfile = true
	}
	return parsed, true
}

func videoSignaturesEquivalent(previousSignature, currentSignature string) bool {
	if previousSignature == "" || currentSignature == "" {
		return previousSignature == currentSignature
	}

	prev, okPrev := parseVideoSignature(previousSignature)
	curr, okCurr := parseVideoSignature(currentSignature)
	if !okPrev || !okCurr {
		return previousSignature == currentSignature
	}

	if prev.codecID != curr.codecID || prev.width != curr.width || prev.height != curr.height {
		return false
	}
	if prev.hasProfile && curr.hasProfile && prev.profile != curr.profile {
		return false
	}
	return true
}

// VideoSignaturesEquivalent compares HLS video signatures while treating an
// omitted profile as compatible with a concrete profile for the same codec and
// geometry.
func VideoSignaturesEquivalent(previousSignature, currentSignature string) bool {
	return videoSignaturesEquivalent(previousSignature, currentSignature)
}

func codecSignaturePartFromStreamState(ss *streamstate.StreamState) (string, bool) {
	if ss == nil || ss.InputStream == nil || ss.InputStream.CodecParameters() == nil {
		return "", false
	}
	cp := ss.InputStream.CodecParameters()
	switch ss.CachedMediaType {
	case astiav.MediaTypeVideo:
		codecID := ss.EffectiveCodecID()
		if codecID == 0 {
			return "", false
		}
		profile := cp.Profile()
		if ss.UseTranscode && ss.TranscodeCodecID != 0 && ss.TranscodeCodecID != cp.CodecID() {
			profile = astiav.ProfileUnknown
		}
		if profile != astiav.ProfileUnknown {
			return fmt.Sprintf("v:%d:%d:%d:%d", codecID, cp.Width(), cp.Height(), profile), true
		}
		return fmt.Sprintf("v:%d:%d:%d", codecID, cp.Width(), cp.Height()), true
	case astiav.MediaTypeAudio:
		codecID := ss.EffectiveCodecID()
		if codecID == 0 {
			return "", false
		}
		sampleRate := int(cp.SampleRate())
		if ss.TranscodeSampleRate > 0 {
			sampleRate = ss.TranscodeSampleRate
		}
		channels := int(cp.ChannelLayout().Channels())
		if ss.TranscodeChannelLayout.Channels() > 0 {
			channels = int(ss.TranscodeChannelLayout.Channels())
		}
		return fmt.Sprintf("a:%d:%d:%d", codecID, sampleRate, channels), true
	default:
		return "", false
	}
}

// BuildCodecSignatureFromStreamStates builds the same output-relevant codec
// signature shape used by HLS segment publication, but from runner stream state.
func BuildCodecSignatureFromStreamStates(streams map[int]*streamstate.StreamState) string {
	if len(streams) == 0 {
		return ""
	}
	indexes := make([]int, 0, len(streams))
	for idx := range streams {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)

	parts := make([]string, 0, len(indexes))
	for _, idx := range indexes {
		if part, ok := codecSignaturePartFromStreamState(streams[idx]); ok {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

func segmentCodecSignatureFromState(state *SegmentState) string {
	if state == nil || len(state.StreamMap) == 0 {
		return ""
	}
	inIdx := make([]int, 0, len(state.StreamMap))
	for idx := range state.StreamMap {
		inIdx = append(inIdx, idx)
	}
	sort.Ints(inIdx)

	parts := make([]string, 0, len(inIdx))
	for _, idx := range inIdx {
		out := state.StreamMap[idx]
		if out == nil || out.CodecParameters() == nil {
			continue
		}
		cp := out.CodecParameters()
		mt, ok := state.OutStreamMedia[out.Index()]
		if !ok {
			mt = cp.MediaType()
		}
		switch mt {
		case astiav.MediaTypeVideo:
			profile := cp.Profile()
			if profile != astiav.ProfileUnknown {
				parts = append(parts, fmt.Sprintf("v:%d:%d:%d:%d", cp.CodecID(), cp.Width(), cp.Height(), profile))
			} else {
				parts = append(parts, fmt.Sprintf("v:%d:%d:%d", cp.CodecID(), cp.Width(), cp.Height()))
			}
		case astiav.MediaTypeAudio:
			parts = append(parts, fmt.Sprintf("a:%d:%d:%d", cp.CodecID(), cp.SampleRate(), cp.ChannelLayout().Channels()))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

func shouldForceDiscontinuityByCodecSignature(state *SegmentState, currentSignature string) bool {
	if state == nil || state.PendingDiscontinuity {
		return false
	}
	if !state.HasLastPublishedCodecSignature || state.LastPublishedCodecSignature == "" || currentSignature == "" {
		return false
	}
	if state.LastPublishedCodecSignature == currentSignature {
		return false
	}

	_, prevVideoSig := SplitCodecSignature(state.LastPublishedCodecSignature)
	_, currentVideoSig := SplitCodecSignature(currentSignature)
	// Signature fallback is reserved for real video-format boundary changes.
	// Audio-only changes and temporary audio-track presence flaps are handled
	// by dedicated audio discontinuity logic and must not force extra markers.
	if prevVideoSig == "" || currentVideoSig == "" {
		return false
	}
	return !videoSignaturesEquivalent(prevVideoSig, currentVideoSig)
}
