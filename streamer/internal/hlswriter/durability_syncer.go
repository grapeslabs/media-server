package hlswriter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"videostream/internal/config"
	"videostream/internal/logging"

	"golang.org/x/sys/unix"
)

const (
	durabilityBatchSyncInterval  = 2 * time.Second
	durabilityBatchQueueLimit    = 16384
	durabilityBatchFlushMaxPaths = 8192
)

type DurabilitySink interface {
	Enqueue(finalPath string)
	StopAndFlush()
}

type DurabilitySyncer struct {
	streamUID  string
	dispatcher *durabilityBatchDispatcher
	stopOnce   sync.Once
	stopped    atomic.Bool
	dropped    atomic.Int64
}

type durabilityEvent struct {
	path    string
	barrier chan struct{}
}

type durabilityFlushGroup struct {
	key      string
	syncPath string
	paths    []string
}

type durabilityBatchDispatcher struct {
	queue chan durabilityEvent
}

var (
	durabilityDispatcherOnce sync.Once
	durabilityDispatcher     *durabilityBatchDispatcher
)

var (
	syncFilesystemPath = syncFilesystem
	syncBatchFallback  = syncBatchDurabilityFallback
)

func NewDurabilitySyncer(sc *config.StreamConfig) DurabilitySink {
	if sc == nil {
		return nil
	}
	mode := strings.ToLower(strings.TrimSpace(sc.HLSDurabilitySyncMode))
	if mode == "" {
		mode = config.HLSDurabilitySyncModeAlways
	}
	if mode != config.HLSDurabilitySyncModeBatch {
		return nil
	}
	if strings.TrimSpace(sc.OutputDir) == "" {
		return nil
	}
	return &DurabilitySyncer{
		streamUID:  strings.TrimSpace(sc.StreamUID),
		dispatcher: getDurabilityBatchDispatcher(),
	}
}

func StopDurabilitySync(state *SegmentState) {
	if state == nil || state.DurabilitySync == nil {
		return
	}
	state.DurabilitySync.StopAndFlush()
	state.DurabilitySync = nil
}

func (d *DurabilitySyncer) Enqueue(finalPath string) {
	if d == nil {
		return
	}
	if d.stopped.Load() {
		return
	}
	cleanPath := filepath.Clean(strings.TrimSpace(finalPath))
	if cleanPath == "" || cleanPath == "." {
		return
	}
	recordBatchEnqueue()
	if d.dispatcher.enqueuePath(cleanPath) {
		return
	}

	dropped := d.dropped.Add(1)
	recordBatchQueueDrop(1)
	if dropped == 1 || dropped%128 == 0 {
		logging.Warnf("hls.durability.batch_queue_drop uid=%s dropped=%d limit=%d", d.streamUID, dropped, durabilityBatchQueueLimit)
	}
}

func (d *DurabilitySyncer) StopAndFlush() {
	if d == nil {
		return
	}
	d.stopOnce.Do(func() {
		d.stopped.Store(true)
		if d.dispatcher != nil {
			d.dispatcher.flushBarrier()
		}
	})
}

func getDurabilityBatchDispatcher() *durabilityBatchDispatcher {
	durabilityDispatcherOnce.Do(func() {
		durabilityDispatcher = &durabilityBatchDispatcher{
			queue: make(chan durabilityEvent, durabilityBatchQueueLimit),
		}
		go durabilityDispatcher.run()
	})
	return durabilityDispatcher
}

func (d *durabilityBatchDispatcher) enqueuePath(path string) bool {
	if d == nil {
		return false
	}
	select {
	case d.queue <- durabilityEvent{path: path}:
		return true
	default:
		return false
	}
}

func (d *durabilityBatchDispatcher) flushBarrier() {
	if d == nil {
		return
	}
	done := make(chan struct{})
	d.queue <- durabilityEvent{barrier: done}
	<-done
}

func (d *durabilityBatchDispatcher) run() {
	ticker := time.NewTicker(durabilityBatchSyncInterval)
	defer ticker.Stop()

	pending := make(map[string]struct{}, durabilityBatchFlushMaxPaths)
	flush := func() {
		if len(pending) == 0 {
			return
		}
		paths := make([]string, 0, len(pending))
		for p := range pending {
			paths = append(paths, p)
		}
		clear(pending)
		flushDurabilityPaths(paths)
	}

	for {
		select {
		case ev := <-d.queue:
			if ev.barrier != nil {
				flush()
				close(ev.barrier)
				continue
			}
			if ev.path == "" {
				continue
			}
			pending[ev.path] = struct{}{}
			if len(pending) >= durabilityBatchFlushMaxPaths {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func flushDurabilityPaths(paths []string) {
	groups := buildDurabilityFlushGroups(paths)
	for _, g := range groups {
		err := syncFilesystemPath(g.syncPath)
		if err != nil {
			recordBatchFallback()
			err = syncBatchFallback(g.paths)
		}
		recordBatchFlush(len(g.paths), err)
		if err != nil {
			logging.Warnf("hls.durability.batch_flush_failed group=%s paths=%d err=%v", g.key, len(g.paths), err)
		}
	}
}

func buildDurabilityFlushGroups(paths []string) []durabilityFlushGroup {
	if len(paths) == 0 {
		return nil
	}

	grouped := make(map[string]*durabilityFlushGroup)
	for _, raw := range paths {
		cleanPath := filepath.Clean(strings.TrimSpace(raw))
		if cleanPath == "" || cleanPath == "." {
			continue
		}
		key, syncPath := durabilityGroupKey(cleanPath)
		group := grouped[key]
		if group == nil {
			group = &durabilityFlushGroup{key: key, syncPath: syncPath}
			grouped[key] = group
		}
		group.paths = append(group.paths, cleanPath)
	}

	out := make([]durabilityFlushGroup, 0, len(grouped))
	for _, group := range grouped {
		out = append(out, *group)
	}
	return out
}

func durabilityGroupKey(path string) (key, syncPath string) {
	syncPath = filepath.Dir(path)
	if syncPath == "" || syncPath == "." {
		syncPath = path
	}

	info, err := os.Stat(syncPath)
	if err != nil {
		return "path:" + syncPath, syncPath
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("dev:%d", stat.Dev), syncPath
	}
	return "path:" + syncPath, syncPath
}

func syncFilesystem(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	if err := unix.Syncfs(int(f.Fd())); err == nil {
		return nil
	} else {
		if err == unix.ENOSYS || err == unix.EINVAL {
			return f.Sync()
		}
		return err
	}
}

func syncBatchDurabilityFallback(paths []string) error {
	if len(paths) == 0 {
		return nil
	}

	var firstErr error
	dirs := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		cleanPath := filepath.Clean(strings.TrimSpace(p))
		if cleanPath == "" || cleanPath == "." {
			continue
		}
		if err := syncPath(cleanPath); err != nil && firstErr == nil {
			firstErr = err
		}
		dir := filepath.Dir(cleanPath)
		if dir != "" && dir != "." {
			dirs[dir] = struct{}{}
		}
	}

	for dir := range dirs {
		if err := syncPath(dir); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	return firstErr
}

func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return nil
}
