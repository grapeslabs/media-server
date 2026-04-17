package hlswriter

import "sync"

type OffloadSegmentEnqueuedEvent struct {
	StreamUID     string
	OutputDir     string
	SegmentID     int64
	TargetBackend string
	Created       bool
}

type OffloadSegmentEventHook func(event OffloadSegmentEnqueuedEvent)

var (
	offloadSegmentEventHookMu sync.RWMutex
	offloadSegmentEventHook   OffloadSegmentEventHook
)

func SetOffloadSegmentEventHook(hook OffloadSegmentEventHook) {
	offloadSegmentEventHookMu.Lock()
	offloadSegmentEventHook = hook
	offloadSegmentEventHookMu.Unlock()
}

func ResetOffloadSegmentEventHook() {
	SetOffloadSegmentEventHook(nil)
}

func NotifyOffloadSegmentEnqueued(event OffloadSegmentEnqueuedEvent) {
	offloadSegmentEventHookMu.RLock()
	hook := offloadSegmentEventHook
	offloadSegmentEventHookMu.RUnlock()
	if hook != nil {
		hook(event)
	}
}
