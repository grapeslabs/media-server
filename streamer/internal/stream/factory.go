package stream

import (
	"strings"
	"sync"
	"time"
	"videostream/internal/logging"

	"videostream/internal/config"
	"videostream/internal/hlsbitrate"
	"videostream/internal/rtsp"

	"github.com/bluenviron/gortsplib/v5"
)

var GlobalFactory *StreamFactory

// manages the lifecycle of StreamRunners and the RTSP server.
type StreamFactory struct {
	server                *gortsplib.Server
	handler               *rtsp.ServerHandler
	done                  chan struct{}
	handlers              []StreamHandler
	hlsDurabilitySyncMode string
	wg                    sync.WaitGroup
	mu                    sync.Mutex
	runners               map[string]*StreamRunner
	allRunners            map[string]map[*StreamRunner]struct{}
	uidLocks              map[string]*streamUIDLock
}

type streamUIDLock struct {
	mu   sync.Mutex
	refs int
}

// initializes and starts the global stream factory.
func NewStreamFactory(cfg *config.Config, done chan struct{}, handlers []StreamHandler) (*StreamFactory, error) {
	handler := &rtsp.ServerHandler{}
	writeQueueSize := cfg.RTSPWriteQueueSize
	server := &gortsplib.Server{
		Handler:        handler,
		RTSPAddress:    cfg.RTSPAddress,
		WriteQueueSize: writeQueueSize,
	}

	if err := server.Start(); err != nil {
		return nil, err
	}

	f := &StreamFactory{
		server:                server,
		handler:               handler,
		done:                  done,
		handlers:              handlers,
		hlsDurabilitySyncMode: strings.ToLower(strings.TrimSpace(cfg.HLSDurabilitySyncMode)),
		runners:               make(map[string]*StreamRunner),
		allRunners:            make(map[string]map[*StreamRunner]struct{}),
		uidLocks:              make(map[string]*streamUIDLock),
	}
	if f.hlsDurabilitySyncMode == "" {
		f.hlsDurabilitySyncMode = config.HLSDurabilitySyncModeAlways
	}

	GlobalFactory = f
	return f, nil
}

func (f *StreamFactory) acquireUIDLock(uid string) func() {
	f.mu.Lock()
	l := f.uidLocks[uid]
	if l == nil {
		l = &streamUIDLock{}
		f.uidLocks[uid] = l
	}
	l.refs++
	f.mu.Unlock()

	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		f.mu.Lock()
		l.refs--
		if l.refs <= 0 {
			delete(f.uidLocks, uid)
		}
		f.mu.Unlock()
	}
}

func (f *StreamFactory) applyRuntimeStreamDefaults(sc *config.StreamConfig) *config.StreamConfig {
	if sc == nil {
		return nil
	}
	scCopy := config.NormalizedRuntimeStreamConfig(*sc)
	mode := strings.ToLower(strings.TrimSpace(f.hlsDurabilitySyncMode))
	if mode == "" {
		mode = config.HLSDurabilitySyncModeAlways
	}
	// Durability mode is server-level policy: apply it uniformly to every
	// runtime stream start, including API add/update snapshots and restarts.
	scCopy.HLSDurabilitySyncMode = mode
	return &scCopy
}

// starts a new stream or replaces an existing one by its UID.
func (f *StreamFactory) StartOrReplace(sc *config.StreamConfig) error {
	if f == nil || sc == nil {
		return nil
	}
	sc = f.applyRuntimeStreamDefaults(sc)

	releaseUID := f.acquireUIDLock(sc.StreamUID)
	defer releaseUID()

	if sc.StreamUID != "" {
		hlsbitrate.ResetBitrate(sc.StreamUID)
	}

	if !sc.EnableHLS && !sc.EnableRTSP {
		logging.Debugf("stream uid:%s disabled - skipped", sc.StreamUID)
		return nil
	}

	doneChan := make(chan struct{})
	runner, err := NewStreamRunner(sc, f.server, f.handler, doneChan)
	if err != nil {
		return err
	}

	var originalBranch []StreamHandler
	var transcodeBranch []StreamHandler

	needTranscodeRTSP := sc.EnableRTSP && sc.TranscodeMountPath != "" && (sc.TranscodeVideoCodec != "" || sc.TranscodeAudioCodec != "")
	needTranscodeBranch := sc.EnableHLS || needTranscodeRTSP

	if needTranscodeBranch {
		next := []StreamHandler{}
		if sc.EnableHLS {
			next = append(next, &DefaultHandler{})
		}
		if needTranscodeRTSP {
			next = append(next, &RTSPHandler{IsTranscode: true})
		}

		th, err := NewTranscodeHandlerForRunner(sc, next)
		if err != nil {
			logging.Warnf("failed to create transcode handler for uid:%s: %v - continuing without transcode", sc.StreamUID, err)
		} else {
			transcodeBranch = append(transcodeBranch, th)
			hasConfiguredCodecTranscode := strings.TrimSpace(sc.TranscodeVideoCodec) != "" || strings.TrimSpace(sc.TranscodeAudioCodec) != ""
			if hasConfiguredCodecTranscode || needTranscodeRTSP {
				logging.Infof("transcode pipeline enabled for uid:%s (hls:%t rtsp_transcode:%t codecs:v=%s a=%s)",
					sc.StreamUID, sc.EnableHLS, needTranscodeRTSP, sc.TranscodeVideoCodec, sc.TranscodeAudioCodec)
			} else {
				logging.Infof("hls packet pipeline enabled for uid:%s (passthrough mode, codecs not transcoded)", sc.StreamUID)
			}
		}
	}

	if sc.EnableHLS && len(transcodeBranch) == 0 {
		originalBranch = append(originalBranch, &DefaultHandler{})
	}
	if sc.EnableRTSP && sc.MountPath != "" {
		originalBranch = append(originalBranch, &RTSPHandler{IsTranscode: false})
	}

	var mainHandlers []StreamHandler
	if len(originalBranch) > 0 {
		mainHandlers = append(mainHandlers, NewCompositeHandler(originalBranch))
	}
	if len(transcodeBranch) > 0 {
		mainHandlers = append(mainHandlers, NewCompositeHandler(transcodeBranch))
	}

	var runnerHandlers []StreamHandler
	if len(mainHandlers) > 1 {
		runnerHandlers = []StreamHandler{NewCompositeHandler(mainHandlers)}
	} else if len(mainHandlers) == 1 {
		runnerHandlers = mainHandlers
	}

	runner.Handlers = runnerHandlers

	f.mu.Lock()
	old := f.runners[sc.StreamUID]
	f.runners[sc.StreamUID] = runner
	if f.allRunners[sc.StreamUID] == nil {
		f.allRunners[sc.StreamUID] = make(map[*StreamRunner]struct{})
	}
	f.allRunners[sc.StreamUID][runner] = struct{}{}
	f.mu.Unlock()

	f.wg.Add(1)
	go func(uid string, r *StreamRunner) {
		defer f.wg.Done()
		_ = r.Run()
		r.CloseArchiveResources()

		select {
		case <-r.Finished:
		default:
			close(r.Finished)
		}

		f.mu.Lock()
		defer f.mu.Unlock()
		if set, ok := f.allRunners[uid]; ok {
			delete(set, r)
			if len(set) == 0 {
				delete(f.allRunners, uid)
			}
		}
		if f.runners[uid] == r {
			delete(f.runners, uid)
			logging.Infof("stream uid:%s stopped and removed", uid)
		}
	}(sc.StreamUID, runner)

	if old != nil && old != runner {
		logging.Infof("replacing stream uid:%s", sc.StreamUID)
		select {
		case <-old.Done:
		default:
			close(old.Done)
		}
	}

	if sc.EnableRTSP && sc.MountPath != "" {
		logging.Infof("stream uid:%s started at mount: /%s transcode_mount: /%s", sc.StreamUID, sc.MountPath, sc.TranscodeMountPath)
	} else {
		logging.Infof("stream uid:%s started (hls:%t rtsp:%t)", sc.StreamUID, sc.EnableHLS, sc.EnableRTSP)
	}
	return nil
}

// IsRunnerActive reports whether a runner for uid is still registered.
func (f *StreamFactory) IsRunnerActive(uid string) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	set, exists := f.allRunners[uid]
	return exists && len(set) > 0
}

// stops and removes a stream runner and its associated resources.
// returns true when runner is fully stopped (or already absent), false on timeout.
func (f *StreamFactory) RemoveCompletely(uid string) bool {
	if f == nil {
		return true
	}
	releaseUID := f.acquireUIDLock(uid)
	defer releaseUID()

	f.mu.Lock()
	set, exists := f.allRunners[uid]
	if !exists || len(set) == 0 {
		f.mu.Unlock()
		return true
	}
	runners := make([]*StreamRunner, 0, len(set))
	for r := range set {
		runners = append(runners, r)
	}
	finished := make([]<-chan struct{}, 0, len(runners))
	for _, runner := range runners {
		select {
		case <-runner.Done:
		default:
			close(runner.Done)
		}
		finished = append(finished, runner.Finished)
	}
	f.mu.Unlock()

	const waitTimeout = 15 * time.Second
	deadline := time.Now().Add(waitTimeout)
	for _, ch := range finished {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			logging.Warnf("RemoveCompletely: timeout waiting for runner %s to finish (%s); will wait asynchronously", uid, waitTimeout)
			return false
		}
		select {
		case <-ch:
		case <-time.After(remaining):
			logging.Warnf("RemoveCompletely: timeout waiting for runner %s to finish (%s); will wait asynchronously", uid, waitTimeout)
			return false
		}
	}
	return true
}

// starts all streams defined in the provided configuration.
func (f *StreamFactory) StartAll(cfg *config.Config) {
	streams := snapshotStartAllStreams(cfg)
	if f == nil || len(streams) == 0 {
		return
	}

	const maxStartWorkers = 4
	workers := maxStartWorkers
	if len(streams) < workers {
		workers = len(streams)
	}

	jobs := make(chan config.StreamConfig)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for sc := range jobs {
				if err := f.StartOrReplace(&sc); err != nil {
					logging.Errorf("failed to start configured stream %s: %v", sc.StreamUID, err)
				}
			}
		}()
	}

	for i := range streams {
		jobs <- streams[i]
	}
	close(jobs)
	wg.Wait()
}

func snapshotStartAllStreams(cfg *config.Config) []config.StreamConfig {
	if cfg == nil || len(cfg.Streams) == 0 {
		return nil
	}
	streams := make([]config.StreamConfig, len(cfg.Streams))
	copy(streams, cfg.Streams)
	return streams
}

// gracefully stops all runners and the RTSP server.
func (f *StreamFactory) Shutdown() {
	f.ShutdownWithTimeout(5 * time.Second)
}

// gracefully stops all runners and the RTSP server with a bounded wait.
func (f *StreamFactory) ShutdownWithTimeout(timeout time.Duration) {
	logging.Info("shutting down RTSP server...")

	select {
	case <-f.done:
	default:
		close(f.done)
	}

	f.mu.Lock()
	seen := make(map[*StreamRunner]struct{})
	for _, set := range f.allRunners {
		for r := range set {
			seen[r] = struct{}{}
		}
	}
	for _, r := range f.runners {
		seen[r] = struct{}{}
	}
	for r := range seen {
		select {
		case <-r.Done:
		default:
			close(r.Done)
		}
	}
	f.mu.Unlock()

	if f.server != nil {
		f.server.Close()
	}

	if timeout <= 0 {
		logging.Info("shutdown complete")
		return
	}

	done := make(chan struct{})
	go func() {
		f.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		logging.Info("shutdown complete")
	case <-time.After(timeout):
		logging.Warnf("shutdown timed out after %s; exiting with active runners", timeout)
	}
}
