package streamrunner

import (
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/asticode/go-astiav"
)

const (
	inputPacerLargeJumpReset  = 8.0
	inputPacerLagReset        = 5 * time.Second
	inputPacerMaxSingleDelay  = 2 * time.Second
	inputPacerPreferVideoOver = true
)

// inputPacer keeps ingest close to wall-clock speed for non-realtime sources.
// It is intentionally lightweight and reset-safe for reconnect/discontinuity flows.
type inputPacer struct {
	enabled bool

	clockStreamIndex int
	clockMediaType   astiav.MediaType
	initialized      bool

	anchorWall  time.Time
	anchorMedia float64
	lastMedia   float64
}

func newInputPacer(inputURL string) inputPacer {
	return inputPacer{
		enabled:          shouldPaceInput(inputURL),
		clockStreamIndex: -1,
	}
}

func shouldPaceInput(inputURL string) bool {
	u, err := url.Parse(strings.TrimSpace(inputURL))
	if err != nil {
		// If URL is malformed or opaque, prefer safe behavior and pace.
		return true
	}
	switch strings.ToLower(strings.TrimSpace(u.Scheme)) {
	case "rtsp", "rtsps":
		return false
	default:
		return true
	}
}

func (p *inputPacer) reset() {
	p.clockStreamIndex = -1
	p.clockMediaType = astiav.MediaTypeUnknown
	p.initialized = false
	p.anchorWall = time.Time{}
	p.anchorMedia = 0
	p.lastMedia = 0
}

func (p *inputPacer) delayForPacket(pkt *astiav.Packet, s *StreamState, now time.Time) time.Duration {
	if !p.enabled || pkt == nil || s == nil {
		return 0
	}
	if s.InputStream == nil {
		return 0
	}

	tb := s.CachedTimeBase
	num := tb.Num()
	den := tb.Den()
	if num <= 0 || den <= 0 {
		tbIn := s.InputStream.TimeBase()
		num = tbIn.Num()
		den = tbIn.Den()
		if num <= 0 || den <= 0 {
			return 0
		}
	}

	ts := pkt.Dts()
	if ts < 0 {
		ts = pkt.Pts()
	}
	if ts < 0 {
		return 0
	}

	mediaSec := float64(ts) * float64(num) / float64(den)
	if math.IsNaN(mediaSec) || math.IsInf(mediaSec, 0) {
		return 0
	}

	return p.delayForMediaTime(s.InputStream.Index(), s.CachedMediaType, mediaSec, now)
}

func (p *inputPacer) delayForMediaTime(streamIdx int, mediaType astiav.MediaType, mediaSec float64, now time.Time) time.Duration {
	if !p.enabled {
		return 0
	}
	if mediaType != astiav.MediaTypeVideo && mediaType != astiav.MediaTypeAudio {
		return 0
	}
	if math.IsNaN(mediaSec) || math.IsInf(mediaSec, 0) {
		return 0
	}

	if !p.initialized || p.clockStreamIndex < 0 {
		p.bindClock(streamIdx, mediaType, mediaSec, now)
		return 0
	}

	if p.clockStreamIndex != streamIdx {
		if inputPacerPreferVideoOver &&
			p.clockMediaType == astiav.MediaTypeAudio &&
			mediaType == astiav.MediaTypeVideo {
			p.bindClock(streamIdx, mediaType, mediaSec, now)
		}
		return 0
	}

	jump := mediaSec - p.lastMedia
	if jump > inputPacerLargeJumpReset || jump < -inputPacerLargeJumpReset {
		p.reanchor(mediaSec, now)
		return 0
	}

	targetWall := p.anchorWall.Add(time.Duration((mediaSec - p.anchorMedia) * float64(time.Second)))
	lag := now.Sub(targetWall)
	if lag > inputPacerLagReset {
		p.reanchor(mediaSec, now)
		return 0
	}

	delay := targetWall.Sub(now)
	p.lastMedia = mediaSec

	if delay <= 0 {
		return 0
	}
	if delay > inputPacerMaxSingleDelay {
		return inputPacerMaxSingleDelay
	}
	return delay
}

func (p *inputPacer) bindClock(streamIdx int, mediaType astiav.MediaType, mediaSec float64, now time.Time) {
	p.clockStreamIndex = streamIdx
	p.clockMediaType = mediaType
	p.reanchor(mediaSec, now)
}

func (p *inputPacer) reanchor(mediaSec float64, now time.Time) {
	p.initialized = true
	p.anchorWall = now
	p.anchorMedia = mediaSec
	p.lastMedia = mediaSec
}
