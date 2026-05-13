package packet

import (
	"math"
	"os"

	"videostream/internal/config"
)

// attempts to remove a file and ignores any errors.
func osRemoveSafe(path string) {
	if path == "" {
		return
	}
	_ = os.Remove(path)
}

// calculates the stable start time for a segment based on its PTS.
func canonicalStartForPTS(pts float64, segDur int) float64 {
	if segDur <= 0 {
		return pts
	}
	seg := float64(segDur)
	return math.Floor(pts/seg) * seg
}

func segmentStartForPacket(pts float64, sc *config.StreamConfig, hasVideo bool, isVideo bool, isKey bool) float64 {
	if sc == nil || sc.SegmentDuration <= 0 {
		return pts
	}
	if hasVideo && isVideo && isKey {
		return pts
	}
	return canonicalStartForPTS(pts, sc.SegmentDuration)
}
