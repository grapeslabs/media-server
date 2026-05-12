package streamrunner

import "time"

const (
	reconnectStableResetWindow  = 30 * time.Second
	reconnectRapidFailureWindow = 5 * time.Second
	reconnectHardRapidStreak    = 3

	reconnectBackoffBase    = 500 * time.Millisecond
	reconnectBackoffMax     = time.Hour
	reconnectHTTPBackoffMin = time.Second
	reconnectHTTPBackoffMax = 30 * time.Second

	reconnectTimeoutReconnectCooldown = 2 * time.Minute
	reconnectOpenFailureWarnInterval  = 5 * time.Minute
)

// reconnectController keeps reconnect burst state for a single StreamRunner.
type reconnectController struct {
	attempt              int
	rapidStreak          int
	lastFailure          time.Time
	lastReconnect        time.Time
	lastTimeoutReconnect time.Time
	lastOpenFailureWarn  time.Time
	suppressedOpenWarns  int
}

func newReconnectController() reconnectController {
	return reconnectController{}
}

func (c *reconnectController) reset() {
	c.attempt = 0
	c.rapidStreak = 0
	c.lastFailure = time.Time{}
	c.lastTimeoutReconnect = time.Time{}
	c.lastOpenFailureWarn = time.Time{}
	c.suppressedOpenWarns = 0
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
	c.attempt++
}

// noteOpenFailure marks a failed reopen attempt while reconnecting.
func (c *reconnectController) noteOpenFailure(now time.Time) {
	c.lastFailure = now
	c.attempt++
}

func (c *reconnectController) markReconnectSuccess(now time.Time) {
	c.lastReconnect = now
	c.lastOpenFailureWarn = time.Time{}
	c.suppressedOpenWarns = 0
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
	return c.attempt
}

func (c *reconnectController) rapidCount() int {
	return c.rapidStreak
}

func (c *reconnectController) currentDelay() time.Duration {
	if c.attempt <= 1 {
		return 0
	}

	d := reconnectBackoffBase
	steps := c.attempt - 2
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

func (c *reconnectController) shouldWarnOpenFailure(now time.Time) (bool, int) {
	if c.lastOpenFailureWarn.IsZero() || now.Sub(c.lastOpenFailureWarn) >= reconnectOpenFailureWarnInterval {
		suppressed := c.suppressedOpenWarns
		c.lastOpenFailureWarn = now
		c.suppressedOpenWarns = 0
		return true, suppressed
	}
	c.suppressedOpenWarns++
	return false, 0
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
