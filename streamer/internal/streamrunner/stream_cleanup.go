package streamrunner

import (
	"sync/atomic"
	"videostream/internal/config"
	"videostream/internal/hlsbitrate"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
)

func finalizeOrAbortSegment(seg *hlswriter.SegmentState, sc *config.StreamConfig, publishWritten bool) {
	if seg == nil {
		return
	}
	if publishWritten && seg.Ctx != nil && seg.BytesWritten > 0 && sc != nil {
		hlswriter.CloseCurrentSegment(seg, sc, 0)
		return
	}
	hlswriter.AbortCurrentSegmentWithConfig(seg, sc)
}

func closeOrAbortSegment(seg *hlswriter.SegmentState, sc *config.StreamConfig) {
	finalizeOrAbortSegment(seg, sc, true)
}

// CleanupStreamRunnerResources handles the full teardown of a StreamRunner.
func (r *StreamRunner) CleanupStreamRunnerResources() {
	logging.Debugf("CleanupStreamRunnerResources START (uid:%s)", r.SC.StreamUID)

	drained := 0
	for {
		select {
		case pg, ok := <-r.HLSChan:
			if !ok {
				goto afterDrain
			}
			if pg.Pkt != nil {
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

	drainedRTSP := 0
	for {
		select {
		case pg, ok := <-r.RTSPChan:
			if !ok {
				goto afterRTSPDrain
			}
			if pg.Pkt != nil {
				pg.Pkt.Free()
				drainedRTSP++
			}
		default:
			goto afterRTSPDrain
		}
	}
afterRTSPDrain:
	if drainedRTSP > 0 {
		logging.Debugf("CleanupStreamRunnerResources: drained %d packets from RTSPChan (uid:%s)", drainedRTSP, r.SC.StreamUID)
	}

	if r.SegState != nil {
		r.cleanupSegmentStateForTeardown()
	}

	stopTimeoutsBeforeFlush := CountTranscodeStopTimeouts(r.Handlers)
	for _, h := range r.Handlers {
		h.Flush(r)
	}
	stopTimeoutsAfterFlush := CountTranscodeStopTimeouts(r.Handlers)
	transcodeStopTimedOut := stopTimeoutsAfterFlush > stopTimeoutsBeforeFlush
	if transcodeStopTimedOut {
		logging.Criticalf(
			"CleanupStreamRunnerResources: transcode stop timeout detected, skipping destructive input/stream release (uid:%s delta=%d)",
			r.SC.StreamUID,
			stopTimeoutsAfterFlush-stopTimeoutsBeforeFlush,
		)
	}

	if r.IFC != nil && !transcodeStopTimedOut {
		closeFFmpegInput(r.IFC)
		r.IFC = nil
	}

	primary := r.SwapPrimaryStream(nil)
	if primary != nil && r.Handler != nil && r.SC.MountPath != "" {
		r.Handler.RemoveStreamIfMatch(r.SC.MountPath, primary)
		primary.Close()
	}
	transcode := r.SwapTranscodeStream(nil)
	if transcode != nil && r.Handler != nil && r.SC.TranscodeMountPath != "" {
		r.Handler.RemoveStreamIfMatch(r.SC.TranscodeMountPath, transcode)
		transcode.Close()
	}

	r.StreamsMu.Lock()
	streamCount := len(r.Streams)
	if !transcodeStopTimedOut {
		for _, s := range r.Streams {
			s.Close()
		}
	}
	r.Streams = nil
	r.Generation.Add(1)
	r.StreamsMu.Unlock()

	hlswriter.DeleteLivePlaylistSnapshot(r.SC.StreamUID)
	if r.SC != nil && r.SC.EnableHLS && r.SC.StreamUID != "" && atomic.LoadInt32(&r.State) == StateStopping {
		hlsbitrate.DeleteBitrate(r.SC.StreamUID)
	}
	if !transcodeStopTimedOut {
		cleanupFFmpegRuntimeForUID(r.SC.StreamUID, r)
	}

	logging.Debugf("CleanupStreamRunnerResources COMPLETE: freed %d streams (uid:%s)", streamCount, r.SC.StreamUID)
}
