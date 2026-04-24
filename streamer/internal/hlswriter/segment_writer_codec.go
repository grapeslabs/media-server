package hlswriter

import (
	"fmt"
	"strconv"
	"sort"
	"strings"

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
