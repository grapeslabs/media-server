package streamrunner

import runnerrtsp "videostream/internal/streamrunner/rtsp"

// handles the asynchronous writing of packets to RTSP outputs.
func (r *StreamRunner) rtspWriter() {
	runnerrtsp.RunWriter(r)
}
