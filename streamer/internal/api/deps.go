package api

import (
	"net/http"

	"videostream/internal/apihelper"
	"videostream/internal/config"
	"videostream/internal/stream"
)

type configManager interface {
	GetConfig() *config.Config
	SaveStream(sc config.StreamConfig, mode apihelper.StreamSaveMode) (bool, config.StreamConfig, error)
	SaveToDisk() error
	IsStreamExists(uid string) bool
	FindStreamByUID(uid string) (config.StreamConfig, bool)
	CurrentStreamRevision(uid string) uint64
	RemoveStream(uid string) bool
}

type streamFactory interface {
	RemoveCompletely(uid string) bool
	IsRunnerActive(uid string) bool
}

var configManagerProvider = func() configManager {
	if apihelper.GlobalConfigManager == nil {
		return nil
	}
	return apihelper.GlobalConfigManager
}

var streamFactoryProvider = func() streamFactory {
	if stream.GlobalFactory == nil {
		return nil
	}
	return stream.GlobalFactory
}

func currentConfigManager() configManager {
	return configManagerProvider()
}

func currentStreamFactory() streamFactory {
	return streamFactoryProvider()
}

func requireConfigManager(w http.ResponseWriter) (configManager, bool) {
	cm := currentConfigManager()
	if cm == nil {
		writeJSON(w, http.StatusInternalServerError, apiResponse{
			Status: "error",
			Error:  "config manager not initialized",
		})
		return nil, false
	}
	return cm, true
}

func setConfigManagerProviderForTest(provider func() configManager) func() {
	prev := configManagerProvider
	configManagerProvider = provider
	return func() { configManagerProvider = prev }
}

func setStreamFactoryProviderForTest(provider func() streamFactory) func() {
	prev := streamFactoryProvider
	streamFactoryProvider = provider
	return func() { streamFactoryProvider = prev }
}
