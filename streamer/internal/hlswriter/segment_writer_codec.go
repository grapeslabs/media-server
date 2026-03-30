package hlswriter

import (
	"fmt"
	"sort"
	"strings"

	"github.com/asticode/go-astiav"
)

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
	return state.LastPublishedCodecSignature != currentSignature
}
