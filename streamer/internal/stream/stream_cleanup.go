package stream

import (
	"time"

	"videostream/internal/config"
	"videostream/internal/hls"
	"videostream/internal/logging"
)

// Close releases all CGO and internal resources for a StreamState.
func (s *StreamState) Close() {
	if s == nil {
		return
	}

	if s.BSFCtx != nil {
		s.BSFCtx.Free()
		s.BSFCtx = nil
	}
	if s.BSFPkt != nil {
		s.BSFPkt.Unref()
		s.BSFPkt.Free()
		s.BSFPkt = nil
	}

	// RTPEncoders are usually Go structs, but if they strictly implement Free/Close:
	if s.RTPEncoder != nil {
		switch e := s.RTPEncoder.(type) {
		case interface{ Close() error }:
			_ = e.Close()
		case interface{ Free() }:
			e.Free()
		}
		s.RTPEncoder = nil
	}
	if s.TranscodeRTPEncoder != nil {
		switch e := s.TranscodeRTPEncoder.(type) {
		case interface{ Close() error }:
			_ = e.Close()
		case interface{ Free() }:
			e.Free()
		}
		s.TranscodeRTPEncoder = nil
	}

	// Release TranscodeExtraData reference to help GC
	s.TranscodeExtraData = nil
	s.InputStream = nil
}

func closeOrAbortSegment(seg *hls.SegmentState, sc *config.StreamConfig) {
	if seg == nil {
		return
	}
	if seg.Ctx != nil && seg.BytesWritten > 0 && sc != nil {
		hls.CloseCurrentSegment(seg, sc, 0)
		return
	}
	hls.AbortCurrentSegment(seg)
}

// CleanupStreamRunnerResources handles the full teardown of a StreamRunner.
func (r *StreamRunner) CleanupStreamRunnerResources() {
	logging.Debugf("CleanupStreamRunnerResources START (uid:%s)", r.SC.StreamUID)

	drained := 0
	for {
		select {
		case pg := <-r.HLSChan:
			if pg.Pkt != nil {
				pg.Pkt.Unref()
				pg.Pkt.Free()
				drained++
			}
		default:
			goto afterDrain
		}
	}
afterDrain:
	if drained > 0 {
		logging.Debugf("CleanupStreamRunnerResources: drained %d packets from HLSChan (uid:%s)", drained, r.SC.StreamUID)
	}

	if r.SegState != nil {
		r.HLSWriteMu.Lock()
		closeOrAbortSegment(r.SegState, r.SC)
		r.SegState.StreamMap = nil
		r.SegState.OutStreamMedia = nil
		r.SegState.LastPtsUnits = nil
		r.SegState.LastMuxerDts = nil
		r.SegState.LastMuxerPts = nil
		r.SegState.LastParamHash = nil
		hls.MarkTimelineDiscontinuity(r.SegState)
		r.SegState.LastVideoSec = 0
		r.SegState.LastAudioSec = 0
		r.SegState.AVSyncOffsetSec = 0
		r.SegState.AVSyncReady = false
		r.SegState.WaitingForAudioSync = false
		r.SegState.WaitingAudioSince = time.Time{}
		r.SegState.WaitingForKeyframe = false
		r.SegState.WaitingKeyframeSince = time.Time{}
		r.SegState.PendingKeyPTS = 0
		r.SegState.VideoTimeShiftSec = 0
		r.SegState.VideoConfigWaitSince = time.Time{}
		r.SegState.StartupWaitSince = time.Time{}
		r.SegState.LastStartupWarn = time.Time{}
		r.SegState.SegmentVideoPkts = 0
		r.SegState.SegmentAudioPkts = 0
		r.SegState.SegmentFirstVideo = 0
		r.SegState.SegmentLastVideo = 0
		r.SegState.SegmentFirstAudio = 0
		r.SegState.SegmentLastAudio = 0
		r.SegState.PendingAudioSwitchTransition = false
		r.SegState.PendingAudioSwitchRollback = false
		r.SegState.SegmentTransitionAudioSwitch = false
		r.SegState.SegmentTransitionRollback = false
		r.SegState.SegmentEndedByAudioSwitch = false
		r.SegState.SegmentAudioTimingDiscontinuity = false
		r.SegState.SegmentAudioValidPackets = nil
		r.SegState.SegmentAudioInvalidPackets = nil
		r.SegState.InvalidAVDropStreak = 0
		r.SegState.LastInvalidAVDrop = time.Time{}
		r.SegState.CorruptInputStreak = 0
		r.SegState.LastCorruptInputAt = time.Time{}
		r.SegState.LastCorruptInputLog = time.Time{}
		r.SegState.LastCorruptInputMedia = 0
		r.SegState.LastCorruptInputStream = 0
		r.SegState.NeedInputReconnect = false
		r.SegState.NeedInputReconnectInfo = ""
		r.SegState.MuxWriteErrStreak = 0
		r.SegState.LastMuxWriteErrLog = time.Time{}
		if r.SegState.PendingAudio != nil {
			for _, list := range r.SegState.PendingAudio {
				for _, p := range list {
					if p != nil {
						p.Unref()
						p.Free()
					}
				}
			}
		}
		r.SegState.PendingAudio = nil
		r.SegState.PendingAudioTB = nil
		if r.SegState.PendingVideo != nil {
			for _, list := range r.SegState.PendingVideo {
				for _, p := range list {
					if p != nil {
						p.Unref()
						p.Free()
					}
				}
			}
		}
		r.SegState.PendingVideo = nil
		r.SegState.PendingVideoTB = nil
		r.SegState.PendingVideoAt = nil
		r.SegState.PendingVideoSignature = nil
		r.SegState.AudioPacketSeenAt = nil
		r.SegState.NoTSVideoLastWall = nil
		r.SegState.NoTSVideoLastBase = nil
		r.SegState.NoTSVideoLastLog = nil
		r.SegState.AudioTransitionBaseAudioSignature = ""
		r.SegState.AudioTransitionBaseVideoSignature = ""
		r.SegState.AudioTransitionTargetAudioSignature = ""
		r.SegState.AudioTransitionTargetVideoSignature = ""
		r.HLSWriteMu.Unlock()
	}

	for _, h := range r.Handlers {
		h.Flush(r)
	}

	if r.IFC != nil {
		r.IFC.CloseInput()
		r.IFC.Free()
		r.IFC = nil
	}

	if r.GStream != nil && r.Handler != nil && r.SC.MountPath != "" {
		r.Handler.RemoveStream(r.SC.MountPath)
		r.GStream.Close()
		r.GStream = nil
	}
	if r.GStreamTranscode != nil && r.Handler != nil && r.SC.TranscodeMountPath != "" {
		r.Handler.RemoveStream(r.SC.TranscodeMountPath)
		r.GStreamTranscode.Close()
		r.GStreamTranscode = nil
	}

	r.StreamsMu.Lock()
	streamCount := len(r.Streams)
	for _, s := range r.Streams {
		s.Close()
	}
	r.Streams = nil
	r.Generation.Add(1)
	r.StreamsMu.Unlock()

	logging.Debugf("CleanupStreamRunnerResources COMPLETE: freed %d streams (uid:%s)", streamCount, r.SC.StreamUID)
}
