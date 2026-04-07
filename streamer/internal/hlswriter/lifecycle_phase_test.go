package hlswriter

import (
	"testing"

	"github.com/asticode/go-astiav"
)

func TestResolveLifecyclePhase(t *testing.T) {
	if got := ResolveLifecyclePhase(nil); got != SegmentPhaseClosed {
		t.Fatalf("nil state phase = %v, want %v", got, SegmentPhaseClosed)
	}

	tests := []struct {
		name    string
		state   SegmentState
		withCtx bool
		want    SegmentLifecyclePhase
	}{
		{
			name: "closed",
			want: SegmentPhaseClosed,
		},
		{
			name: "priming keyframe",
			state: SegmentState{
				WaitingForKeyframe: true,
			},
			want: SegmentPhasePrimingKeyframe,
		},
		{
			name: "priming audio",
			state: SegmentState{
				WaitingForAudioSync: true,
			},
			want: SegmentPhasePrimingAudio,
		},
		{
			name:    "writing",
			state:   SegmentState{},
			withCtx: true,
			want:    SegmentPhaseWriting,
		},
		{
			name: "rotating",
			state: SegmentState{
				RotationReq: true,
			},
			withCtx: true,
			want:    SegmentPhaseRotating,
		},
		{
			name: "rotation has priority over priming flags",
			state: SegmentState{
				RotationReq:         true,
				WaitingForAudioSync: true,
				WaitingForKeyframe:  true,
			},
			withCtx: true,
			want:    SegmentPhaseRotating,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			state := tc.state
			var ctx *astiav.FormatContext
			if tc.withCtx {
				ctx = astiav.AllocFormatContext()
				if ctx == nil {
					t.Fatalf("AllocFormatContext() returned nil")
				}
				defer ctx.Free()
				state.Ctx = ctx
			}

			got := ResolveLifecyclePhase(&state)
			if got != tc.want {
				t.Fatalf("ResolveLifecyclePhase() = %v, want %v", got, tc.want)
			}

			refreshed := RefreshLifecyclePhase(&state)
			if refreshed != tc.want {
				t.Fatalf("RefreshLifecyclePhase() = %v, want %v", refreshed, tc.want)
			}
			if state.LifecyclePhase != tc.want {
				t.Fatalf("state.LifecyclePhase = %v, want %v", state.LifecyclePhase, tc.want)
			}
		})
	}
}
