package packet

import "testing"

type muxBoundaryInput struct {
	pts int64
	dts int64
}

func TestMuxBoundaryMonotonicSequence(t *testing.T) {
	cases := []struct {
		name    string
		isVideo bool
		inputs  []muxBoundaryInput
	}{
		{
			name:    "video",
			isVideo: true,
			inputs: []muxBoundaryInput{
				{pts: 0, dts: 0},
				{pts: 5, dts: 5},
				{pts: 5, dts: 5},
				{pts: -1, dts: -1},
				{pts: 7, dts: 6},
				{pts: 4, dts: 4},
				{pts: 100, dts: 120},
				{pts: 121, dts: 121},
				{pts: 300, dts: 200},
			},
		},
		{
			name:    "audio",
			isVideo: false,
			inputs: []muxBoundaryInput{
				{pts: 0, dts: 0},
				{pts: 1, dts: 1},
				{pts: 1, dts: 1},
				{pts: -1, dts: -1},
				{pts: 4, dts: 3},
				{pts: 2, dts: 2},
				{pts: 90, dts: 110},
				{pts: 111, dts: 111},
				{pts: 112, dts: 80},
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			lastMuxPts := int64(0)
			lastMuxDts := int64(0)

			for i, in := range tc.inputs {
				pts, dts := normalizeMuxerTimestamps(in.pts, in.dts, lastMuxPts, lastMuxDts, tc.isVideo, 0)
				if dts <= lastMuxDts {
					t.Fatalf("step=%d dts=%d lastMuxDts=%d: dts must be strictly monotonic", i, dts, lastMuxDts)
				}
				if pts < dts {
					t.Fatalf("step=%d pts=%d dts=%d: pts must be >= dts", i, pts, dts)
				}
				if !tc.isVideo && pts <= lastMuxPts {
					t.Fatalf("step=%d pts=%d lastMuxPts=%d: audio pts must be strictly monotonic", i, pts, lastMuxPts)
				}
				lastMuxPts = pts
				lastMuxDts = dts
			}
		})
	}
}

func TestFirstBoundaryVideoPTSAfterPreviousSegment(t *testing.T) {
	got := firstBoundaryVideoPTSAfterPreviousSegment(
		1000,
		960,
		1000,
		true,
		true,
		40,
	)
	if got != 1040 {
		t.Fatalf("first boundary PTS = %d, want 1040", got)
	}

	got = firstBoundaryVideoPTSAfterPreviousSegment(
		1120,
		1080,
		1000,
		true,
		true,
		40,
	)
	if got != 1120 {
		t.Fatalf("already advancing first boundary PTS = %d, want 1120", got)
	}

	got = firstBoundaryVideoPTSAfterPreviousSegment(
		1000,
		960,
		1000,
		true,
		false,
		40,
	)
	if got != 1000 {
		t.Fatalf("non-boundary PTS = %d, want 1000", got)
	}
}
