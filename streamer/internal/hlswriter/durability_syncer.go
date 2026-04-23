package hlswriter

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"videostream/internal/config"
	"videostream/internal/logging"
)

const (
	durabilityBatchSyncInterval  = 2 * time.Second
	durabilityBatchQueueLimit    = 4096
	durabilityBatchFlushMaxPaths = 1024
)

type DurabilitySink interface {
	Enqueue(finalPath string)
	StopAndFlush()
}

type DurabilitySyncer struct {
	streamUID string
	outputDir string
	queue     chan string
	stopCh    chan struct{}
	doneCh    chan struct{}
	stopOnce  sync.Once
	dropped   atomic.Int64
}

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
	outputDir := strings.TrimSpace(sc.OutputDir)
	if outputDir == "" {
		return nil
	}
	ds := &DurabilitySyncer{
		streamUID: strings.TrimSpace(sc.StreamUID),
		outputDir: outputDir,
		queue:     make(chan string, durabilityBatchQueueLimit),
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}
	go ds.run()
	return ds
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
	cleanPath := filepath.Clean(strings.TrimSpace(finalPath))
	if cleanPath == "" || cleanPath == "." {
		return
	}
	select {
	case d.queue <- cleanPath:
	default:
		dropped := d.dropped.Add(1)
		if dropped == 1 || dropped%128 == 0 {
			logging.Warnf("hls.durability.batch_queue_drop uid=%s dropped=%d limit=%d", d.streamUID, dropped, cap(d.queue))
		}
	}
}

func (d *DurabilitySyncer) StopAndFlush() {
	if d == nil {
		return
	}
	d.stopOnce.Do(func() {
		close(d.stopCh)
		<-d.doneCh
	})
}

func (d *DurabilitySyncer) run() {
	ticker := time.NewTicker(durabilityBatchSyncInterval)
	defer ticker.Stop()
	defer close(d.doneCh)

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
		if err := syncBatchDurability(d.outputDir, paths); err != nil {
			logging.Warnf("hls.durability.batch_flush_failed uid=%s paths=%d err=%v", d.streamUID, len(paths), err)
		}
	}

	for {
		select {
		case p := <-d.queue:
			pending[p] = struct{}{}
			if len(pending) >= durabilityBatchFlushMaxPaths {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-d.stopCh:
			for {
				select {
				case p := <-d.queue:
					pending[p] = struct{}{}
				default:
					flush()
					return
				}
			}
		}
	}
}

func syncBatchDurability(outputDir string, paths []string) error {
	if outputDir != "" {
		if err := syncFS(outputDir); err == nil {
			return nil
		}
	}
	return syncBatchDurabilityFallback(paths)
}

func syncFS(outputDir string) error {
	f, err := os.Open(outputDir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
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
