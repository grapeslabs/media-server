package apihelper

import (
	"videostream/internal/logging"

	"videostream/internal/config"
	"videostream/internal/stream"
)

// tells the global factory to start or replace a stream.
func StartStream(sc config.StreamConfig) {
	if stream.GlobalFactory == nil {
		logging.Warn("GlobalFactory not ready")
		return
	}
	if err := stream.GlobalFactory.StartOrReplace(&sc); err != nil {
		logging.Errorf("failed to start stream %s: %v", sc.StreamUID, err)
	}
}

// tells the global factory to stop and remove a stream.
func StopStream(uid string) {
	if stream.GlobalFactory == nil {
		return
	}
	stream.GlobalFactory.RemoveCompletely(uid)
}
