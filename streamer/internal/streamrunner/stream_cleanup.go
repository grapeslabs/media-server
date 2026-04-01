package streamrunner

import (
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
)

func closeOrAbortSegment(seg *hlswriter.SegmentState, sc *config.StreamConfig) {
	if seg == nil {
		return
	}
	if seg.Ctx != nil && seg.BytesWritten > 0 && sc != nil {
		hlswriter.CloseCurrentSegment(seg, sc, 0)
		return
	}
	hlswriter.AbortCurrentSegment(seg)
}

// CleanupStreamRunnerResources handles the full teardown of a StreamRunner.
func (r *StreamRunner) CleanupStreamRunnerResources() {
	logging.Debugf("CleanupStreamRunnerResources START (uid:%s)", r.SC.StreamUID)

	drained := 0
	for {
		select {
		case pg := <-r.HLSChan:
			if pg.Pkt != nil {
				pg.Pkt.Unref()
				pg.Pkt.Free()
				drained++
			}
		default:
			goto afterDrain
		}
	}
afterDrain:
	if drained > 0 {
		logging.Debugf("CleanupStreamRunnerResources: drained %d packets from HLSChan (uid:%s)", drained, r.SC.StreamUID)
	}

	if r.SegState != nil {
		r.HLSWriteMu.Lock()
		closeOrAbortSegment(r.SegState, r.SC)
		r.SegState.StreamMap = nil
		r.SegState.OutStreamMedia = nil
		r.SegState.LastPtsUnits = nil
		r.SegState.LastMuxerDts = nil
		r.SegState.LastMuxerPts = nil
		r.SegState.LastParamHash = nil
		hlswriter.MarkTimelineDiscontinuity(r.SegState)
		r.SegState.LastVideoSec = 0
		r.SegState.LastAudioSec = 0
		r.SegState.AVSyncOffsetSec = 0
		r.SegState.AVSyncReady = false
		r.SegState.WaitingForAudioSync = false
		r.SegState.WaitingAudioSince = time.Time{}
		r.SegState.WaitingForKeyframe = false
		r.SegState.WaitingKeyframeSince = time.Time{}
		r.SegState.PendingKeyPTS = 0
		r.SegState.VideoTimeShiftSec = 0
		r.SegState.VideoConfigWaitSince = time.Time{}
		r.SegState.StartupWaitSince = time.Time{}
		r.SegState.LastStartupWarn = time.Time{}
		r.SegState.SegmentVideoPkts = 0
		r.SegState.SegmentAudioPkts = 0
		r.SegState.SegmentFirstVideo = 0
		r.SegState.SegmentLastVideo = 0
		r.SegState.SegmentFirstAudio = 0
		r.SegState.SegmentLastAudio = 0
		r.SegState.PendingAudioSwitchTransition = false
		r.SegState.PendingAudioSwitchRollback = false
		r.SegState.SegmentTransitionAudioSwitch = false
		r.SegState.SegmentTransitionRollback = false
		r.SegState.SegmentEndedByAudioSwitch = false
		r.SegState.SegmentAudioTimingDiscontinuity = false
		r.SegState.SegmentAudioValidPackets = nil
		r.SegState.SegmentAudioInvalidPackets = nil
		r.SegState.InvalidAVDropStreak = 0
		r.SegState.LastInvalidAVDrop = time.Time{}
		r.SegState.CorruptInputStreak = 0
		r.SegState.LastCorruptInputAt = time.Time{}
		r.SegState.LastCorruptInputLog = time.Time{}
		r.SegState.LastCorruptInputMedia = 0
		r.SegState.LastCorruptInputStream = 0
		r.SegState.NeedInputReconnect = false
		r.SegState.NeedInputReconnectInfo = ""
		r.SegState.MuxWriteErrStreak = 0
		r.SegState.LastMuxWriteErrLog = time.Time{}
		hlswriter.ReleasePendingBuffers(r.SegState)
		hlswriter.ClearPacketFreshnessState(r.SegState)
		r.SegState.AudioTransitionBaseAudioSignature = ""
		r.SegState.AudioTransitionBaseVideoSignature = ""
		r.SegState.AudioTransitionTargetAudioSignature = ""
		r.SegState.AudioTransitionTargetVideoSignature = ""
		r.HLSWriteMu.Unlock()
	}

	for _, h := range r.Handlers {
		h.Flush(r)
	}

	if r.IFC != nil {
		closeFFmpegInput(r.IFC)
		r.IFC = nil
	}

	if r.GStream != nil && r.Handler != nil && r.SC.MountPath != "" {
		r.Handler.RemoveStreamIfMatch(r.SC.MountPath, r.GStream)
		r.GStream.Close()
		r.GStream = nil
	}
	if r.GStreamTranscode != nil && r.Handler != nil && r.SC.TranscodeMountPath != "" {
		r.Handler.RemoveStreamIfMatch(r.SC.TranscodeMountPath, r.GStreamTranscode)
		r.GStreamTranscode.Close()
		r.GStreamTranscode = nil
	}

	r.StreamsMu.Lock()
	streamCount := len(r.Streams)
	for _, s := range r.Streams {
		s.Close()
	}
	r.Streams = nil
	r.Generation.Add(1)
	r.StreamsMu.Unlock()

	logging.Debugf("CleanupStreamRunnerResources COMPLETE: freed %d streams (uid:%s)", streamCount, r.SC.StreamUID)
}
