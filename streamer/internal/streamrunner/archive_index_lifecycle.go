package streamrunner

import (
	"videostream/internal/archiveindex"
	"videostream/internal/logging"
)

func (r *StreamRunner) CloseArchiveResources() {
	if r == nil || r.SC == nil {
		return
	}
	if !r.SC.EnableHLS || r.SC.OutputDir == "" {
		return
	}
	if err := archiveindex.Release(r.SC.OutputDir); err != nil {
		logging.Warnf("archive.index.release_err uid=%s err=%v", r.SC.StreamUID, err)
	}
	r.ArchiveIndex = nil
	r.HLSWriteMu.Lock()
	if r.SegState != nil {
		r.SegState.ArchiveIndex = nil
	}
	r.HLSWriteMu.Unlock()
}
