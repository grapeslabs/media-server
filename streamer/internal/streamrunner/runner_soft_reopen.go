package streamrunner

import (
	"net/url"
	"strings"
	"time"

	"videostream/internal/logging"
)

const softInputReopenRetryDelay = time.Second

func shouldSoftReopenHTTPReadError(inputURL string, rtspEnabled bool, err error) bool {
	if err == nil || rtspEnabled {
		return false
	}
	u, parseErr := url.Parse(strings.TrimSpace(inputURL))
	if parseErr != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	reason := strings.ToLower(err.Error())
	return strings.Contains(reason, "end of file") || strings.Contains(reason, "eof")
}

func (r *StreamRunner) cleanupInputOnlyForSoftReopen() {
	if r == nil {
		return
	}
	logging.Debugf("soft input reopen cleanup START (uid:%s)", r.SC.StreamUID)

	r.StreamsMu.Lock()
	streamCount := len(r.Streams)
	oldStreams := r.Streams
	r.Streams = nil
	r.Generation.Add(1)
	r.StreamsMu.Unlock()

	r.HLSWriteMu.Lock()
	if r.IFC != nil {
		closeFFmpegInput(r.IFC)
		r.IFC = nil
	}
	for _, s := range oldStreams {
		s.Close()
	}
	r.HLSWriteMu.Unlock()

	cleanupFFmpegRuntimeForUID(r.SC.StreamUID, r)
	logging.Debugf("soft input reopen cleanup COMPLETE: freed %d streams (uid:%s)", streamCount, r.SC.StreamUID)
}

func (rs *reconnectSupervisor) performSoftInputReopen(trigger string, reason string) bool {
	if rs == nil || rs.r == nil {
		return false
	}
	startedAt := time.Now()
	reopenAttempt := 0
	logging.Debugf(
		"soft input reopen (uid:%s): trigger=%s reason=%s",
		rs.r.SC.StreamUID,
		trigger,
		reason,
	)
	rs.r.cleanupInputOnlyForSoftReopen()

	for {
		select {
		case <-rs.r.Done:
			return false
		default:
		}

		logSoftReopenAttempt(rs, reopenAttempt+1, trigger)
		if err := rs.r.reopenInput(rs.inputPacer, rs.sanitizedInput); err != nil {
			reopenAttempt++
			logSoftReopenFailure(rs, err, softInputReopenRetryDelay, reopenAttempt, trigger)
			if !sleepOrDone(rs.r.Done, softInputReopenRetryDelay) {
				return false
			}
			continue
		}
		rs.r.setState(StateRunning)
		if reopenAttempt > 0 {
			logging.Infof(
				"soft input reopened (uid:%s): failures=%d elapsed=%s",
				rs.r.SC.StreamUID,
				reopenAttempt,
				time.Since(startedAt).Round(time.Millisecond),
			)
		} else {
			logging.Infof("soft input reopened (uid:%s)", rs.r.SC.StreamUID)
		}
		return true
	}
}
