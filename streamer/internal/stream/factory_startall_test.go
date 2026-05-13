package stream

import (
	"testing"

	"videostream/internal/config"
)

func TestSnapshotStartAllStreamsIsIndependentFromConfigMutation(t *testing.T) {
	cfg := &config.Config{
		Streams: []config.StreamConfig{
			{StreamUID: "10094"},
			{StreamUID: "10095"},
		},
	}

	snapshot := snapshotStartAllStreams(cfg)
	cfg.Streams = cfg.Streams[:1]
	cfg.Streams[0].StreamUID = "changed"

	if len(snapshot) != 2 {
		t.Fatalf("snapshot len = %d, want 2", len(snapshot))
	}
	if snapshot[0].StreamUID != "10094" || snapshot[1].StreamUID != "10095" {
		t.Fatalf("snapshot changed after config mutation: %#v", snapshot)
	}
}
