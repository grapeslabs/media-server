package packet

import (
	"fmt"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func handleWritePacketDiscontinuityTransitionPolicy(
	pkt *astiav.Packet,
	s *StreamState,
	segState *hlswriter.SegmentState,
	sc *config.StreamConfig,
	hasVideo bool,
	hasAudio bool,
	isVideo bool,
	isKey bool,
	needDiscontinuity bool,
	audioCodecChange bool,
	audioCodecFrom astiav.CodecID,
	audioCodecTo astiav.CodecID,
	timingDiscontinuity bool,
	pts float64,
	now time.Time,
) bool {
	if !needDiscontinuity || segState == nil {
		return false
	}

	reason := "timing discontinuity"
	if audioCodecChange {
		reason = fmt.Sprintf("audio codec changed idx:%d", s.InputStream.Index())
		fromCodec := audioCodecFrom
		toCodec := audioCodecTo
		if fromCodec == 0 && segState.StreamMap != nil {
			if out, ok := segState.StreamMap[s.InputStream.Index()]; ok && out != nil && out.CodecParameters() != nil {
				fromCodec = out.CodecParameters().CodecID()
			}
		}
		if toCodec == 0 {
			toCodec = s.EffectiveCodecID()
		}
		markAudioCodecSwitchTransition(segState, s.InputStream.Index(), fromCodec, toCodec, now)
		if segState.Ctx != nil {
			segState.SegmentEndedByAudioSwitch = true
			if timingDiscontinuity {
				segState.SegmentAudioTimingDiscontinuity = true
			}
		}
	} else if timingDiscontinuity && s.InputStream != nil {
		media := "audio"
		if isVideo {
			media = "video"
		}
		reason = fmt.Sprintf("%s timing discontinuity idx:%d", media, s.InputStream.Index())
	} else if isVideo && s.InputStream != nil && segState.StreamMap != nil {
		reason = fmt.Sprintf("video format changed idx:%d", s.InputStream.Index())
	}

	ApplyHLSDiscontinuityLocked(segState, sc, hasVideo, reason)
	if audioCodecChange {
		idx := s.InputStream.Index()
		if segState.ExtraDataOverride != nil {
			delete(segState.ExtraDataOverride, idx)
		}
		if segState.AudioSampleRateOverride != nil {
			delete(segState.AudioSampleRateOverride, idx)
		}
		if segState.AudioChannelLayoutOverride != nil {
			delete(segState.AudioChannelLayoutOverride, idx)
		}
	}

	// Preserve the boundary packet for the next segment after discontinuity.
	// Preserve only clean boundary packets. Non-key video packets at
	// discontinuity commonly poison the next segment start.
	if isVideo {
		if isVideoBoundaryStartPacket(pkt, s) {
			bufferPendingVideo(segState, s, pkt)
			if hasAudio && isKey {
				segState.PendingKeyPTS = pts
				segState.WaitingForAudioSync = true
				segState.WaitingAudioSince = time.Now()
				segState.VideoTimeShiftSec = 0
				segState.WaitingForKeyframe = false
				segState.WaitingKeyframeSince = time.Time{}
			}
		} else if hasVideo {
			segState.WaitingForKeyframe = true
			if segState.WaitingKeyframeSince.IsZero() {
				segState.WaitingKeyframeSince = time.Now()
			}
		}
	} else {
		if isMuxableAudioPacket(segState, s, pkt) {
			bufferPendingAudio(segState, s, pkt)
		}
	}
	return true
}
