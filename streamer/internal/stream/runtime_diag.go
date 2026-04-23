package stream

import (
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"
	"videostream/internal/streamrunner"
)

const (
	runtimeDiagInterval = 30 * time.Second
	runtimeDiagWarmup   = 10 * time.Second
	runtimeTrimInterval = 3 * time.Minute
	// Trigger process trim only when native anon memory is already significant.
	runtimeTrimMinAnonKB = 256 * 1024 // 256 MiB
	// Skip trim under notable write pressure.
	runtimeTrimBusyQueuePct = 20
)

var (
	runtimeTrimMu   sync.Mutex
	runtimeLastTrim time.Time
)

type runtimeDiagSnapshot struct {
	timestamp time.Time

	rssKB          int64
	pssAnonKB      int64
	privateDirtyKB int64
	anonHugeKB     int64
	swapKB         int64
	threads        int
	openFDs        int
	cgCurrentKB    int64
	cgAnonKB       int64
	cgFileKB       int64
	cgShmemKB      int64
	cgSlabKB       int64
	ioReadBytes    int64
	ioWriteBytes   int64
	ioCancelBytes  int64

	heapAllocKB    int64
	heapInuseKB    int64
	heapIdleKB     int64
	heapReleasedKB int64
	stackInuseKB   int64
	goSysKB        int64
	numGC          uint32
	goroutines     int
	cgoCalls       int64

	runnerCount      int
	streamStateCount int
	rtspMounts       int
	parallelUIDs     int
	maxRunnersPerUID int
	hlsQueueUsed     int
	hlsQueueCap      int
	transWorkers     int
	transQueueUsed   int
	transQueueCap    int
	transStopTimeout int64
	durAlwaysCalls   int64
	durAlwaysErrors  int64
	durBatchEnqueue  int64
	durBatchDrops    int64
	durBatchFlushes  int64
	durBatchErrors   int64
	durBatchPaths    int64
	durBatchFallback int64

	stateRunning      int
	stateReconnecting int
	stateStopping     int
	stateRecv         int
	stateOther        int
}

func startRuntimeDiagnostics(done <-chan struct{}, factory *StreamFactory) {
	if done == nil {
		return
	}

	go func() {
		ticker := time.NewTicker(runtimeDiagInterval)
		defer ticker.Stop()

		warmup := time.NewTimer(runtimeDiagWarmup)
		defer warmup.Stop()

		var prev runtimeDiagSnapshot
		hasPrev := false

		emit := func() {
			if !logging.Enabled(logging.LevelDebug) {
				return
			}

			snap := collectRuntimeDiagSnapshot(factory)

			rssDeltaMB := 0.0
			heapAllocDeltaMB := 0.0
			ioReadDeltaMB := 0.0
			ioWriteDeltaMB := 0.0
			ioCancelDeltaMB := 0.0
			gorDelta := 0
			durAlwaysCallsDelta := int64(0)
			durBatchFlushesDelta := int64(0)
			durBatchPathsDelta := int64(0)
			durBatchDropsDelta := int64(0)
			durBatchFallbackDelta := int64(0)
			if hasPrev {
				rssDeltaMB = kbToMB(snap.rssKB - prev.rssKB)
				heapAllocDeltaMB = kbToMB(snap.heapAllocKB - prev.heapAllocKB)
				ioReadDeltaMB = bytesToMB(snap.ioReadBytes - prev.ioReadBytes)
				ioWriteDeltaMB = bytesToMB(snap.ioWriteBytes - prev.ioWriteBytes)
				ioCancelDeltaMB = bytesToMB(snap.ioCancelBytes - prev.ioCancelBytes)
				gorDelta = snap.goroutines - prev.goroutines
				durAlwaysCallsDelta = snap.durAlwaysCalls - prev.durAlwaysCalls
				durBatchFlushesDelta = snap.durBatchFlushes - prev.durBatchFlushes
				durBatchPathsDelta = snap.durBatchPaths - prev.durBatchPaths
				durBatchDropsDelta = snap.durBatchDrops - prev.durBatchDrops
				durBatchFallbackDelta = snap.durBatchFallback - prev.durBatchFallback
			}

			logging.Debugf(
				"diag.runtime rss_mb=%.1f rss_delta_mb=%+.1f pss_anon_mb=%.1f private_dirty_mb=%.1f anon_huge_mb=%.1f swap_mb=%.1f threads=%d fds=%d "+
					"cgroup_current_mb=%.1f cgroup_anon_mb=%.1f cgroup_file_mb=%.1f cgroup_shmem_mb=%.1f cgroup_slab_mb=%.1f "+
					"io_read_mb=%.1f io_write_mb=%.1f io_cancel_mb=%.1f io_read_delta_mb=%+.1f io_write_delta_mb=%+.1f io_cancel_delta_mb=%+.1f "+
					"go_heap_alloc_mb=%.1f go_heap_inuse_mb=%.1f go_heap_idle_mb=%.1f go_heap_released_mb=%.1f go_stack_inuse_mb=%.1f go_sys_mb=%.1f "+
					"go_heap_alloc_delta_mb=%+.1f gc=%d goroutines=%d gor_delta=%+d cgo_calls=%d "+
					"runners=%d stream_states=%d rtsp_mounts=%d uid_parallel=%d max_runners_per_uid=%d hls_q=%d/%d trans_workers=%d trans_q=%d/%d trans_stop_timeouts=%d "+
					"dur_sync_always=%d dur_sync_always_err=%d dur_sync_always_delta=%+d "+
					"dur_batch_flush=%d dur_batch_flush_err=%d dur_batch_flush_delta=%+d "+
					"dur_batch_paths=%d dur_batch_paths_delta=%+d "+
					"dur_batch_drop=%d dur_batch_drop_delta=%+d "+
					"dur_batch_fallback=%d dur_batch_fallback_delta=%+d "+
					"dur_batch_enqueue=%d "+
					"states={run:%d rec:%d stop:%d recv:%d other:%d}",
				kbToMB(snap.rssKB),
				rssDeltaMB,
				kbToMB(snap.pssAnonKB),
				kbToMB(snap.privateDirtyKB),
				kbToMB(snap.anonHugeKB),
				kbToMB(snap.swapKB),
				snap.threads,
				snap.openFDs,
				kbToMB(snap.cgCurrentKB),
				kbToMB(snap.cgAnonKB),
				kbToMB(snap.cgFileKB),
				kbToMB(snap.cgShmemKB),
				kbToMB(snap.cgSlabKB),
				bytesToMB(snap.ioReadBytes),
				bytesToMB(snap.ioWriteBytes),
				bytesToMB(snap.ioCancelBytes),
				ioReadDeltaMB,
				ioWriteDeltaMB,
				ioCancelDeltaMB,
				kbToMB(snap.heapAllocKB),
				kbToMB(snap.heapInuseKB),
				kbToMB(snap.heapIdleKB),
				kbToMB(snap.heapReleasedKB),
				kbToMB(snap.stackInuseKB),
				kbToMB(snap.goSysKB),
				heapAllocDeltaMB,
				snap.numGC,
				snap.goroutines,
				gorDelta,
				snap.cgoCalls,
				snap.runnerCount,
				snap.streamStateCount,
				snap.rtspMounts,
				snap.parallelUIDs,
				snap.maxRunnersPerUID,
				snap.hlsQueueUsed,
				snap.hlsQueueCap,
				snap.transWorkers,
				snap.transQueueUsed,
				snap.transQueueCap,
				snap.transStopTimeout,
				snap.durAlwaysCalls,
				snap.durAlwaysErrors,
				durAlwaysCallsDelta,
				snap.durBatchFlushes,
				snap.durBatchErrors,
				durBatchFlushesDelta,
				snap.durBatchPaths,
				durBatchPathsDelta,
				snap.durBatchDrops,
				durBatchDropsDelta,
				snap.durBatchFallback,
				durBatchFallbackDelta,
				snap.durBatchEnqueue,
				snap.stateRunning,
				snap.stateReconnecting,
				snap.stateStopping,
				snap.stateRecv,
				snap.stateOther,
			)

			prev = snap
			hasPrev = true

			maybeTrimRuntimeMemory(snap)
		}

		for {
			select {
			case <-done:
				return
			case <-warmup.C:
				emit()
			case <-ticker.C:
				emit()
			}
		}
	}()
}

func collectRuntimeDiagSnapshot(factory *StreamFactory) runtimeDiagSnapshot {
	var snap runtimeDiagSnapshot
	snap.timestamp = time.Now()

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	snap.heapAllocKB = bytesToKB(ms.HeapAlloc)
	snap.heapInuseKB = bytesToKB(ms.HeapInuse)
	snap.heapIdleKB = bytesToKB(ms.HeapIdle)
	snap.heapReleasedKB = bytesToKB(ms.HeapReleased)
	snap.stackInuseKB = bytesToKB(ms.StackInuse)
	snap.goSysKB = bytesToKB(ms.Sys)
	snap.numGC = ms.NumGC
	snap.goroutines = runtime.NumGoroutine()
	snap.cgoCalls = runtime.NumCgoCall()

	if m, err := readProcKeyValueMap("/proc/self/smaps_rollup"); err == nil {
		snap.rssKB = parseKBField(m["Rss"])
		snap.pssAnonKB = parseKBField(m["Pss_Anon"])
		snap.privateDirtyKB = parseKBField(m["Private_Dirty"])
		snap.anonHugeKB = parseKBField(m["AnonHugePages"])
		snap.swapKB = parseKBField(m["Swap"])
	}

	if m, err := readProcKeyValueMap("/proc/self/status"); err == nil {
		if snap.rssKB == 0 {
			snap.rssKB = parseKBField(m["VmRSS"])
		}
		snap.threads = parseIntField(m["Threads"])
	}

	snap.openFDs = countOpenFDs()
	snap.cgCurrentKB, snap.cgAnonKB, snap.cgFileKB, snap.cgShmemKB, snap.cgSlabKB = readCgroupMemoryStatsKB()
	ioMetrics := readProcIOMetrics()
	snap.ioReadBytes = ioMetrics.readBytes
	snap.ioWriteBytes = ioMetrics.writeBytes
	snap.ioCancelBytes = ioMetrics.cancelledWriteBytes
	durMetrics := hlswriter.DurabilityMetricsSnapshot()
	snap.durAlwaysCalls = durMetrics.AlwaysSyncCalls
	snap.durAlwaysErrors = durMetrics.AlwaysSyncErrors
	snap.durBatchEnqueue = durMetrics.BatchEnqueueCalls
	snap.durBatchDrops = durMetrics.BatchQueueDrops
	snap.durBatchFlushes = durMetrics.BatchFlushCalls
	snap.durBatchErrors = durMetrics.BatchFlushErrors
	snap.durBatchPaths = durMetrics.BatchFlushedPaths
	snap.durBatchFallback = durMetrics.BatchFallbacks

	if factory != nil {
		factory.fillRuntimeDiagSnapshot(&snap)
	}

	return snap
}

func (f *StreamFactory) fillRuntimeDiagSnapshot(snap *runtimeDiagSnapshot) {
	if f == nil || snap == nil {
		return
	}

	f.mu.Lock()
	runners := make([]*StreamRunner, 0, len(f.runners))
	for _, r := range f.runners {
		runners = append(runners, r)
	}
	if f.handler != nil {
		snap.rtspMounts = f.handler.StreamCount()
	}
	for _, set := range f.allRunners {
		n := len(set)
		if n > 1 {
			snap.parallelUIDs++
		}
		if n > snap.maxRunnersPerUID {
			snap.maxRunnersPerUID = n
		}
	}
	f.mu.Unlock()

	snap.runnerCount = len(runners)

	for _, r := range runners {
		if r == nil {
			continue
		}

		state := atomic.LoadInt32(&r.State)
		switch state {
		case StateRunning:
			snap.stateRunning++
		case StateReconnecting:
			snap.stateReconnecting++
		case StateStopping:
			snap.stateStopping++
		case StateRecv:
			snap.stateRecv++
		default:
			snap.stateOther++
		}

		r.StreamsMu.RLock()
		snap.streamStateCount += len(r.Streams)
		r.StreamsMu.RUnlock()

		snap.hlsQueueUsed += len(r.HLSChan)
		snap.hlsQueueCap += cap(r.HLSChan)

		r.HandlerMu.Lock()
		handlers := append([]StreamHandler(nil), r.Handlers...)
		r.HandlerMu.Unlock()

		tw, tu, tc := streamrunner.CountTranscodeWorkers(handlers)
		snap.transWorkers += tw
		snap.transQueueUsed += tu
		snap.transQueueCap += tc
		snap.transStopTimeout += streamrunner.CountTranscodeStopTimeouts(handlers)
	}
}

func bytesToKB(v uint64) int64 {
	return int64(v / 1024)
}

func kbToMB(v int64) float64 {
	return float64(v) / 1024.0
}

func bytesToMB(v int64) float64 {
	return float64(v) / 1024.0 / 1024.0
}

func maybeTrimRuntimeMemory(s runtimeDiagSnapshot) {
	if s.pssAnonKB < runtimeTrimMinAnonKB {
		return
	}
	if s.stateReconnecting > 0 || s.stateStopping > 0 {
		return
	}
	if queuePct(s.hlsQueueUsed, s.hlsQueueCap) > runtimeTrimBusyQueuePct {
		return
	}
	if queuePct(s.transQueueUsed, s.transQueueCap) > runtimeTrimBusyQueuePct {
		return
	}

	runtimeTrimMu.Lock()
	now := time.Now()
	if !runtimeLastTrim.IsZero() && now.Sub(runtimeLastTrim) < runtimeTrimInterval {
		runtimeTrimMu.Unlock()
		return
	}
	runtimeLastTrim = now
	runtimeTrimMu.Unlock()

	if logging.Enabled(logging.LevelInfo) {
		logging.Infof("diag.memtrim: start pss_anon_mb=%.1f rss_mb=%.1f hls_q=%d/%d trans_q=%d/%d",
			kbToMB(s.pssAnonKB),
			kbToMB(s.rssKB),
			s.hlsQueueUsed, s.hlsQueueCap,
			s.transQueueUsed, s.transQueueCap,
		)
	}

	runtime.GC()
	debug.FreeOSMemory()
	trimProcessMemory()

	if logging.Enabled(logging.LevelInfo) {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		logging.Infof("diag.memtrim: done go_heap_alloc_mb=%.1f go_heap_released_mb=%.1f",
			kbToMB(bytesToKB(ms.HeapAlloc)),
			kbToMB(bytesToKB(ms.HeapReleased)),
		)
	}
}

func queuePct(used, cap int) int {
	if cap <= 0 {
		return 0
	}
	if used <= 0 {
		return 0
	}
	return (used * 100) / cap
}
