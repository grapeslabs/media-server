package hlswriter

func ResolveLifecyclePhase(state *SegmentState) SegmentLifecyclePhase {
	if state == nil {
		return SegmentPhaseClosed
	}
	if state.RotationReq {
		return SegmentPhaseRotating
	}
	if state.WaitingForAudioSync {
		return SegmentPhasePrimingAudio
	}
	if state.WaitingForKeyframe {
		return SegmentPhasePrimingKeyframe
	}
	if state.Ctx == nil {
		return SegmentPhaseClosed
	}
	return SegmentPhaseWriting
}

func RefreshLifecyclePhase(state *SegmentState) SegmentLifecyclePhase {
	phase := ResolveLifecyclePhase(state)
	if state != nil {
		state.LifecyclePhase = phase
	}
	return phase
}
