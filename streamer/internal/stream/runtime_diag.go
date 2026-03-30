package stream

import (
	"bufio"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"videostream/internal/logging"
)

const (
	runtimeDiagInterval = 30 * time.Second
	runtimeDiagWarmup   = 10 * time.Second
	runtimeTrimInterval = 10 * time.Minute
	// Trigger process trim only when native anon memory is already significant.
	runtimeTrimMinAnonKB = 1024 * 1024 // 1 GiB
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
	hlsQueueUsed     int
	hlsQueueCap      int
	transWorkers     int
	transQueueUsed   int
	transQueueCap    int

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
			gorDelta := 0
			if hasPrev {
				rssDeltaMB = kbToMB(snap.rssKB - prev.rssKB)
				heapAllocDeltaMB = kbToMB(snap.heapAllocKB - prev.heapAllocKB)
				gorDelta = snap.goroutines - prev.goroutines
			}

			logging.Debugf(
				"diag.runtime rss_mb=%.1f rss_delta_mb=%+.1f pss_anon_mb=%.1f private_dirty_mb=%.1f anon_huge_mb=%.1f swap_mb=%.1f threads=%d fds=%d "+
					"cgroup_current_mb=%.1f cgroup_anon_mb=%.1f cgroup_file_mb=%.1f cgroup_shmem_mb=%.1f cgroup_slab_mb=%.1f "+
					"go_heap_alloc_mb=%.1f go_heap_inuse_mb=%.1f go_heap_idle_mb=%.1f go_heap_released_mb=%.1f go_stack_inuse_mb=%.1f go_sys_mb=%.1f "+
					"go_heap_alloc_delta_mb=%+.1f gc=%d goroutines=%d gor_delta=%+d cgo_calls=%d "+
					"runners=%d stream_states=%d hls_q=%d/%d trans_workers=%d trans_q=%d/%d states={run:%d rec:%d stop:%d recv:%d other:%d}",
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
				snap.hlsQueueUsed,
				snap.hlsQueueCap,
				snap.transWorkers,
				snap.transQueueUsed,
				snap.transQueueCap,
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

		tw, tu, tc := countTranscodeWorkers(r.Handlers)
		snap.transWorkers += tw
		snap.transQueueUsed += tu
		snap.transQueueCap += tc
	}
}

func countTranscodeWorkers(handlers []StreamHandler) (workers int, queueUsed int, queueCap int) {
	for _, h := range handlers {
		switch hh := h.(type) {
		case *TranscodeHandler:
			hh.mu.Lock()
			workers += len(hh.workers)
			for _, w := range hh.workers {
				if w == nil {
					continue
				}
				queueUsed += len(w.ch)
				queueCap += cap(w.ch)
			}
			hh.mu.Unlock()
		case *CompositeHandler:
			w, u, c := countTranscodeWorkers(hh.handlers)
			workers += w
			queueUsed += u
			queueCap += c
		}
	}
	return workers, queueUsed, queueCap
}

func readProcKeyValueMap(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make(map[string]string)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		out[key] = val
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseKBField(raw string) int64 {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func parseIntField(raw string) int {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0
	}
	v, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0
	}
	return v
}

func countOpenFDs() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0
	}
	return len(entries)
}

func readCgroupMemoryStatsKB() (currentKB, anonKB, fileKB, shmemKB, slabKB int64) {
	cgPath := readSelfCgroupPath()
	if cgPath == "" {
		return 0, 0, 0, 0, 0
	}

	memCurrentPath := "/sys/fs/cgroup" + cgPath + "/memory.current"
	memStatPath := "/sys/fs/cgroup" + cgPath + "/memory.stat"

	if b, err := os.ReadFile(memCurrentPath); err == nil {
		if v, errParse := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); errParse == nil {
			currentKB = v / 1024
		}
	}

	if m, err := readProcSpaceKVMap(memStatPath); err == nil {
		anonKB = m["anon"] / 1024
		fileKB = m["file"] / 1024
		shmemKB = m["shmem"] / 1024
		slabKB = m["slab"] / 1024
	}

	return currentKB, anonKB, fileKB, shmemKB, slabKB
}

func readSelfCgroupPath() string {
	f, err := os.Open("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		// cgroup v2 unified hierarchy
		if parts[0] == "0" {
			p := strings.TrimSpace(parts[2])
			if p == "" || p == "/" {
				return ""
			}
			return p
		}
	}
	return ""
}

func readProcSpaceKVMap(path string) (map[string]int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make(map[string]int64)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		out[fields[0]] = v
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func bytesToKB(v uint64) int64 {
	return int64(v / 1024)
}

func kbToMB(v int64) float64 {
	return float64(v) / 1024.0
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
