package streamrunner

import runnerrtsp "videostream/internal/streamrunner/rtsp"

// RTSPStopChan returns the channel used to stop RTSP packet proxying.
func (r *StreamRunner) RTSPStopChan() <-chan struct{} {
	if r == nil {
		return nil
	}
	return r.RTSPStop
}

// RTSPQueue returns the RTSP packet queue.
func (r *StreamRunner) RTSPQueue() <-chan runnerrtsp.PacketWithGen {
	if r == nil {
		return nil
	}
	return r.RTSPChan
}

// EnqueueRTSP attempts to enqueue a packet into the RTSP proxy queue.
func (r *StreamRunner) EnqueueRTSP(pg runnerrtsp.PacketWithGen) bool {
	if r == nil || r.RTSPChan == nil {
		return false
	}
	select {
	case r.RTSPChan <- pg:
		return true
	default:
		return false
	}
}
