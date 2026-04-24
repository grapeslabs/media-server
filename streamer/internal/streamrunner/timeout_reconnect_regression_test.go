package streamrunner

import (
	"testing"
	"time"
)

func TestTimeoutReconnectSuppressionRespectsCooldown(t *testing.T) {
	t.Helper()

	c := newReconnectController()

	base := time.Unix(0, 0).UTC()
	if c.shouldSuppressTimeoutReconnect(base) {
		t.Fatalf("suppression must be false before first timeout reconnect mark")
	}

	c.markTimeoutReconnect(base)

	withinCooldown := base.Add(reconnectTimeoutReconnectCooldown - time.Second)
	if !c.shouldSuppressTimeoutReconnect(withinCooldown) {
		t.Fatalf(
			"timeout reconnect must be suppressed within cooldown; base=%s now=%s cooldown=%s",
			base.Format(time.RFC3339Nano),
			withinCooldown.Format(time.RFC3339Nano),
			reconnectTimeoutReconnectCooldown,
		)
	}

	afterCooldown := base.Add(reconnectTimeoutReconnectCooldown + time.Millisecond)
	if c.shouldSuppressTimeoutReconnect(afterCooldown) {
		t.Fatalf(
			"timeout reconnect must not be suppressed after cooldown; base=%s now=%s cooldown=%s",
			base.Format(time.RFC3339Nano),
			afterCooldown.Format(time.RFC3339Nano),
			reconnectTimeoutReconnectCooldown,
		)
	}
}
