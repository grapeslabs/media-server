package packet

import (
	"math"
	"time"

	"videostream/internal/config"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"

	"github.com/asticode/go-astiav"
)

const (
	timeline_recovery_hold_packets = 75
	timeline_recovery_hold_min     = 5 * time.Second
)

func applyWritePacketAVSyncPolicy(
	pkt *astiav.Packet,
	s *StreamState,
	segState *hlswriter.SegmentState,
	sc *config.StreamConfig,
	isVideo bool,
	hasVideo bool,
	isCorrupt bool,
	num int64,
	den int64,
	now time.Time,
	needDiscontinuity bool,
) (units int64, pts float64, timingDiscontinuity bool, updatedNeedDiscontinuity bool) {
	updatedNeedDiscontinuity = needDiscontinuity

	expectedDelta := expectedDeltaForPacket(pkt, s, num, den)
	tl := getTimelineState(segState, s.InputStream.Index())
	origPts := pkt.Pts()
	origDts := pkt.Dts()
	if isVideo && segState != nil && segState.VideoTimeShiftSec != 0 {
		shiftUnits := int64(math.Round(segState.VideoTimeShiftSec * float64(den) / float64(num)))
		if origPts >= 0 {
			origPts += shiftUnits
		}
		if origDts >= 0 {
			origDts += shiftUnits
		}
	}
	validSourceTimestamp := false
	if isVideo {
		validSourceTimestamp = videoBaseTimestamp(origPts, origDts) >= 0
	} else {
		validSourceTimestamp = origPts >= 0 || origDts >= 0
	}
	useWallClockVideoTS := isVideo && segState != nil && segState.PreferWallclockVideoTS && !validSourceTimestamp
	if useWallClockVideoTS {
		origPts = -1
		origDts = -1
	}

	base := origPts
	if isVideo {
		if useWallClockVideoTS {
			base = synthesizeVideoBaseFromWall(segState, sc, s.InputStream.Index(), num, den, now, expectedDelta)
		} else {
			base = videoBaseTimestamp(origPts, origDts)
			if base < 0 {
				base = synthesizeVideoBaseFromWall(segState, sc, s.InputStream.Index(), num, den, now, expectedDelta)
			} else {
				clearNoTSVideoState(segState, s.InputStream.Index())
			}
		}
	} else if base < 0 {
		base = origDts
	}

	origBase := base
	step := expectedDelta
	if step <= 0 && tl != nil {
		step = tl.LastOutDelta
	}
	if step <= 0 {
		step = 1
	}

	offsetLimit := timingGapLimit(num, den, expectedDelta, !isVideo)
	offsetReady := false
	offset := int64(0)
	useRawTimestampForDiscontinuity := false
	if tl != nil && tl.Init && origBase >= 0 {
		offset = origBase - tl.LastInPts
		offsetReady = true
	}

	if tl != nil && tl.DiscActive {
		if tl.DiscActivatedAt.IsZero() {
			tl.DiscActivatedAt = now
		}
		if offsetReady {
			if offset <= offsetLimit && offset >= -offsetLimit {
				tl.DiscClearCount++
				tl.DiscStablePackets++
				holdPackets := timeline_recovery_hold_packets
				if discClearThreshold > holdPackets {
					holdPackets = discClearThreshold
				}
				elapsed := now.Sub(tl.DiscActivatedAt)
				if elapsed < 0 {
					elapsed = 0
				}
				if tl.DiscStablePackets >= holdPackets && elapsed >= timeline_recovery_hold_min {
					tl.DiscActive = false
					tl.DiscClearCount = 0
					tl.DiscStablePackets = 0
					uid := ""
					if sc != nil {
						uid = sc.StreamUID
					}
					logging.Infof("HLS timing recovered (uid:%s idx:%d media:%v)", uid, s.InputStream.Index(), s.CachedMediaType)
				}
			} else {
				tl.DiscClearCount = 0
				tl.DiscStablePackets = 0
			}
		}
		if tl.Init && !validSourceTimestamp {
			base = tl.LastInPts + step
		}
	} else if gap, inDelta, limit := detectTimingDiscontinuity(tl, base, expectedDelta, num, den, !isVideo); gap {
		timingDiscontinuity = true
		if tl != nil {
			tl.DiscActive = true
			tl.DiscClearCount = 0
			tl.DiscActivatedAt = now
			tl.DiscStablePackets = 0
		}
		if tl != nil && tl.Init && !validSourceTimestamp {
			base = tl.LastInPts + step
		}
		deltaSec := float64(inDelta) * float64(num) / float64(den)
		limitSec := float64(limit) * float64(num) / float64(den)
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Warnf("HLS timing discontinuity detected (uid:%s idx:%d media:%v delta=%.3fs limit=%.3fs)",
			uid, s.InputStream.Index(), s.CachedMediaType, deltaSec, limitSec)
		absDelta := inDelta
		if absDelta < 0 {
			absDelta = -absDelta
		}
		majorLimit := limit * 8
		if majorLimit <= 0 {
			majorLimit = limit
		}
		if (validSourceTimestamp || absDelta > majorLimit) && (isVideo || !hasVideo) {
			updatedNeedDiscontinuity = true
		}
	}
	if !isVideo && segState.SegmentTransitionAudioSwitch && timingDiscontinuity {
		segState.SegmentAudioTimingDiscontinuity = true
	}

	if useRawTimestampForDiscontinuity {
		units = base
		videoPtsUnits := units
		if isVideo {
			dts := units
			ptsUnits := dts
			if origPts >= 0 && origDts >= 0 {
				delta := origPts - origDts
				if expectedDelta > 0 {
					if delta < -expectedDelta*4 || delta > expectedDelta*4 {
						delta = 0
					}
				}
				ptsUnits = dts + delta
			}
			videoPtsUnits = ptsUnits
			pkt.SetDts(dts)
			pkt.SetPts(ptsUnits)
			if segState != nil && segState.AVSyncReady {
				segState.AVSyncOffsetSec = 0
				segState.AVSyncReady = false
			}
		} else {
			pkt.SetPts(units)
			pkt.SetDts(units)
		}
		pts = float64(units) * float64(num) / float64(den)
		if isVideo {
			pts = float64(videoPtsUnits) * float64(num) / float64(den)
		}
		return units, pts, timingDiscontinuity, updatedNeedDiscontinuity
	}

	units = normalizeTimeline(base, tl, num, den, expectedDelta, !isVideo)
	videoPtsUnits := units
	oldUnits := units
	prevOut := int64(0)
	if tl != nil && tl.LastOutDelta > 0 {
		prevOut = oldUnits - tl.LastOutDelta
	}

	if !isVideo && segState != nil && !isCorrupt {
		units = applyAudioAVSync(units, oldUnits, prevOut, tl, segState, num, den, expectedDelta)
	}

	if isVideo {
		dts := units
		ptsUnits := dts
		if !useWallClockVideoTS && origPts >= 0 && origDts >= 0 {
			delta := origPts - origDts
			if expectedDelta > 0 {
				if delta < -expectedDelta*4 || delta > expectedDelta*4 {
					delta = 0
				}
			}
			ptsUnits = dts + delta
		}
		videoPtsUnits = ptsUnits
		pkt.SetDts(dts)
		pkt.SetPts(ptsUnits)
		if segState != nil && segState.AVSyncReady {
			segState.AVSyncOffsetSec = 0
			segState.AVSyncReady = false
		}
	} else {
		pkt.SetPts(units)
		pkt.SetDts(units)
	}

	pts = float64(units) * float64(num) / float64(den)
	if isVideo {
		pts = float64(videoPtsUnits) * float64(num) / float64(den)
	}
	return units, pts, timingDiscontinuity, updatedNeedDiscontinuity
}
