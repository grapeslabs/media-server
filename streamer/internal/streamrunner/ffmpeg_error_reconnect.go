package streamrunner

import (
	"strings"
	"sync"
	"time"
)

const (
	ffmpegBadCseqReconnectAfter = 60 * time.Second
	ffmpegBadCseqStaleReset     = 10 * time.Second
	ffmpegBadCseqCooldown       = 30 * time.Second
)

type ffmpegErrorWindow struct {
	first       time.Time
	last        time.Time
	lastTrigger time.Time
}

var (
	ffmpegBadCseqMu    sync.Mutex
	ffmpegBadCseqByUID = map[string]*ffmpegErrorWindow{}
)

func clearFFmpegBadCseqByUID(streamUID string) {
	uid := strings.TrimSpace(streamUID)
	if uid == "" {
		return
	}
	ffmpegBadCseqMu.Lock()
	delete(ffmpegBadCseqByUID, uid)
	ffmpegBadCseqMu.Unlock()
}

func isFFmpegBadCseq(msg string) bool {
	m := strings.ToLower(strings.TrimSpace(msg))
	if m == "" {
		return false
	}
	return strings.Contains(m, "rtp") && strings.Contains(m, "bad cseq")
}

func noteFFmpegBadCseq(r *StreamRunner, now time.Time) {
	if r == nil {
		return
	}
	uid := ""
	if r.SC != nil {
		uid = r.SC.StreamUID
	}
	if strings.TrimSpace(uid) == "" {
		return
	}

	ffmpegBadCseqMu.Lock()
	state := ffmpegBadCseqByUID[uid]
	if state == nil {
		state = &ffmpegErrorWindow{}
		ffmpegBadCseqByUID[uid] = state
	}
	if state.last.IsZero() || now.Sub(state.last) > ffmpegBadCseqStaleReset {
		state.first = now
	}
	state.last = now

	if !state.lastTrigger.IsZero() && now.Sub(state.lastTrigger) < ffmpegBadCseqCooldown {
		ffmpegBadCseqMu.Unlock()
		return
	}

	trigger := !state.first.IsZero() && now.Sub(state.first) >= ffmpegBadCseqReconnectAfter
	if trigger {
		state.lastTrigger = now
		state.first = now
	}
	ffmpegBadCseqMu.Unlock()

	if trigger && !r.ReconnectRequested() {
		r.RequestInputReconnectHard("ffmpeg RTP bad cseq for 60s")
	}
}
