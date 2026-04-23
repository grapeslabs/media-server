package hlswriter

import (
	"fmt"
	"testing"
	"time"

	"videostream/internal/config"
)

func TestLogDurabilitySyncFallbackCleansStaleCacheEntries(t *testing.T) {
	resetDurabilityFallbackCacheForTests()
	t.Cleanup(resetDurabilityFallbackCacheForTests)

	now := time.Date(2026, time.April, 13, 12, 0, 0, 0, time.UTC)
	origNow := durabilityFallbackNow
	durabilityFallbackNow = func() time.Time { return now }
	t.Cleanup(func() {
		durabilityFallbackNow = origNow
	})

	durabilityFallbackLastLogMu.Lock()
	durabilityFallbackLastLog["stale_uid"] = now.Add(-(durabilityFallbackEntryTTL + time.Minute))
	durabilityFallbackLastLog["fresh_uid"] = now.Add(-time.Minute)
	durabilityFallbackLastClean = now.Add(-(durabilityFallbackCleanupPeriod + time.Second))
	durabilityFallbackLastLogMu.Unlock()

	logDurabilitySyncFallback(&config.StreamConfig{
		StreamUID:             "new_uid",
		HLSDurabilitySyncMode: config.HLSDurabilitySyncModeBatch,
	}, &SegmentState{})

	durabilityFallbackLastLogMu.Lock()
	defer durabilityFallbackLastLogMu.Unlock()

	if _, ok := durabilityFallbackLastLog["stale_uid"]; ok {
		t.Fatal("stale_uid is still present after cleanup")
	}
	if _, ok := durabilityFallbackLastLog["fresh_uid"]; !ok {
		t.Fatal("fresh_uid was unexpectedly removed")
	}
	if _, ok := durabilityFallbackLastLog["new_uid"]; !ok {
		t.Fatal("new_uid was not recorded")
	}
}

func TestLogDurabilitySyncFallbackBoundsCacheSize(t *testing.T) {
	resetDurabilityFallbackCacheForTests()
	t.Cleanup(resetDurabilityFallbackCacheForTests)

	now := time.Date(2026, time.April, 13, 12, 30, 0, 0, time.UTC)
	origNow := durabilityFallbackNow
	durabilityFallbackNow = func() time.Time { return now }
	t.Cleanup(func() {
		durabilityFallbackNow = origNow
	})

	durabilityFallbackLastLogMu.Lock()
	for i := 0; i < durabilityFallbackMaxEntries+128; i++ {
		uid := fmt.Sprintf("uid_%05d", i)
		durabilityFallbackLastLog[uid] = now.Add(-time.Duration(i) * time.Second)
	}
	durabilityFallbackLastClean = now.Add(-(durabilityFallbackCleanupPeriod + time.Second))
	durabilityFallbackLastLogMu.Unlock()

	logDurabilitySyncFallback(&config.StreamConfig{
		StreamUID:             "current_uid",
		HLSDurabilitySyncMode: config.HLSDurabilitySyncModeBatch,
	}, &SegmentState{})

	durabilityFallbackLastLogMu.Lock()
	defer durabilityFallbackLastLogMu.Unlock()

	if got := len(durabilityFallbackLastLog); got > durabilityFallbackMaxEntries {
		t.Fatalf("fallback cache size = %d, want <= %d", got, durabilityFallbackMaxEntries)
	}
	if _, ok := durabilityFallbackLastLog["current_uid"]; !ok {
		t.Fatal("current_uid is missing after bounded cleanup")
	}
}
