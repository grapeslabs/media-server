package hlswriter

import "sync/atomic"

type DurabilityMetrics struct {
	AlwaysSyncCalls   int64
	AlwaysSyncErrors  int64
	BatchEnqueueCalls int64
	BatchQueueDrops   int64
	BatchFlushCalls   int64
	BatchFlushErrors  int64
	BatchFlushedPaths int64
	BatchFallbacks    int64
}

var durabilityMetrics struct {
	alwaysSyncCalls   atomic.Int64
	alwaysSyncErrors  atomic.Int64
	batchEnqueueCalls atomic.Int64
	batchQueueDrops   atomic.Int64
	batchFlushCalls   atomic.Int64
	batchFlushErrors  atomic.Int64
	batchFlushedPaths atomic.Int64
	batchFallbacks    atomic.Int64
}

func recordAlwaysSync(err error) {
	durabilityMetrics.alwaysSyncCalls.Add(1)
	if err != nil {
		durabilityMetrics.alwaysSyncErrors.Add(1)
	}
}

func recordBatchEnqueue() {
	durabilityMetrics.batchEnqueueCalls.Add(1)
}

func recordBatchQueueDrop(n int64) {
	if n <= 0 {
		return
	}
	durabilityMetrics.batchQueueDrops.Add(n)
}

func recordBatchFlush(paths int, err error) {
	durabilityMetrics.batchFlushCalls.Add(1)
	if paths > 0 {
		durabilityMetrics.batchFlushedPaths.Add(int64(paths))
	}
	if err != nil {
		durabilityMetrics.batchFlushErrors.Add(1)
	}
}

func recordBatchFallback() {
	durabilityMetrics.batchFallbacks.Add(1)
}

func DurabilityMetricsSnapshot() DurabilityMetrics {
	return DurabilityMetrics{
		AlwaysSyncCalls:   durabilityMetrics.alwaysSyncCalls.Load(),
		AlwaysSyncErrors:  durabilityMetrics.alwaysSyncErrors.Load(),
		BatchEnqueueCalls: durabilityMetrics.batchEnqueueCalls.Load(),
		BatchQueueDrops:   durabilityMetrics.batchQueueDrops.Load(),
		BatchFlushCalls:   durabilityMetrics.batchFlushCalls.Load(),
		BatchFlushErrors:  durabilityMetrics.batchFlushErrors.Load(),
		BatchFlushedPaths: durabilityMetrics.batchFlushedPaths.Load(),
		BatchFallbacks:    durabilityMetrics.batchFallbacks.Load(),
	}
}

func resetDurabilityMetricsForTests() {
	durabilityMetrics.alwaysSyncCalls.Store(0)
	durabilityMetrics.alwaysSyncErrors.Store(0)
	durabilityMetrics.batchEnqueueCalls.Store(0)
	durabilityMetrics.batchQueueDrops.Store(0)
	durabilityMetrics.batchFlushCalls.Store(0)
	durabilityMetrics.batchFlushErrors.Store(0)
	durabilityMetrics.batchFlushedPaths.Store(0)
	durabilityMetrics.batchFallbacks.Store(0)
}
