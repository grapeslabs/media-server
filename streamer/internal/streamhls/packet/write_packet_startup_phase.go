package packet

import (
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"

	"github.com/asticode/go-astiav"
)

func handleWritePacketStartupPhase(
	pkt *astiav.Packet,
	s *StreamState,
	r Runtime,
	segState *hlswriter.SegmentState,
	sc *config.StreamConfig,
	streams map[int]*StreamState,
	isVideo bool,
	hasVideo bool,
	hasAudio bool,
	isCorrupt bool,
	now time.Time,
) (handled bool, updatedHasAudio bool, forceStartup bool, startupWaited time.Duration) {
	forceStartup = false
	startupWaited = time.Duration(0)
	if !isVideo && hasVideo && isAudioSyncSuppressed(segState, now) {
		if segState.Ctx == nil {
			return true, hasAudio, forceStartup, startupWaited
		}
		segState.AudioSyncSuppressedUntil = time.Time{}
		hasAudio = hasMuxableAudioInStreams(segState, streams)
		ApplyHLSDiscontinuityLocked(segState, sc, true, "audio resumed after temporary sync suppression")
		bufferPendingAudio(segState, s, pkt)
		return true, hasAudio, forceStartup, startupWaited
	}
	if !isVideo && !isCorrupt && !isMuxableAudioPacket(segState, s, pkt) {
		if hasVideo && (segState.WaitingForAudioSync || segState.WaitingForKeyframe || segState.Ctx == nil) {
			bufferPendingAudio(segState, s, pkt)
			return true, hasAudio, forceStartup, startupWaited
		}
		return false, hasAudio, forceStartup, startupWaited
	}
	if !isVideo && !isCorrupt {
		markAudioPacketSeen(segState, s.InputStream.Index(), now)
	}

	if segState.Ctx == nil {
		if segState.StartupWaitSince.IsZero() {
			segState.StartupWaitSince = now
		}
	} else {
		segState.StartupWaitSince = time.Time{}
		segState.LastStartupWarn = time.Time{}
	}

	if segState.Ctx == nil {
		forceStartup, startupWaited = startupForceAllowed(segState, s, sc, now)
	}

	if isVideo && segState.WaitingForAudioSync {
		if isCorruptPacket(pkt) {
			return true, hasAudio, forceStartup, startupWaited
		}
		bufferPendingVideo(segState, s, pkt)
		if tryStartSegmentWithAudioSync(r, segState, streams, sc) {
			return true, hasAudio, forceStartup, startupWaited
		}
		forceStartup, startupWaited = startupForceAllowed(segState, s, sc, now)
		if !forceStartup {
			maybeLogStartupBlocked(segState, sc, now, "waiting for audio sync", startupWaited, false, hasAudio)
			return true, hasAudio, forceStartup, startupWaited
		}
		dropLatestPendingVideo(segState, s.InputStream.Index())
		segState.WaitingForAudioSync = false
		segState.WaitingAudioSince = time.Time{}
		segState.PendingKeyPTS = 0
		segState.AudioSyncSuppressedUntil = now.Add(audioSyncSuppressionDuration(sc))
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf("HLS startup fallback (uid:%s): forcing start without audio sync after %.1fs",
			uid, startupWaited.Seconds())
	}

	if !isVideo && hasVideo {
		if segState.WaitingForAudioSync {
			bufferPendingAudio(segState, s, pkt)
			if !tryStartSegmentWithAudioSync(r, segState, streams, sc) {
				maybeLogStartupBlocked(segState, sc, now, "waiting for audio while syncing", startupWaited, false, hasAudio)
			}
			return true, hasAudio, forceStartup, startupWaited
		}
		if segState.WaitingForKeyframe || segState.Ctx == nil ||
			segState.LastVideoSec <= 0 || (hasSegmentStartPTS(segState) && segState.LastVideoSec < segState.StartPTS-1e-3) {
			bufferPendingAudio(segState, s, pkt)
			if !forceStartup {
				maybeReconnectOnKeyframeTimeout(r, segState, sc)
			}
			return true, hasAudio, forceStartup, startupWaited
		}
	}

	return false, hasAudio, forceStartup, startupWaited
}
