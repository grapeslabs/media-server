package streamrunner

import (
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"videostream/internal/logging"
	"videostream/internal/streamio"
)

const recoveryProgressTimeoutDefault = 25 * time.Second

const (
	reconnectFirstReadFailureSpreadMin = 100 * time.Millisecond
	reconnectFirstReadFailureSpreadMax = 900 * time.Millisecond
)

func sleepOrDone(done <-chan struct{}, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-done:
		return false
	case <-t.C:
		return true
	}
}

type reconnectSupervisor struct {
	r                *StreamRunner
	inputPacer       *inputPacer
	sanitizedInput   string
	reconnectCtl     reconnectController
	recoveryAttempts int

	trackRecoveryProgress   bool
	recoveryProgressTimeout time.Duration
	awaitingRecovery        bool
	recoveryDeadline        time.Time
	nextRecoveryCheck       time.Time
	lastCompletedSegments   int64
}

func newReconnectSupervisor(r *StreamRunner, inputPacer *inputPacer, sanitizedInputURL string) *reconnectSupervisor {
	rs := &reconnectSupervisor{
		r:                       r,
		inputPacer:              inputPacer,
		sanitizedInput:          sanitizedInputURL,
		reconnectCtl:            newReconnectController(),
		recoveryProgressTimeout: recoveryProgressTimeoutDefault,
	}
	if r != nil && r.SC != nil && r.SC.EnableHLS {
		rs.trackRecoveryProgress = true
		rs.lastCompletedSegments = rs.readCompletedSegments()
	}
	return rs
}

func (rs *reconnectSupervisor) readCompletedSegments() int64 {
	if rs == nil || rs.r == nil {
		return 0
	}
	rs.r.HLSWriteMu.Lock()
	defer rs.r.HLSWriteMu.Unlock()
	if rs.r.SegState == nil {
		return 0
	}
	return rs.r.SegState.CompletedSegments
}

func (rs *reconnectSupervisor) readRecoverySignals() (completed int64, inStartupRecovery bool, activeSegmentProgress bool) {
	if rs == nil || rs.r == nil {
		return
	}
	rs.r.HLSWriteMu.Lock()
	defer rs.r.HLSWriteMu.Unlock()
	if rs.r.SegState == nil {
		return
	}
	state := rs.r.SegState
	completed = state.CompletedSegments
	inStartupRecovery = state.PendingDiscontinuity ||
		state.WaitingForAudioSync ||
		state.WaitingForKeyframe ||
		!state.StartupWaitSince.IsZero() ||
		!state.WaitingKeyframeSince.IsZero()
	activeSegmentProgress = state.Ctx != nil ||
		!state.SegmentStartTime.IsZero() ||
		!state.LastWriteTime.IsZero() ||
		state.BytesWritten > 0 ||
		state.SegmentVideoPkts > 0 ||
		state.SegmentAudioPkts > 0
	return
}

func (rs *reconnectSupervisor) applyHardReconnectReset() {
	if rs == nil || rs.r == nil {
		return
	}
	rs.r.resetSegmentStateForHardReconnect()
	if rs.trackRecoveryProgress {
		rs.lastCompletedSegments = 0
		rs.awaitingRecovery = false
		rs.recoveryDeadline = time.Time{}
	}
}

func (rs *reconnectSupervisor) markReconnectSuccess(now time.Time) {
	if rs == nil {
		return
	}
	if rs.trackRecoveryProgress {
		rs.awaitingRecovery = true
		rs.recoveryDeadline = now.Add(rs.recoveryProgressTimeout)
	}
	rs.reconnectCtl.markReconnectSuccess(now)
}

func (rs *reconnectSupervisor) observeRecoveryProgress(now time.Time) {
	if rs == nil || !rs.trackRecoveryProgress {
		return
	}
	completed, inStartupRecovery, activeSegmentProgress := rs.readRecoverySignals()
	if completed < rs.lastCompletedSegments {
		rs.lastCompletedSegments = completed
	}
	if completed > rs.lastCompletedSegments {
		rs.lastCompletedSegments = completed
		if rs.awaitingRecovery || rs.recoveryAttempts > 0 {
			rs.awaitingRecovery = false
			rs.recoveryDeadline = time.Time{}
			rs.recoveryAttempts = 0
			rs.reconnectCtl.markHealthy()
			if change := rs.r.consumeInputProfileTransition(); change != nil {
				logging.Infof("%s (uid:%s): %s", change.RecoveryLogLabel(), rs.r.SC.StreamUID, change.Summary())
			} else {
				logging.Infof("recovery stabilized (uid:%s): completed segment observed", rs.r.SC.StreamUID)
			}
		}
	}
	if rs.awaitingRecovery && !rs.recoveryDeadline.IsZero() && now.After(rs.recoveryDeadline) {
		if inStartupRecovery || activeSegmentProgress {
			return
		}
		reason := fmt.Sprintf("no completed segment for %.0fs after reconnect attempt=%d", rs.recoveryProgressTimeout.Seconds(), rs.recoveryAttempts)
		if rs.reconnectCtl.shouldHardReconnect() {
			rs.r.RequestInputReconnectHard(reason)
		} else {
			rs.r.RequestInputReconnect(reason)
		}
		rs.awaitingRecovery = false
		rs.recoveryDeadline = time.Time{}
	}
}

func (rs *reconnectSupervisor) tick(now time.Time) {
	if rs == nil {
		return
	}
	if rs.nextRecoveryCheck.IsZero() || !now.Before(rs.nextRecoveryCheck) {
		rs.observeRecoveryProgress(now)
		if rs.reconnectCtl.maybeResetForStability(now) {
			rs.recoveryAttempts = 0
		}
		rs.nextRecoveryCheck = now.Add(time.Second)
	}
}

func (rs *reconnectSupervisor) performReconnect(trigger string, reason string, successLog string, memtrimReason string, hardRequested bool, beforeCleanup func()) bool {
	if rs == nil || rs.r == nil {
		return false
	}
	now := time.Now()

	if shouldPreferTCPForBoundaryIntegrityRecovery(trigger, reason) {
		rs.r.PreferredRTSPTransport = "tcp"
	}

	if trigger == "read-frame-failure" {
		lowerReason := strings.ToLower(reason)
		if strings.Contains(lowerReason, "timeout") || strings.Contains(lowerReason, "timed out") {
			if rs.reconnectCtl.shouldSuppressTimeoutReconnect(now) {
				logging.Warnf(
					"suppressing timeout reconnect due to cooldown (uid:%s): trigger=%s reason=%s",
					rs.r.SC.StreamUID,
					trigger,
					reason,
				)
				return true
			}
			rs.reconnectCtl.markTimeoutReconnect(now)
			if streamio.NormalizeRTSPTransport(rs.r.ActiveRTSPTransport) == "tcp" {
				rs.r.PreferredRTSPTransport = "udp"
			}
		}
	}

	if rs.reconnectCtl.maybeResetForStability(now) {
		rs.recoveryAttempts = 0
	}
	rs.reconnectCtl.noteFailure(now)
	rs.recoveryAttempts++
	hardReconnect := hardRequested || rs.reconnectCtl.shouldHardReconnect()
	rs.r.markArchiveGapPending()

	if hardReconnect {
		logging.Warnf(
			"forcing HARD reconnect (uid:%s): trigger=%s attempt=%d rapid=%d reason=%s",
			rs.r.SC.StreamUID,
			trigger,
			rs.reconnectCtl.attemptCount(),
			rs.reconnectCtl.rapidCount(),
			reason,
		)
	} else {
		logging.Infof(
			"forcing reconnect (uid:%s): trigger=%s attempt=%d rapid=%d reason=%s",
			rs.r.SC.StreamUID,
			trigger,
			rs.reconnectCtl.attemptCount(),
			rs.reconnectCtl.rapidCount(),
			reason,
		)
	}

	rs.r.setState(StateReconnecting)

	if beforeCleanup != nil {
		beforeCleanup()
	}
	rs.r.CleanupStreamRunnerResources()
	maybeTrimAfterReconnect(rs.r.SC.StreamUID, memtrimReason)
	if hardReconnect {
		rs.applyHardReconnectReset()
	}

	for {
		select {
		case <-rs.r.Done:
			return false
		default:
		}

		waitMin, waitCap := reconnectBackoffBoundsForRunner(rs.r)
		waitBase := boundReconnectDelay(rs.reconnectCtl.currentDelay(), waitMin, waitCap)
		waitBase += reconnectFirstReadFailureSpreadDelay(rs.r.SC.StreamUID, trigger, hardReconnect, rs.reconnectCtl.attemptCount())
		waitFor := reconnectDelayWithJitterAndBounds(waitBase, waitMin, waitCap, time.Now())
		if waitFor > 0 && !sleepOrDone(rs.r.Done, waitFor) {
			return false
		}

		logReconnectOpenAttempt(rs, rs.reconnectCtl.reopenAttemptCount()+1)
		if err := rs.r.reopenInput(rs.inputPacer, rs.sanitizedInput); err != nil {
			rs.reconnectCtl.noteOpenFailure(time.Now())
			nextWait := reconnectDelayWithJitterAndBounds(
				boundReconnectDelay(rs.reconnectCtl.currentDelay(), waitMin, waitCap),
				waitMin,
				waitCap,
				time.Now(),
			)
			logReconnectOpenFailure(rs, err, nextWait)
			continue
		}

		successAt := time.Now()
		rs.r.setState(StateRunning)
		rs.markReconnectSuccess(successAt)
		logging.Infof("%s (uid:%s)", successLog, rs.r.SC.StreamUID)
		return true
	}
}

func reconnectBackoffCapForRunner(r *StreamRunner) time.Duration {
	_, cap := reconnectBackoffBoundsForRunner(r)
	return cap
}

func reconnectBackoffBoundsForRunner(r *StreamRunner) (min time.Duration, cap time.Duration) {
	if r == nil || r.SC == nil {
		return 0, 0
	}
	inputURL := strings.ToLower(strings.TrimSpace(r.SC.InputURL))
	if strings.HasPrefix(inputURL, "http://") || strings.HasPrefix(inputURL, "https://") {
		return reconnectHTTPBackoffMin, reconnectBackoffMax
	}
	return 0, 0
}

func capReconnectDelay(delay time.Duration, cap time.Duration) time.Duration {
	if cap <= 0 || delay <= cap {
		return delay
	}
	return cap
}

func boundReconnectDelay(delay time.Duration, min time.Duration, cap time.Duration) time.Duration {
	if delay <= 0 {
		return 0
	}
	if min > 0 && delay < min {
		delay = min
	}
	if cap > 0 && delay > cap {
		delay = cap
	}
	return delay
}

func reconnectDelayWithJitterAndBounds(base time.Duration, min time.Duration, cap time.Duration, now time.Time) time.Duration {
	base = boundReconnectDelay(base, min, cap)
	if base <= 0 {
		return 0
	}
	return boundReconnectDelay(reconnectDelayWithJitter(base, now), min, cap)
}

func logReconnectOpenAttempt(rs *reconnectSupervisor, reopenAttempt int) {
	if rs == nil || rs.r == nil || rs.r.SC == nil {
		return
	}
	reconnectAttempt := rs.reconnectCtl.attemptCount()
	rapid := rs.reconnectCtl.rapidCount()
	logging.Infof(
		"reopenInput attempt (uid:%s): reconnect_attempt=%d reopen_attempt=%d rapid=%d",
		rs.r.SC.StreamUID,
		reconnectAttempt,
		reopenAttempt,
		rapid,
	)
}

func logReconnectOpenFailure(rs *reconnectSupervisor, err error, nextWait time.Duration) {
	if rs == nil || rs.r == nil || rs.r.SC == nil {
		return
	}
	reconnectAttempt := rs.reconnectCtl.attemptCount()
	reopenAttempt := rs.reconnectCtl.reopenAttemptCount()
	rapid := rs.reconnectCtl.rapidCount()
	logging.Warnf(
		"reopenInput failed (uid:%s): %v - retrying in %s (reconnect_attempt=%d reopen_attempt=%d rapid=%d)",
		rs.r.SC.StreamUID,
		err,
		nextWait,
		reconnectAttempt,
		reopenAttempt,
		rapid,
	)
}

func logSoftReopenAttempt(rs *reconnectSupervisor, reopenAttempt int, trigger string) {
	if rs == nil || rs.r == nil || rs.r.SC == nil {
		return
	}
	logging.Infof(
		"soft reopenInput attempt (uid:%s): trigger=%s reopen_attempt=%d",
		rs.r.SC.StreamUID,
		trigger,
		reopenAttempt,
	)
}

func logSoftReopenFailure(rs *reconnectSupervisor, err error, nextWait time.Duration, reopenAttempt int, trigger string) {
	if rs == nil || rs.r == nil || rs.r.SC == nil {
		return
	}
	logging.Warnf(
		"soft reopenInput failed (uid:%s): %v - retrying in %s (trigger=%s reopen_attempt=%d)",
		rs.r.SC.StreamUID,
		err,
		nextWait,
		trigger,
		reopenAttempt,
	)
}

func shouldPreferTCPForBoundaryIntegrityRecovery(trigger string, reason string) bool {
	if strings.TrimSpace(trigger) != "request" {
		return false
	}
	lowerReason := strings.ToLower(strings.TrimSpace(reason))
	if lowerReason == "" {
		return false
	}
	return strings.Contains(lowerReason, "invalid video start boundary") ||
		strings.Contains(lowerReason, "boundary integrity")
}

func reconnectFirstReadFailureSpreadDelay(streamUID, trigger string, hardReconnect bool, attempt int) time.Duration {
	if hardReconnect || attempt != 1 || trigger != "read-frame-failure" {
		return 0
	}
	uid := strings.TrimSpace(streamUID)
	if uid == "" {
		return reconnectFirstReadFailureSpreadMin
	}
	span := reconnectFirstReadFailureSpreadMax - reconnectFirstReadFailureSpreadMin
	if span <= 0 {
		return reconnectFirstReadFailureSpreadMin
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(uid))
	offset := time.Duration(h.Sum32() % uint32(span+1))
	return reconnectFirstReadFailureSpreadMin + offset
}
