package streamrunner

import (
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
		r.cleanupSegmentStateForTeardown()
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

	hlswriter.DeleteLivePlaylistSnapshot(r.SC.StreamUID)

	logging.Debugf("CleanupStreamRunnerResources COMPLETE: freed %d streams (uid:%s)", streamCount, r.SC.StreamUID)
}
