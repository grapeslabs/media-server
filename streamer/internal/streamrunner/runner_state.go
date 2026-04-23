package streamrunner

import "sync/atomic"

func (r *StreamRunner) setState(state int32) {
	if r == nil {
		return
	}
	atomic.StoreInt32(&r.State, state)
}
