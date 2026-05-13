package streamrunner

import runnerrtsp "videostream/internal/streamrunner/rtsp"

// handles the asynchronous writing of packets to RTSP outputs.
func (r *StreamRunner) rtspWriter() {
	defer r.WritersWG.Done()
	runnerrtsp.RunWriter(r)
}
