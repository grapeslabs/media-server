package streamrunner

import (
	"strings"
	"time"
	"videostream/internal/logging"
)

const reconnectRequestThrottle = 5 * time.Second

func (r *StreamRunner) RequestInputReconnect(reason string) {
	r.requestInputReconnect(reason, false)
}

func (r *StreamRunner) RequestInputReconnectHard(reason string) {
	r.requestInputReconnect(reason, true)
}

func (r *StreamRunner) requestInputReconnect(reason string, hard bool) {
	if r == nil {
		return
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "unspecified reason"
	}

	now := time.Now().UnixNano()
	prev := r.LastReconnectReqNs.Load()
	throttled := prev != 0 && now-prev < int64(reconnectRequestThrottle)

	if hard {
		r.ReconnectMu.Lock()
		r.ReconnectReason = reason
		r.ReconnectMu.Unlock()
		r.HardReconnectReq.Store(1)
		r.ReconnectReq.Store(1)

		if !throttled {
			r.LastReconnectReqNs.Store(now)
			uid := ""
			if r.SC != nil {
				uid = r.SC.StreamUID
			}
			logging.Errorf("input HARD reconnect requested (uid:%s): %s", uid, reason)
		}
		return
	}

	if throttled {
		return
	}
	r.LastReconnectReqNs.Store(now)
	r.ReconnectMu.Lock()
	r.ReconnectReason = reason
	r.ReconnectMu.Unlock()
	r.ReconnectReq.Store(1)

	uid := ""
	if r.SC != nil {
		uid = r.SC.StreamUID
	}
	logging.Errorf("input reconnect requested (uid:%s): %s", uid, reason)
}

func (r *StreamRunner) popReconnectRequest() (string, bool, bool) {
	if r == nil {
		return "", false, false
	}
	if !r.ReconnectReq.CompareAndSwap(1, 0) {
		return "", false, false
	}
	hard := r.HardReconnectReq.CompareAndSwap(1, 0)
	r.ReconnectMu.Lock()
	reason := strings.TrimSpace(r.ReconnectReason)
	r.ReconnectReason = ""
	r.ReconnectMu.Unlock()
	if reason == "" {
		reason = "unspecified reason"
	}
	return reason, hard, true
}
