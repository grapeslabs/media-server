package streamrunner

import runnerhls "videostream/internal/streamrunner/hls"

// handles the asynchronous writing of packets to HLS segments.
func (r *StreamRunner) hlsWriter() {
	defer r.WritersWG.Done()
	runnerhls.RunWriter(r)
}

func (r *StreamRunner) markHLSDiscontinuity(waitForKeyframe bool, reason string) {
	runnerhls.MarkDiscontinuity(r, waitForKeyframe, reason)
}
