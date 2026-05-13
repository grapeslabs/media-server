package offload

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
	"videostream/internal/logging"
)

const defaultLeaseTTL = 10 * time.Minute
const storageObjectStateActive = "active"
const maxClaimBatchPerStream = 8
const minLeaseHeartbeatInterval = 50 * time.Millisecond
const maxLeaseHeartbeatInterval = 30 * time.Second

var dispatcherLeaseCounter uint64

type Dispatcher struct {
	workerCount     int
	pendingLimit    int
	sweepInterval   time.Duration
	summaryInterval time.Duration
	now             func() time.Time
	leaseOwner      string
	leaseTTL        time.Duration
	acquireStore    func(outputDir string) (ArchiveIndexStore, error)
	releaseStore    func(outputDir string) error
	backends        map[string]archivestorage.WritableBackend
	backendSlots    map[string]chan struct{}

	mu       sync.Mutex
	streams  map[string]streamRegistration
	schedule map[string]*streamScheduleState
	started  bool
	pending  map[string]SegmentEnqueuedEvent

	notifyCh chan SegmentEnqueuedEvent
	signalCh chan struct{}
	workCh   chan string
	doneCh   chan workerDoneEvent
	stopCh   chan struct{}

	stopOnce sync.Once
	runWG    sync.WaitGroup
	stopDone sync.Once

	statsMu       sync.Mutex
	intervalStats map[string]backendIntervalStats
}

type backendIntervalStats struct {
	Completed int
	Failed    int
}

type workerDoneEvent struct {
	key     string
	requeue bool
}

type leaseHeartbeat struct {
	stopCh chan struct{}
	doneCh chan struct{}
	stale  atomic.Bool
}

func NewDispatcher(backends []archivestorage.WritableBackend, opts DispatcherOptions) (*Dispatcher, error) {
	workerCount := opts.WorkerCount
	if workerCount <= 0 {
		workerCount = defaultWorkerCount
	}
	pendingLimit := opts.PendingLimit
	if pendingLimit <= 0 {
		pendingLimit = defaultPendingBatch
	}
	eventQueue := opts.EventQueue
	if eventQueue <= 0 {
		eventQueue = defaultEventQueueCap
	}
	sweepInterval := opts.SweepInterval
	if sweepInterval <= 0 {
		sweepInterval = defaultSweepInterval
	}
	summaryInterval := opts.SummaryInterval
	if summaryInterval <= 0 {
		summaryInterval = defaultSummaryInterval
	}

	acquireStore := opts.AcquireStore
	if acquireStore == nil {
		acquireStore = func(outputDir string) (ArchiveIndexStore, error) {
			return archiveindex.Acquire(outputDir)
		}
	}
	releaseStore := opts.ReleaseStore
	if releaseStore == nil {
		releaseStore = archiveindex.Release
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	leaseOwner := strings.TrimSpace(opts.LeaseOwner)
	if leaseOwner == "" {
		leaseOwner = defaultDispatcherLeaseOwner(now)
	}
	leaseTTL := opts.LeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = defaultLeaseTTL
	}

	resolvedBackends := make(map[string]archivestorage.WritableBackend, len(backends))
	for i := range backends {
		backend := backends[i]
		if backend == nil {
			continue
		}
		name := strings.TrimSpace(backend.Name())
		if name == "" {
			continue
		}
		if _, exists := resolvedBackends[name]; exists {
			continue
		}
		resolvedBackends[name] = backend
	}
	backendSlots := make(map[string]chan struct{}, len(opts.BackendConcurrency))
	for name, limit := range opts.BackendConcurrency {
		name = strings.TrimSpace(name)
		if name == "" || limit <= 0 {
			continue
		}
		backendSlots[name] = make(chan struct{}, limit)
	}

	return &Dispatcher{
		workerCount:     workerCount,
		pendingLimit:    pendingLimit,
		sweepInterval:   sweepInterval,
		summaryInterval: summaryInterval,
		now:             now,
		leaseOwner:      leaseOwner,
		leaseTTL:        leaseTTL,
		acquireStore:    acquireStore,
		releaseStore:    releaseStore,
		backends:        resolvedBackends,
		backendSlots:    backendSlots,
		streams:         make(map[string]streamRegistration),
		schedule:        make(map[string]*streamScheduleState),
		pending:         make(map[string]SegmentEnqueuedEvent),
		notifyCh:        make(chan SegmentEnqueuedEvent, eventQueue),
		signalCh:        make(chan struct{}, 1),
		workCh:          make(chan string, workerCount),
		doneCh:          make(chan workerDoneEvent, workerCount),
		stopCh:          make(chan struct{}),
		intervalStats:   make(map[string]backendIntervalStats),
	}, nil
}

func WorkerCountFromStorageBackends(backends []config.StorageBackendConfig) int {
	return workerCountFromStorageBackends(backends)
}

func (d *Dispatcher) RegisterStreams(streams []config.StreamConfig) {
	for i := range streams {
		d.RegisterStream(streams[i])
	}
}

func (d *Dispatcher) RegisterStream(sc config.StreamConfig) {
	if d == nil {
		return
	}
	sc = config.NormalizedRuntimeStreamConfig(sc)
	streamUID := sc.StreamUID
	outputDir := sc.OutputDir
	targetBackend := sc.ArchiveOffloadBackend
	if streamUID == "" || outputDir == "" {
		return
	}

	key := streamKey(streamUID, outputDir)
	d.mu.Lock()
	defer d.mu.Unlock()
	if targetBackend == "" {
		delete(d.streams, key)
		delete(d.schedule, key)
		delete(d.pending, key)
		return
	}

	d.streams[key] = streamRegistration{config: sc}
	if _, ok := d.schedule[key]; !ok {
		d.schedule[key] = &streamScheduleState{}
	}
}

func (d *Dispatcher) UnregisterStream(streamUID string, outputDir string) {
	if d == nil {
		return
	}
	key := streamKey(streamUID, outputDir)
	if key == "\n" {
		return
	}
	d.mu.Lock()
	delete(d.streams, key)
	delete(d.schedule, key)
	delete(d.pending, key)
	d.mu.Unlock()
}

func (d *Dispatcher) Start() error {
	if d == nil {
		return fmt.Errorf("offload: dispatcher is nil")
	}

	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return nil
	}
	d.started = true
	d.mu.Unlock()

	d.runWG.Add(1)
	go d.runScheduler()
	for i := 0; i < d.workerCount; i++ {
		d.runWG.Add(1)
		go d.runWorker()
	}
	if d.summaryInterval > 0 {
		d.runWG.Add(1)
		go d.runSummary()
	}
	return nil
}

func (d *Dispatcher) Stop(timeout time.Duration) error {
	if d == nil {
		return nil
	}
	d.stopOnce.Do(func() {
		close(d.stopCh)
	})

	done := make(chan struct{})
	go func() {
		d.runWG.Wait()
		close(done)
	}()

	if timeout <= 0 {
		<-done
		d.finalizeStopped()
		return nil
	}
	select {
	case <-done:
		d.finalizeStopped()
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("offload: dispatcher graceful drain timed out after %s", timeout)
	}
}

func (d *Dispatcher) finalizeStopped() {
	if d == nil {
		return
	}
	d.stopDone.Do(func() {
		for backendName, slot := range d.backendSlots {
			if slot == nil {
				continue
			}
			close(slot)
			d.backendSlots[backendName] = nil
		}
	})
}

func (d *Dispatcher) NotifySegmentEnqueued(event SegmentEnqueuedEvent) {
	if d == nil {
		return
	}
	event.StreamUID = strings.TrimSpace(event.StreamUID)
	event.OutputDir = strings.TrimSpace(event.OutputDir)
	event.TargetBackend = strings.TrimSpace(event.TargetBackend)
	if event.StreamUID == "" || event.OutputDir == "" {
		return
	}
	key := streamKey(event.StreamUID, event.OutputDir)

	d.mu.Lock()
	if existing, ok := d.pending[key]; ok && strings.TrimSpace(event.TargetBackend) == "" {
		event.TargetBackend = existing.TargetBackend
	}
	d.pending[key] = event
	d.mu.Unlock()

	d.signalScheduler()
}

func (d *Dispatcher) signalScheduler() {
	select {
	case <-d.stopCh:
		return
	case d.signalCh <- struct{}{}:
		return
	default:
		return
	}
}

func (d *Dispatcher) runScheduler() {
	defer d.runWG.Done()
	defer close(d.workCh)

	queue := make([]string, 0)
	d.enqueueAllStreams(&queue)

	var sweepTicker *time.Ticker
	if d.sweepInterval > 0 {
		sweepTicker = time.NewTicker(d.sweepInterval)
		defer sweepTicker.Stop()
	}
	var sweepCh <-chan time.Time
	if sweepTicker != nil {
		sweepCh = sweepTicker.C
	}

	for {
		select {
		case <-d.stopCh:
			return
		default:
		}
		d.dispatchQueued(&queue)
		select {
		case <-d.stopCh:
			return
		case event := <-d.notifyCh:
			d.enqueueStream(event, &queue)
		case <-d.signalCh:
			d.flushPending(&queue)
		case <-sweepCh:
			d.enqueueAllStreams(&queue)
		case done := <-d.doneCh:
			d.mu.Lock()
			if state, ok := d.schedule[done.key]; ok {
				state.running = false
			}
			if done.requeue {
				d.enqueueStreamKeyLocked(done.key, "", &queue)
			}
			d.mu.Unlock()
		}
	}
}

func (d *Dispatcher) flushPending(queue *[]string) {
	d.mu.Lock()
	if len(d.pending) == 0 {
		d.mu.Unlock()
		return
	}
	keys := make([]string, 0, len(d.pending))
	for key := range d.pending {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	pending := d.pending
	d.pending = make(map[string]SegmentEnqueuedEvent, len(pending))
	for _, key := range keys {
		event := pending[key]
		d.enqueueStreamKeyLocked(key, event.TargetBackend, queue)
	}
	d.mu.Unlock()
}

func (d *Dispatcher) enqueueStream(event SegmentEnqueuedEvent, queue *[]string) {
	key := streamKey(event.StreamUID, event.OutputDir)
	d.enqueueStreamKey(key, event.TargetBackend, queue)
}

func (d *Dispatcher) enqueueAllStreams(queue *[]string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	for key := range d.streams {
		d.enqueueStreamKeyLocked(key, "", queue)
	}
}

func (d *Dispatcher) enqueueStreamKey(key string, targetBackend string, queue *[]string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enqueueStreamKeyLocked(key, targetBackend, queue)
}

func (d *Dispatcher) enqueueStreamKeyLocked(key string, targetBackend string, queue *[]string) {
	registration, ok := d.streams[key]
	if !ok {
		return
	}
	if registration.config.ArchiveOffloadBackend == "" {
		return
	}
	if targetBackend != "" && targetBackend != registration.config.ArchiveOffloadBackend {
		return
	}

	state, ok := d.schedule[key]
	if !ok {
		state = &streamScheduleState{}
		d.schedule[key] = state
	}
	if state.queued || state.running {
		return
	}
	state.queued = true
	*queue = append(*queue, key)
}

func (d *Dispatcher) dispatchQueued(queue *[]string) {
	for len(*queue) > 0 {
		key := (*queue)[0]
		select {
		case <-d.stopCh:
			return
		default:
		}
		select {
		case d.workCh <- key:
			*queue = (*queue)[1:]
			d.mu.Lock()
			if state, ok := d.schedule[key]; ok {
				state.queued = false
				state.running = true
			}
			d.mu.Unlock()
		default:
			return
		}
	}
}

func (d *Dispatcher) runWorker() {
	defer d.runWG.Done()
	for key := range d.workCh {
		requeue := d.executeStream(key)
		select {
		case d.doneCh <- workerDoneEvent{key: key, requeue: requeue}:
		case <-d.stopCh:
			return
		}
	}
}

func (d *Dispatcher) runSummary() {
	defer d.runWG.Done()

	ticker := time.NewTicker(d.summaryInterval)
	defer ticker.Stop()

	for {
		select {
		case <-d.stopCh:
			return
		case <-ticker.C:
			d.emitSummary()
		}
	}
}

func (d *Dispatcher) executeStream(key string) bool {
	if d.isStopping() {
		return false
	}

	d.mu.Lock()
	registration, ok := d.streams[key]
	d.mu.Unlock()
	if !ok {
		return false
	}

	store, err := d.acquireStore(registration.config.OutputDir)
	if err != nil {
		logging.Warnf("offload.dispatcher.store_open_failed stream_uid=%s output_dir=%s err=%v",
			registration.config.StreamUID,
			registration.config.OutputDir,
			err,
		)
		return false
	}
	defer func() {
		_ = d.releaseStore(registration.config.OutputDir)
	}()

	now := d.now().UTC()
	processed := 0
	requeue := false
	for {
		if d.isStopping() {
			return false
		}

		claimLimit := d.claimBatchLimit(processed)
		if claimLimit <= 0 {
			break
		}

		now = d.now().UTC()
		jobs, claimErr := store.ClaimDueOffloadJobs(context.Background(), now, claimLimit, d.leaseOwner, d.leaseTTL)
		if claimErr != nil {
			logging.Warnf("offload.dispatcher.claim_due_failed stream_uid=%s output_dir=%s claim_limit=%d err=%v",
				registration.config.StreamUID,
				registration.config.OutputDir,
				claimLimit,
				claimErr,
			)
			return false
		}
		if len(jobs) == 0 {
			break
		}

		for i := range jobs {
			if d.isStopping() {
				return false
			}
			d.executeJob(store, registration.config, jobs[i])
			processed++
			if d.pendingLimit > 0 && processed >= d.pendingLimit {
				requeue = true
				break
			}
		}
		if d.pendingLimit > 0 && processed >= d.pendingLimit {
			break
		}
	}

	if d.isStopping() {
		return false
	}
	d.executeRetentionTransitions(store, registration.config, now)
	return requeue
}

func (d *Dispatcher) claimBatchLimit(processed int) int {
	limit := d.pendingLimit
	if limit <= 0 {
		limit = defaultPendingBatch
	}
	if processed >= limit {
		return 0
	}
	remaining := limit - processed
	if remaining > maxClaimBatchPerStream {
		return maxClaimBatchPerStream
	}
	return remaining
}

func (d *Dispatcher) executeJob(store ArchiveIndexStore, sc config.StreamConfig, job archiveindex.OffloadJobRecord) {
	if d.isStopping() {
		return
	}

	backendName := strings.TrimSpace(job.TargetBackend)
	if backendName == "" {
		backendName = strings.TrimSpace(sc.ArchiveOffloadBackend)
	}
	backend, ok := d.backends[backendName]
	if !ok {
		d.markJobFailure(store, sc, job, backendName, fmt.Errorf("offload backend %q is not registered", backendName))
		return
	}
	releaseSlot, acquired := d.acquireBackendSlot(backendName)
	if !acquired {
		return
	}
	defer releaseSlot()

	segment, err := store.FindSegmentByID(context.Background(), job.SegmentID)
	if err != nil {
		d.markJobFailure(store, sc, job, backendName, fmt.Errorf("resolve segment by id: %w", err))
		return
	}
	if segment == nil {
		d.markJobFailure(store, sc, job, backendName, fmt.Errorf("segment %d not found", job.SegmentID))
		return
	}
	objectKey, err := archivestorage.BuildRemoteObjectKey(sc.StreamUID, segment.RelativePath)
	if err != nil {
		d.markJobFailure(store, sc, job, backendName, fmt.Errorf("build remote object key: %w", err))
		return
	}

	localPath, err := archivestorage.ResolveLocalSegmentPath(sc.OutputDir, segment.RelativePath)
	if err != nil {
		d.markJobFailure(store, sc, job, backendName, fmt.Errorf("resolve local segment path: %w", err))
		return
	}

	reader, err := os.Open(localPath)
	if err != nil {
		d.markJobFailure(store, sc, job, backendName, fmt.Errorf("open local segment for upload: %w", err))
		return
	}
	defer reader.Close()
	sourceSize := segment.SizeBytes
	if sourceSize <= 0 {
		if info, statErr := reader.Stat(); statErr == nil {
			sourceSize = info.Size()
		}
	}

	ref := archivestorage.ObjectRef{
		BackendName:  backendName,
		ObjectKey:    objectKey,
		RelativePath: segment.RelativePath,
		SegmentID:    segment.ID,
	}
	heartbeat := d.startLeaseHeartbeat(store, sc, job)
	defer heartbeat.stop()

	putStat, err := backend.Put(&sc, ref, reader, archivestorage.PutMeta{ContentType: "video/MP2T"})
	if err != nil {
		d.markJobFailure(store, sc, job, backendName, fmt.Errorf("upload segment: %w", err))
		return
	}

	verifiedStat, err := backend.Stat(&sc, ref)
	if err != nil {
		d.markJobFailure(store, sc, job, backendName, fmt.Errorf("verify uploaded segment: %w", err))
		return
	}

	verifiedBackend := strings.TrimSpace(verifiedStat.BackendName)
	if verifiedBackend == "" {
		verifiedBackend = backendName
	}
	verifiedSize := verifiedStat.Size
	if verifiedSize < 0 {
		verifiedSize = 0
	}
	if verifiedSize == 0 {
		if putStat.Size > 0 {
			verifiedSize = putStat.Size
		} else if sourceSize > 0 {
			verifiedSize = sourceSize
		} else if segment.SizeBytes > 0 {
			verifiedSize = segment.SizeBytes
		}
	}
	if sourceSize > 0 && verifiedSize != sourceSize {
		d.markJobFailure(store, sc, job, backendName, archivestorage.Retryable(fmt.Errorf("verified remote size mismatch: source=%d remote=%d", sourceSize, verifiedSize)))
		return
	}
	if sourceSize <= 0 && verifiedSize <= 0 {
		d.markJobFailure(store, sc, job, backendName, archivestorage.Retryable(fmt.Errorf("verified remote size is unknown")))
		return
	}

	commitNow := d.now().UTC()
	err = store.CommitVerifiedOffload(context.Background(), archiveindex.CommitVerifiedOffloadInput{
		JobID:      job.ID,
		SegmentID:  segment.ID,
		LeaseOwner: strings.TrimSpace(job.LeaseOwner),
		LeaseToken: strings.TrimSpace(job.LeaseToken),
		Remote: archiveindex.VerifiedStorageObject{
			BackendName: verifiedBackend,
			ObjectKey:   objectKey,
			SizeBytes:   verifiedSize,
			Checksum:    strings.TrimSpace(verifiedStat.ETag),
			VerifiedAt:  commitNow,
		},
	})
	if err != nil {
		if errors.Is(err, archiveindex.ErrOffloadJobLeaseStale) {
			logging.Debugf("offload.dispatcher.commit_skipped_stale_lease stream_uid=%s output_dir=%s segment_id=%d backend=%s job_id=%d lease_owner=%s",
				sc.StreamUID,
				sc.OutputDir,
				job.SegmentID,
				backendName,
				job.ID,
				strings.TrimSpace(job.LeaseOwner),
			)
			d.reconcileCompletedUpload(store, sc, job, archiveindex.CommitVerifiedOffloadInput{
				JobID:     job.ID,
				SegmentID: segment.ID,
				Remote: archiveindex.VerifiedStorageObject{
					BackendName: verifiedBackend,
					ObjectKey:   objectKey,
					SizeBytes:   verifiedSize,
					Checksum:    strings.TrimSpace(verifiedStat.ETag),
					VerifiedAt:  commitNow,
				},
			})
			return
		}
		d.markJobFailure(store, sc, job, backendName, fmt.Errorf("commit verified offload state: %w", err))
		return
	}
	d.recordIntervalOutcome(verifiedBackend, true)
}

func (d *Dispatcher) reconcileCompletedUpload(store ArchiveIndexStore, sc config.StreamConfig, job archiveindex.OffloadJobRecord, in archiveindex.CommitVerifiedOffloadInput) {
	if store == nil {
		return
	}
	if in.JobID <= 0 || in.SegmentID <= 0 {
		return
	}
	in.LeaseOwner = ""
	in.LeaseToken = ""
	if err := store.CommitVerifiedOffload(context.Background(), in); err != nil {
		logging.Warnf("offload.dispatcher.reconcile_after_stale_lease_failed stream_uid=%s output_dir=%s segment_id=%d backend=%s job_id=%d err=%v",
			sc.StreamUID,
			sc.OutputDir,
			job.SegmentID,
			strings.TrimSpace(job.TargetBackend),
			job.ID,
			err,
		)
		return
	}
	logging.Infof("offload.dispatcher.reconcile_after_stale_lease_succeeded stream_uid=%s output_dir=%s segment_id=%d backend=%s job_id=%d",
		sc.StreamUID,
		sc.OutputDir,
		job.SegmentID,
		strings.TrimSpace(job.TargetBackend),
		job.ID,
	)
}

func (d *Dispatcher) leaseHeartbeatInterval() time.Duration {
	interval := d.leaseTTL / 3
	if interval < minLeaseHeartbeatInterval {
		interval = minLeaseHeartbeatInterval
	}
	if interval > maxLeaseHeartbeatInterval {
		interval = maxLeaseHeartbeatInterval
	}
	return interval
}

func (d *Dispatcher) startLeaseHeartbeat(store ArchiveIndexStore, sc config.StreamConfig, job archiveindex.OffloadJobRecord) *leaseHeartbeat {
	hb := &leaseHeartbeat{
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	leaseOwner := strings.TrimSpace(job.LeaseOwner)
	leaseToken := strings.TrimSpace(job.LeaseToken)
	if store == nil || leaseOwner == "" || leaseToken == "" || d.leaseTTL <= 0 {
		close(hb.doneCh)
		return hb
	}

	interval := d.leaseHeartbeatInterval()
	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		defer close(hb.doneCh)
		for {
			select {
			case <-hb.stopCh:
				return
			case <-d.stopCh:
				return
			case <-ticker.C:
				now := d.now().UTC()
				_, err := store.RenewOffloadJobLeaseOwned(context.Background(), job.ID, leaseOwner, leaseToken, now, d.leaseTTL)
				if err == nil {
					continue
				}
				if errors.Is(err, archiveindex.ErrOffloadJobLeaseStale) {
					hb.stale.Store(true)
					logging.Debugf("offload.dispatcher.lease_heartbeat_stale stream_uid=%s output_dir=%s segment_id=%d backend=%s job_id=%d",
						sc.StreamUID,
						sc.OutputDir,
						job.SegmentID,
						strings.TrimSpace(job.TargetBackend),
						job.ID,
					)
					return
				}
				logging.Warnf("offload.dispatcher.lease_heartbeat_failed stream_uid=%s output_dir=%s segment_id=%d backend=%s job_id=%d err=%v",
					sc.StreamUID,
					sc.OutputDir,
					job.SegmentID,
					strings.TrimSpace(job.TargetBackend),
					job.ID,
					err,
				)
			}
		}
	}()
	return hb
}

func (h *leaseHeartbeat) stop() {
	if h == nil {
		return
	}
	select {
	case <-h.doneCh:
		return
	default:
	}
	close(h.stopCh)
	<-h.doneCh
}

func (d *Dispatcher) acquireBackendSlot(backendName string) (func(), bool) {
	if d == nil {
		return func() {}, false
	}
	backendName = strings.TrimSpace(backendName)
	if backendName == "" {
		return func() {}, true
	}
	slot, ok := d.backendSlots[backendName]
	if !ok || slot == nil {
		return func() {}, true
	}
	select {
	case slot <- struct{}{}:
	case <-d.stopCh:
		return func() {}, false
	}
	return func() {
		<-slot
	}, true
}

func defaultDispatcherLeaseOwner(now func() time.Time) string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "unknown-host"
	}
	seq := atomic.AddUint64(&dispatcherLeaseCounter, 1)
	ts := time.Now().UTC()
	if now != nil {
		ts = now().UTC()
	}
	return fmt.Sprintf("%s-%d-%d-%d", strings.TrimSpace(host), os.Getpid(), ts.UnixNano(), seq)
}

func (d *Dispatcher) executeRetentionTransitions(store ArchiveIndexStore, sc config.StreamConfig, now time.Time) {
	if store == nil {
		return
	}
	if d.isStopping() {
		return
	}
	retentionHours := sc.ArchiveLocalRetentionHours
	if retentionHours < 0 {
		return
	}

	verifiedBefore := now.UTC()
	if retentionHours > 0 {
		verifiedBefore = verifiedBefore.Add(-time.Duration(retentionHours) * time.Hour)
	}

	candidates, err := store.ListRetentionTransitionCandidates(context.Background(), verifiedBefore, d.pendingLimit)
	if err != nil {
		logging.Warnf("offload.dispatcher.retention_candidates_failed stream_uid=%s output_dir=%s retention_hours=%d err=%v",
			sc.StreamUID,
			sc.OutputDir,
			retentionHours,
			err,
		)
		return
	}
	for i := range candidates {
		if d.isStopping() {
			return
		}
		candidate := candidates[i]
		remoteReady, verifyErr := d.verifyRemoteRetentionCandidate(store, sc, candidate)
		if verifyErr != nil {
			logging.Warnf("offload.dispatcher.retention_remote_verify_failed stream_uid=%s output_dir=%s segment_id=%d rel_path=%s err=%v",
				sc.StreamUID,
				sc.OutputDir,
				candidate.SegmentID,
				candidate.RelativePath,
				verifyErr,
			)
			continue
		}
		if !remoteReady {
			logging.Warnf("offload.dispatcher.retention_remote_missing stream_uid=%s output_dir=%s segment_id=%d rel_path=%s",
				sc.StreamUID,
				sc.OutputDir,
				candidate.SegmentID,
				candidate.RelativePath,
			)
			continue
		}
		localPath, resolveErr := archivestorage.ResolveLocalSegmentPath(sc.OutputDir, candidate.RelativePath)
		if resolveErr != nil {
			logging.Warnf("offload.dispatcher.retention_resolve_path_failed stream_uid=%s output_dir=%s segment_id=%d rel_path=%s err=%v",
				sc.StreamUID,
				sc.OutputDir,
				candidate.SegmentID,
				candidate.RelativePath,
				resolveErr,
			)
			continue
		}
		removeErr := os.Remove(localPath)
		if removeErr != nil && !os.IsNotExist(removeErr) {
			logging.Warnf("offload.dispatcher.retention_delete_local_failed stream_uid=%s output_dir=%s segment_id=%d path=%s err=%v",
				sc.StreamUID,
				sc.OutputDir,
				candidate.SegmentID,
				localPath,
				removeErr,
			)
			continue
		}

		if err := store.CompleteRetentionTransition(context.Background(), candidate.SegmentID); err != nil {
			logging.Warnf("offload.dispatcher.retention_transition_failed stream_uid=%s output_dir=%s segment_id=%d err=%v",
				sc.StreamUID,
				sc.OutputDir,
				candidate.SegmentID,
				err,
			)
		}
	}
}

func (d *Dispatcher) isStopping() bool {
	if d == nil {
		return true
	}
	select {
	case <-d.stopCh:
		return true
	default:
		return false
	}
}

func (d *Dispatcher) verifyRemoteRetentionCandidate(store ArchiveIndexStore, sc config.StreamConfig, candidate archiveindex.RetentionTransitionCandidate) (bool, error) {
	objects, err := store.QueryStorageObjectsBySegment(context.Background(), candidate.SegmentID)
	if err != nil {
		return false, err
	}
	for i := range objects {
		object := objects[i]
		if strings.TrimSpace(object.State) != storageObjectStateActive {
			continue
		}
		backendName := strings.TrimSpace(object.BackendName)
		if backendName == "" || backendName == archiveindex.LocalBackendName {
			continue
		}
		backend, ok := d.backends[backendName]
		if !ok {
			continue
		}

		objectKey := strings.TrimSpace(object.ObjectKey)
		if objectKey == "" {
			objectKey = candidate.RelativePath
		}
		stat, statErr := backend.Stat(&sc, archivestorage.ObjectRef{
			BackendName:  backendName,
			ObjectKey:    objectKey,
			RelativePath: candidate.RelativePath,
			SegmentID:    candidate.SegmentID,
		})
		if statErr != nil {
			if errors.Is(statErr, archivestorage.ErrNotFound) {
				continue
			}
			return false, statErr
		}
		if object.SizeBytes > 0 && stat.Size > 0 && object.SizeBytes != stat.Size {
			continue
		}
		return true, nil
	}
	return false, nil
}

func (d *Dispatcher) markJobFailure(store ArchiveIndexStore, sc config.StreamConfig, job archiveindex.OffloadJobRecord, backendName string, err error) {
	if strings.TrimSpace(backendName) == "" {
		backendName = strings.TrimSpace(sc.ArchiveOffloadBackend)
	}
	if strings.TrimSpace(backendName) == "" {
		backendName = "<unknown>"
	}
	d.recordIntervalOutcome(backendName, false)
	reason := "offload job failed"
	if err != nil {
		reason = strings.TrimSpace(err.Error())
	}
	if reason == "" {
		reason = "offload job failed"
	}
	now := d.now().UTC()
	retryable := archivestorage.IsRetryable(err)
	result, markErr := store.MarkOffloadJobRetryOwned(
		context.Background(),
		job.ID,
		strings.TrimSpace(job.LeaseOwner),
		strings.TrimSpace(job.LeaseToken),
		reason,
		retryable,
		now,
	)
	if markErr != nil {
		if errors.Is(markErr, archiveindex.ErrOffloadJobLeaseStale) {
			logging.Debugf("offload.dispatcher.mark_retry_skipped_stale_lease stream_uid=%s output_dir=%s segment_id=%d backend=%s job_id=%d lease_owner=%s",
				sc.StreamUID,
				sc.OutputDir,
				job.SegmentID,
				backendName,
				job.ID,
				strings.TrimSpace(job.LeaseOwner),
			)
			return
		}
		logging.Warnf("offload.dispatcher.mark_retry_failed stream_uid=%s output_dir=%s segment_id=%d backend=%s attempts=%d last_error=%s retryable=%t persist_err=%v",
			sc.StreamUID,
			sc.OutputDir,
			job.SegmentID,
			backendName,
			job.Attempts+1,
			reason,
			retryable,
			markErr,
		)
		return
	}
	logging.Warnf("offload.dispatcher.job_failed stream_uid=%s output_dir=%s segment_id=%d backend=%s attempts=%d next_retry_at=%s state=%s retryable=%t last_error=%s",
		sc.StreamUID,
		sc.OutputDir,
		job.SegmentID,
		backendName,
		result.Attempts,
		result.NextRetryAt.UTC().Format(time.RFC3339),
		result.State,
		retryable,
		result.LastError,
	)
}

func (d *Dispatcher) recordIntervalOutcome(backendName string, completed bool) {
	backendName = strings.TrimSpace(backendName)
	if backendName == "" {
		backendName = "<unknown>"
	}

	d.statsMu.Lock()
	defer d.statsMu.Unlock()

	stats := d.intervalStats[backendName]
	if completed {
		stats.Completed++
	} else {
		stats.Failed++
	}
	d.intervalStats[backendName] = stats
}

func (d *Dispatcher) snapshotAndResetIntervalStats() map[string]backendIntervalStats {
	d.statsMu.Lock()
	defer d.statsMu.Unlock()

	out := make(map[string]backendIntervalStats, len(d.intervalStats))
	for backendName, stats := range d.intervalStats {
		out[backendName] = stats
	}
	d.intervalStats = make(map[string]backendIntervalStats)
	return out
}

func (d *Dispatcher) snapshotStreams() []streamRegistration {
	d.mu.Lock()
	defer d.mu.Unlock()

	out := make([]streamRegistration, 0, len(d.streams))
	for _, registration := range d.streams {
		out = append(out, registration)
	}
	return out
}

func (d *Dispatcher) emitSummary() {
	now := d.now().UTC()
	registrations := d.snapshotStreams()

	aggregated := make(map[string]archiveindex.OffloadBackendStatus)
	for i := range registrations {
		registration := registrations[i]
		sc := registration.config
		backendName := strings.TrimSpace(sc.ArchiveOffloadBackend)
		if backendName == "" {
			continue
		}
		if _, ok := aggregated[backendName]; !ok {
			aggregated[backendName] = archiveindex.OffloadBackendStatus{BackendName: backendName}
		}

		store, err := d.acquireStore(sc.OutputDir)
		if err != nil {
			logging.Warnf("offload.dispatcher.status_summary_store_open_failed stream_uid=%s output_dir=%s segment_id=0 backend=%s attempts=0 last_error=%s",
				sc.StreamUID,
				sc.OutputDir,
				backendName,
				strings.TrimSpace(err.Error()),
			)
			continue
		}
		rows, listErr := store.ListOffloadStatusByBackend(context.Background(), now)
		_ = d.releaseStore(sc.OutputDir)
		if listErr != nil {
			logging.Warnf("offload.dispatcher.status_summary_query_failed stream_uid=%s output_dir=%s segment_id=0 backend=%s attempts=0 last_error=%s",
				sc.StreamUID,
				sc.OutputDir,
				backendName,
				strings.TrimSpace(listErr.Error()),
			)
			continue
		}

		for _, row := range rows {
			name := strings.TrimSpace(row.BackendName)
			if name == "" {
				continue
			}
			current := aggregated[name]
			current.BackendName = name
			current.PendingBacklog += row.PendingBacklog
			current.RetryWaitBacklog += row.RetryWaitBacklog
			current.DegradedBacklog += row.DegradedBacklog
			current.RetryDue += row.RetryDue
			current.ErrorRows += row.ErrorRows
			aggregated[name] = current
		}
	}

	intervalStats := d.snapshotAndResetIntervalStats()

	keySet := make(map[string]struct{})
	for name := range d.backends {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		keySet[trimmed] = struct{}{}
	}
	for name := range aggregated {
		keySet[name] = struct{}{}
	}
	for name := range intervalStats {
		keySet[name] = struct{}{}
	}
	if len(keySet) == 0 {
		return
	}

	keys := make([]string, 0, len(keySet))
	for name := range keySet {
		keys = append(keys, name)
	}
	sort.Strings(keys)

	intervalSeconds := int(d.summaryInterval.Seconds())
	if intervalSeconds <= 0 {
		intervalSeconds = 1
	}

	for _, backendName := range keys {
		status := aggregated[backendName]
		throughput := intervalStats[backendName]
		backlog := status.PendingBacklog + status.RetryWaitBacklog + status.DegradedBacklog
		attempts := throughput.Completed + throughput.Failed
		errorRate := 0.0
		if attempts > 0 {
			errorRate = float64(throughput.Failed) * 100 / float64(attempts)
		}

		logging.Infof("offload.dispatcher.status_summary backend=%s backlog=%d pending=%d retry_wait=%d degraded=%d retry_due=%d error_rows=%d throughput_ok=%d throughput_failed=%d error_rate_pct=%.2f interval_sec=%d",
			backendName,
			backlog,
			status.PendingBacklog,
			status.RetryWaitBacklog,
			status.DegradedBacklog,
			status.RetryDue,
			status.ErrorRows,
			throughput.Completed,
			throughput.Failed,
			errorRate,
			intervalSeconds,
		)
	}
}
