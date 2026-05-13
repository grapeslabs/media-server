package streamrunner

import "time"

const (
	reconnectStableResetWindow  = 30 * time.Second
	reconnectRapidFailureWindow = 5 * time.Second
	reconnectHardRapidStreak    = 3

	reconnectBackoffBase    = 500 * time.Millisecond
	reconnectBackoffMax     = time.Hour
	reconnectHTTPBackoffMin = time.Second

	reconnectTimeoutReconnectCooldown = 2 * time.Minute
)

// reconnectController keeps reconnect burst state for a single StreamRunner.
type reconnectController struct {
	reconnectAttempt     int
	reopenAttempt        int
	rapidStreak          int
	lastFailure          time.Time
	lastReconnect        time.Time
	lastTimeoutReconnect time.Time
}

func newReconnectController() reconnectController {
	return reconnectController{}
}

func (c *reconnectController) reset() {
	c.reconnectAttempt = 0
	c.reopenAttempt = 0
	c.rapidStreak = 0
	c.lastFailure = time.Time{}
	c.lastTimeoutReconnect = time.Time{}
}

func (c *reconnectController) markHealthy() {
	c.reset()
}

func (c *reconnectController) maybeResetForStability(now time.Time) bool {
	if c.lastFailure.IsZero() {
		return false
	}
	if now.Sub(c.lastFailure) < reconnectStableResetWindow {
		return false
	}
	c.reset()
	return true
}

// noteFailure marks a reconnect-triggering failure.
func (c *reconnectController) noteFailure(now time.Time) {
	if !c.lastReconnect.IsZero() && now.Sub(c.lastReconnect) <= reconnectRapidFailureWindow {
		c.rapidStreak++
	} else {
		c.rapidStreak = 0
	}
	c.lastFailure = now
	c.reconnectAttempt++
	c.reopenAttempt = 0
}

// noteOpenFailure marks a failed reopen attempt while reconnecting.
func (c *reconnectController) noteOpenFailure(now time.Time) {
	c.lastFailure = now
	c.reopenAttempt++
}

func (c *reconnectController) markReconnectSuccess(now time.Time) {
	c.lastReconnect = now
	c.reopenAttempt = 0
}

func (c *reconnectController) shouldHardReconnect() bool {
	return c.rapidStreak >= reconnectHardRapidStreak
}

func (c *reconnectController) shouldSuppressTimeoutReconnect(now time.Time) bool {
	if c.lastTimeoutReconnect.IsZero() {
		return false
	}
	return now.Sub(c.lastTimeoutReconnect) < reconnectTimeoutReconnectCooldown
}

func (c *reconnectController) markTimeoutReconnect(now time.Time) {
	c.lastTimeoutReconnect = now
}

func (c *reconnectController) attemptCount() int {
	return c.reconnectAttempt
}

func (c *reconnectController) reopenAttemptCount() int {
	return c.reopenAttempt
}

func (c *reconnectController) rapidCount() int {
	return c.rapidStreak
}

func (c *reconnectController) currentDelay() time.Duration {
	if c.reopenAttempt <= 0 {
		return 0
	}

	d := reconnectBackoffBase
	steps := c.reopenAttempt - 1
	for i := 0; i < steps; i++ {
		if d >= reconnectBackoffMax/2 {
			return reconnectBackoffMax
		}
		d *= 2
	}
	if d > reconnectBackoffMax {
		return reconnectBackoffMax
	}
	return d
}

func reconnectDelayWithJitter(base time.Duration, now time.Time) time.Duration {
	if base <= 0 {
		return 0
	}
	jitter := base / 5 // +-20%
	if jitter <= 0 {
		return base
	}
	span := int64(jitter)*2 + 1
	if span <= 1 {
		return base
	}
	offset := now.UnixNano()%span - int64(jitter)
	out := base + time.Duration(offset)
	if out < 0 {
		return 0
	}
	return out
}
