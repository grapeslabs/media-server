package hlswriter

import "github.com/asticode/go-astiav"

func freePacketLists(lists map[int][]*astiav.Packet) {
	for _, list := range lists {
		for _, p := range list {
			if p == nil {
				continue
			}
			p.Unref()
			p.Free()
		}
	}
}

func ReleasePendingBuffers(state *SegmentState) {
	if state == nil {
		return
	}
	if state.PendingAudio != nil {
		freePacketLists(state.PendingAudio)
	}
	state.PendingAudio = nil
	state.PendingAudioTB = nil

	if state.PendingVideo != nil {
		freePacketLists(state.PendingVideo)
	}
	state.PendingVideo = nil
	state.PendingVideoTB = nil
	state.PendingVideoAt = nil
	state.PendingVideoSignature = nil
}

func ClearPacketFreshnessState(state *SegmentState) {
	if state == nil {
		return
	}
	state.AudioPacketSeenAt = nil
	state.NoTSVideoLastWall = nil
	state.NoTSVideoLastBase = nil
	state.NoTSVideoLastLog = nil
}
