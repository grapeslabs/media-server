package packet

import (
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func handleWritePacketSegmentLifecycleAndWrite(
	pkt *astiav.Packet,
	s *StreamState,
	r Runtime,
	segState *hlswriter.SegmentState,
	sc *config.StreamConfig,
	streams map[int]*StreamState,
	isVideo bool,
	hasVideo bool,
	isKey bool,
	pts float64,
	units int64,
	segStart float64,
) error {
	applyStaticOverrides(segState, streams, sc)
	applyTranscodeOverride(segState, s)

	if segState.Ctx == nil {
		if hasSegmentStartPTS(segState) && segState.StartPTS == segStart {
			segState.LastPTS = pts
			if segState.LastPtsUnits == nil {
				segState.LastPtsUnits = make(map[int]int64)
			}
			segState.LastPtsUnits[s.InputStream.Index()] = units
			return nil
		}

		inStreams := buildSegmentInputStreams(segState, streams, sc)
		if len(inStreams) == 0 {
			return nil
		}
		if !transitionStartCandidateConsistent(segState, streams, sc) {
			return nil
		}

		segState.VideoTimeShiftSec = 0
		segState.WaitingForAudioSync = false
		segState.WaitingAudioSince = time.Time{}
		segState.WaitingForKeyframe = false
		segState.WaitingKeyframeSince = time.Time{}
		segState.PendingKeyPTS = 0

		err := hlswriter.StartNewSegment(segStart, inStreams, sc, segState)
		if err != nil {
			segState.StartPTS = segStart
			segState.HasStartPTS = true
			osRemoveSafe(segState.TmpPath)
			reportStartSegmentFailure(r, segState, sc, segStart, "initial", err)
			return nil
		}
		clearStartSegmentFailure(segState)

		segState.FirstPTS = segState.StartPTS
		segState.LastPTS = segState.StartPTS
		segState.VideoConfigWaitSince = time.Time{}
		segState.StartupWaitSince = time.Time{}
		segState.LastStartupWarn = time.Time{}
		segState.MuxWriteErrStreak = 0
		segState.LastMuxWriteErrLog = time.Time{}
	}

	if hasVideo && isVideo && pts+1e-3 < segState.StartPTS {
		return nil
	}

	segState.LastPTS = pts
	if segState.LastPtsUnits == nil {
		segState.LastPtsUnits = make(map[int]int64)
	}
	segState.LastPtsUnits[s.InputStream.Index()] = units

	if !segState.RotationReq && sc != nil && isVideo && pts-segState.StartPTS >= float64(sc.SegmentDuration) {
		segState.RotationReq = true
	}
	if segState.RotationReq {
		if isVideo && !isKey {
			maybeReconnectOnKeyframeTimeout(r, segState, sc)
			writePacketToMuxer(pkt, s, segState, sc, isVideo)
			if segState.PendingAudio != nil {
				flushPendingAudio(segState, streams, sc)
			}
			return nil
		}
		if hasVideo && !isVideo {
			writePacketToMuxer(pkt, s, segState, sc, isVideo)
			return nil
		}
	}

	if segState.RotationReq && isVideo && isKey {
		newStart := segmentStartForPacket(pts, sc, hasVideo, isVideo, isKey)

		if newStart > segState.StartPTS {
			hlswriter.CloseCurrentSegment(segState, sc, newStart)

			inStreams := buildSegmentInputStreams(segState, streams, sc)
			if len(inStreams) == 0 {
				segState.RotationReq = false
				return nil
			}
			if !transitionStartCandidateConsistent(segState, streams, sc) {
				segState.RotationReq = false
				return nil
			}

			segState.VideoTimeShiftSec = 0
			segState.WaitingForAudioSync = false
			segState.WaitingAudioSince = time.Time{}
			segState.WaitingForKeyframe = false
			segState.WaitingKeyframeSince = time.Time{}
			segState.PendingKeyPTS = 0

			resetAudioTimelineStatePreservingGlobalFloor(segState, streams)
			if err := hlswriter.StartNewSegment(newStart, inStreams, sc, segState); err != nil {
				segState.StartPTS = newStart
				segState.HasStartPTS = true
				segState.RotationReq = false
				osRemoveSafe(segState.TmpPath)
				reportStartSegmentFailure(r, segState, sc, newStart, "rotation", err)
				return nil
			}
			clearStartSegmentFailure(segState)
			segState.FirstPTS = segState.StartPTS
			segState.LastPTS = segState.StartPTS
			segState.VideoConfigWaitSince = time.Time{}
			segState.StartupWaitSince = time.Time{}
			segState.LastStartupWarn = time.Time{}
			segState.MuxWriteErrStreak = 0
			segState.LastMuxWriteErrLog = time.Time{}
			segState.RotationReq = false
		}
	}

	writePacketToMuxer(pkt, s, segState, sc, isVideo)
	if isVideo && segState.PendingAudio != nil {
		flushPendingAudio(segState, streams, sc)
	}
	return nil
}
