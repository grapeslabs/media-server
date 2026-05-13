package hlswriter

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildDurabilityFlushGroupsCoalescesByFilesystem(t *testing.T) {
	root := t.TempDir()
	p1 := filepath.Join(root, "stream_a", "seg1.ts")
	p2 := filepath.Join(root, "stream_b", "seg2.ts")

	if err := os.MkdirAll(filepath.Dir(p1), 0755); err != nil {
		t.Fatalf("mkdir p1 dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(p2), 0755); err != nil {
		t.Fatalf("mkdir p2 dir: %v", err)
	}
	if err := os.WriteFile(p1, []byte("a"), 0644); err != nil {
		t.Fatalf("write p1: %v", err)
	}
	if err := os.WriteFile(p2, []byte("b"), 0644); err != nil {
		t.Fatalf("write p2: %v", err)
	}

	groups := buildDurabilityFlushGroups([]string{p1, p2})
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1 for same filesystem", len(groups))
	}
	if got := len(groups[0].paths); got != 2 {
		t.Fatalf("group paths = %d, want 2", got)
	}
}

func TestFlushDurabilityPathsUsesSingleFilesystemSyncCall(t *testing.T) {
	resetDurabilityMetricsForTests()

	root := t.TempDir()
	p1 := filepath.Join(root, "stream_a", "seg1.ts")
	p2 := filepath.Join(root, "stream_b", "seg2.ts")
	if err := os.MkdirAll(filepath.Dir(p1), 0755); err != nil {
		t.Fatalf("mkdir p1 dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(p2), 0755); err != nil {
		t.Fatalf("mkdir p2 dir: %v", err)
	}
	if err := os.WriteFile(p1, []byte("a"), 0644); err != nil {
		t.Fatalf("write p1: %v", err)
	}
	if err := os.WriteFile(p2, []byte("b"), 0644); err != nil {
		t.Fatalf("write p2: %v", err)
	}

	origSync := syncFilesystemPath
	origFallback := syncBatchFallback
	t.Cleanup(func() {
		syncFilesystemPath = origSync
		syncBatchFallback = origFallback
	})

	syncCalls := 0
	syncFilesystemPath = func(_ string) error {
		syncCalls++
		return nil
	}
	syncBatchFallback = func(_ []string) error {
		t.Fatal("fallback must not be called on successful sync")
		return nil
	}

	flushDurabilityPaths([]string{p1, p2})

	if syncCalls != 1 {
		t.Fatalf("sync calls = %d, want 1", syncCalls)
	}
	metrics := DurabilityMetricsSnapshot()
	if metrics.BatchFlushCalls != 1 {
		t.Fatalf("BatchFlushCalls = %d, want 1", metrics.BatchFlushCalls)
	}
	if metrics.BatchFlushedPaths != 2 {
		t.Fatalf("BatchFlushedPaths = %d, want 2", metrics.BatchFlushedPaths)
	}
}

func TestFlushDurabilityPathsFallsBackOnSyncError(t *testing.T) {
	resetDurabilityMetricsForTests()

	root := t.TempDir()
	p := filepath.Join(root, "stream_a", "seg1.ts")
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatalf("mkdir dir: %v", err)
	}
	if err := os.WriteFile(p, []byte("a"), 0644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	origSync := syncFilesystemPath
	origFallback := syncBatchFallback
	t.Cleanup(func() {
		syncFilesystemPath = origSync
		syncBatchFallback = origFallback
	})

	fallbackCalls := 0
	syncFilesystemPath = func(_ string) error {
		return errors.New("sync failed")
	}
	syncBatchFallback = func(_ []string) error {
		fallbackCalls++
		return nil
	}

	flushDurabilityPaths([]string{p})

	if fallbackCalls != 1 {
		t.Fatalf("fallback calls = %d, want 1", fallbackCalls)
	}
	metrics := DurabilityMetricsSnapshot()
	if metrics.BatchFallbacks != 1 {
		t.Fatalf("BatchFallbacks = %d, want 1", metrics.BatchFallbacks)
	}
	if metrics.BatchFlushCalls != 1 {
		t.Fatalf("BatchFlushCalls = %d, want 1", metrics.BatchFlushCalls)
	}
}
