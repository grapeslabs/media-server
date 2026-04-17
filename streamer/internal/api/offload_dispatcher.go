package api

import (
	"strings"
	"sync"

	"videostream/internal/config"
)

type offloadStreamRegistrar interface {
	RegisterStream(config.StreamConfig)
	UnregisterStream(streamUID string, outputDir string)
}

var (
	offloadDispatcherMu sync.RWMutex
	offloadDispatcher   offloadStreamRegistrar
)

func SetOffloadDispatcher(dispatcher offloadStreamRegistrar) {
	offloadDispatcherMu.Lock()
	offloadDispatcher = dispatcher
	offloadDispatcherMu.Unlock()
}

func syncOffloadStreamRegistration(sc config.StreamConfig) {
	offloadDispatcherMu.RLock()
	dispatcher := offloadDispatcher
	offloadDispatcherMu.RUnlock()
	if dispatcher == nil {
		return
	}
	dispatcher.RegisterStream(sc)
}

func syncOffloadStreamRemoval(streamUID string, outputDir string) {
	offloadDispatcherMu.RLock()
	dispatcher := offloadDispatcher
	offloadDispatcherMu.RUnlock()
	if dispatcher == nil {
		return
	}
	dispatcher.UnregisterStream(strings.TrimSpace(streamUID), strings.TrimSpace(outputDir))
}
