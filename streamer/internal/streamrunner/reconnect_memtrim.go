package streamrunner

import (
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"videostream/internal/logging"
)

const reconnectMemTrimMinInterval = 60 * time.Second

var (
	reconnectMemTrimMu   sync.Mutex
	reconnectMemLastTrim time.Time
)

func maybeTrimAfterReconnect(uid, reason string) {
	now := time.Now()

	reconnectMemTrimMu.Lock()
	if !reconnectMemLastTrim.IsZero() && now.Sub(reconnectMemLastTrim) < reconnectMemTrimMinInterval {
		reconnectMemTrimMu.Unlock()
		return
	}
	reconnectMemLastTrim = now
	reconnectMemTrimMu.Unlock()

	uid = strings.TrimSpace(uid)
	reason = strings.TrimSpace(reason)
	if uid == "" {
		uid = "unknown"
	}
	if reason == "" {
		reason = "reconnect"
	}

	logging.Debugf("reconnect.memtrim: start uid=%s reason=%s", uid, reason)
	runtime.GC()
	debug.FreeOSMemory()
	logging.Debugf("reconnect.memtrim: done uid=%s", uid)
}
