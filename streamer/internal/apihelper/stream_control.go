package apihelper

import (
	"videostream/internal/logging"

	"videostream/internal/config"
	"videostream/internal/stream"
)

var startStreamExecutor = func(sc config.StreamConfig) error {
	if stream.GlobalFactory == nil {
		logging.Warn("GlobalFactory not ready")
		return nil
	}
	return stream.GlobalFactory.StartOrReplace(&sc)
}

type streamSnapshotSource interface {
	FindStreamByUID(uid string) (config.StreamConfig, bool)
	CurrentStreamRevision(uid string) uint64
}

func isCurrentStreamSnapshot(source streamSnapshotSource, sc config.StreamConfig, expectedRevision uint64) (bool, string) {
	if sc.StreamUID == "" || source == nil {
		return true, ""
	}
	current, found := source.FindStreamByUID(sc.StreamUID)
	if !found {
		return false, "stream missing in current config"
	}
	if current != sc {
		return false, "stream config snapshot changed"
	}
	if source.CurrentStreamRevision(sc.StreamUID) != expectedRevision {
		return false, "stream revision changed"
	}
	return true, ""
}

func StartStreamWithSnapshot(source streamSnapshotSource, sc config.StreamConfig, expectedRevision uint64) {
	ok, reason := isCurrentStreamSnapshot(source, sc, expectedRevision)
	if !ok {
		logging.Infof("skip async start uid=%s: %s", sc.StreamUID, reason)
		return
	}
	StartStream(sc)
}

// tells the global factory to start or replace a stream.
func StartStream(sc config.StreamConfig) {
	if err := startStreamExecutor(sc); err != nil {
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
