package hlswriter

import (
	"errors"
	"testing"
)

func TestDurabilityMetricsAlwaysSyncCounters(t *testing.T) {
	resetDurabilityMetricsForTests()

	recordAlwaysSync(nil)
	recordAlwaysSync(errors.New("sync failed"))

	got := DurabilityMetricsSnapshot()
	if got.AlwaysSyncCalls != 2 {
		t.Fatalf("AlwaysSyncCalls = %d, want 2", got.AlwaysSyncCalls)
	}
	if got.AlwaysSyncErrors != 1 {
		t.Fatalf("AlwaysSyncErrors = %d, want 1", got.AlwaysSyncErrors)
	}
}

func TestDurabilityMetricsBatchCounters(t *testing.T) {
	resetDurabilityMetricsForTests()

	recordBatchEnqueue()
	recordBatchEnqueue()
	recordBatchQueueDrop(3)
	recordBatchFlush(5, nil)
	recordBatchFlush(2, errors.New("flush failed"))
	recordBatchFallback()

	got := DurabilityMetricsSnapshot()
	if got.BatchEnqueueCalls != 2 {
		t.Fatalf("BatchEnqueueCalls = %d, want 2", got.BatchEnqueueCalls)
	}
	if got.BatchQueueDrops != 3 {
		t.Fatalf("BatchQueueDrops = %d, want 3", got.BatchQueueDrops)
	}
	if got.BatchFlushCalls != 2 {
		t.Fatalf("BatchFlushCalls = %d, want 2", got.BatchFlushCalls)
	}
	if got.BatchFlushedPaths != 7 {
		t.Fatalf("BatchFlushedPaths = %d, want 7", got.BatchFlushedPaths)
	}
	if got.BatchFlushErrors != 1 {
		t.Fatalf("BatchFlushErrors = %d, want 1", got.BatchFlushErrors)
	}
	if got.BatchFallbacks != 1 {
		t.Fatalf("BatchFallbacks = %d, want 1", got.BatchFallbacks)
	}
}
