package archive

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"videostream/internal/config"
)

func newTestArchiveManager(t *testing.T) *Manager {
	t.Helper()
	base := t.TempDir()
	cfg := &config.Config{
		StatusFileDir:   filepath.Join(base, "status"),
		ArchiveDir:      filepath.Join(base, "archive"),
		ArchiveLifetime: 30,
	}
	return NewManager(cfg)
}

func TestRequestIDHelpers(t *testing.T) {
	id := "stream_1_123456"
	if got := NormalizeRequestID(id + ".mp4"); got != id {
		t.Fatalf("NormalizeRequestID() expected %q, got %q", id, got)
	}
	if !IsValidRequestID(id) {
		t.Fatalf("IsValidRequestID() expected true for %q", id)
	}
	if IsValidRequestID("bad-id") {
		t.Fatal("IsValidRequestID() expected false for bad-id")
	}
	if got := StreamUIDFromRequestID(id); got != "stream_1" {
		t.Fatalf("StreamUIDFromRequestID() expected stream_1, got %q", got)
	}
}

func TestCreateGetDeleteTaskLifecycle(t *testing.T) {
	m := newTestArchiveManager(t)

	start := time.Now().Add(-10 * time.Minute)
	end := time.Now().Add(-5 * time.Minute)
	task, err := m.CreateTask("stream_a", start, end)
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}
	if task.RequestID == "" || task.Path == "" {
		t.Fatalf("unexpected task payload: %#v", task)
	}
	if task.Status != StatusStarted {
		t.Fatalf("expected StatusStarted, got %s", task.Status)
	}

	if _, err := os.Stat(m.statusPath(task.RequestID)); err != nil {
		t.Fatalf("expected status file to exist: %v", err)
	}

	m.mu.Lock()
	delete(m.tasks, task.RequestID)
	m.mu.Unlock()

	loaded, err := m.GetTask(task.RequestID)
	if err != nil {
		t.Fatalf("GetTask() failed: %v", err)
	}
	if loaded.RequestID != task.RequestID {
		t.Fatalf("GetTask() request id mismatch: %s vs %s", loaded.RequestID, task.RequestID)
	}

	if err := os.WriteFile(task.Path, []byte("mp4"), 0o644); err != nil {
		t.Fatalf("write test mp4 failed: %v", err)
	}

	if err := m.DeleteTask(task.RequestID); err != nil {
		t.Fatalf("DeleteTask() failed: %v", err)
	}

	if _, err := os.Stat(task.Path); !os.IsNotExist(err) {
		t.Fatalf("expected mp4 to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(m.statusPath(task.RequestID)); !os.IsNotExist(err) {
		t.Fatalf("expected status to be removed, stat err=%v", err)
	}
	if m.TaskExists(task.RequestID) {
		t.Fatalf("expected task %s to be absent after delete", task.RequestID)
	}
}

func TestCleanupOldFilesRemovesExpiredTaskArtifacts(t *testing.T) {
	m := newTestArchiveManager(t)

	task, err := m.CreateTask("stream_cleanup", time.Now().Add(-10*time.Minute), time.Now().Add(-5*time.Minute))
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	expired := time.Now().UTC().Add(-time.Minute)
	task.ExpiresAt = &expired
	if err := m.saveTask(task); err != nil {
		t.Fatalf("saveTask(expired) failed: %v", err)
	}

	if err := os.WriteFile(task.Path, []byte("mp4"), 0o644); err != nil {
		t.Fatalf("write test mp4 failed: %v", err)
	}

	m.CleanupOldFiles()

	if _, err := os.Stat(task.Path); !os.IsNotExist(err) {
		t.Fatalf("expected expired mp4 to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(m.statusPath(task.RequestID)); !os.IsNotExist(err) {
		t.Fatalf("expected expired status to be removed, stat err=%v", err)
	}
	if m.TaskExists(task.RequestID) {
		t.Fatalf("expected expired task %s to be removed", task.RequestID)
	}
}

func TestCleanupOldFilesRespectsDeleteLock(t *testing.T) {
	m := newTestArchiveManager(t)

	task, err := m.CreateTask("stream_lock", time.Now().Add(-10*time.Minute), time.Now().Add(-5*time.Minute))
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	expired := time.Now().UTC().Add(-time.Minute)
	task.ExpiresAt = &expired
	if err := m.saveTask(task); err != nil {
		t.Fatalf("saveTask(expired) failed: %v", err)
	}
	if err := os.WriteFile(task.Path, []byte("mp4"), 0o644); err != nil {
		t.Fatalf("write test mp4 failed: %v", err)
	}

	release, ok := m.acquireCleanupLock()
	if !ok {
		t.Fatal("expected acquireCleanupLock() to succeed")
	}

	m.CleanupOldFiles()
	if _, err := os.Stat(task.Path); err != nil {
		t.Fatalf("expected cleanup to be skipped while lock held, stat err=%v", err)
	}

	release()
	m.CleanupOldFiles()
	if _, err := os.Stat(task.Path); !os.IsNotExist(err) {
		t.Fatalf("expected cleanup to remove mp4 after lock release, stat err=%v", err)
	}
}

func TestCreateTaskGeneratesUniqueRequestIDs(t *testing.T) {
	m := newTestArchiveManager(t)
	start := time.Now().Add(-10 * time.Minute)
	end := time.Now().Add(-5 * time.Minute)

	const n = 200
	seen := make(map[string]struct{}, n)
	for i := 0; i < n; i++ {
		task, err := m.CreateTask("stream_unique", start, end)
		if err != nil {
			t.Fatalf("CreateTask() failed: %v", err)
		}
		if _, exists := seen[task.RequestID]; exists {
			t.Fatalf("duplicate request id generated: %s", task.RequestID)
		}
		seen[task.RequestID] = struct{}{}
	}
}

func TestGetTaskReturnsDefensiveCopy(t *testing.T) {
	m := newTestArchiveManager(t)
	start := time.Now().Add(-10 * time.Minute)
	end := time.Now().Add(-5 * time.Minute)

	task, err := m.CreateTask("stream_copy", start, end)
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	task.Status = StatusFailed
	msg := "mutated-outside"
	task.Error = &msg

	loaded, err := m.GetTask(task.RequestID)
	if err != nil {
		t.Fatalf("GetTask() failed: %v", err)
	}
	if loaded.Status != StatusStarted {
		t.Fatalf("stored task status must remain %q, got %q", StatusStarted, loaded.Status)
	}
	if loaded.Error != nil {
		t.Fatalf("stored task error must remain nil, got %q", *loaded.Error)
	}

	loaded.Status = StatusDeleted
	loadedMsg := "copy-mutation"
	loaded.Error = &loadedMsg

	loadedAgain, err := m.GetTask(task.RequestID)
	if err != nil {
		t.Fatalf("GetTask() second read failed: %v", err)
	}
	if loadedAgain.Status != StatusStarted {
		t.Fatalf("second read status must remain %q, got %q", StatusStarted, loadedAgain.Status)
	}
	if loadedAgain.Error != nil {
		t.Fatalf("second read error must remain nil, got %q", *loadedAgain.Error)
	}
}

func TestTaskStatusPollingConcurrentWithUpdates(t *testing.T) {
	m := newTestArchiveManager(t)
	start := time.Now().Add(-10 * time.Minute)
	end := time.Now().Add(-5 * time.Minute)

	task, err := m.CreateTask("stream_poll", start, end)
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	statuses := []TaskStatus{
		StatusStarted,
		StatusInProgress,
		StatusCompleted,
		StatusFailed,
	}
	allowed := map[TaskStatus]struct{}{
		StatusStarted:    {},
		StatusInProgress: {},
		StatusCompleted:  {},
		StatusFailed:     {},
	}

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		for i := 0; i < 1200; i++ {
			st := statuses[i%len(statuses)]
			errText := ""
			if st == StatusFailed {
				errText = "conversion failed"
			}
			m.UpdateTaskStatus(task.RequestID, st, errText)
		}
	}()

	go func() {
		defer wg.Done()
		for i := 0; i < 1200; i++ {
			got, getErr := m.GetTask(task.RequestID)
			if getErr != nil {
				t.Errorf("GetTask() failed during polling: %v", getErr)
				return
			}
			if _, ok := allowed[got.Status]; !ok {
				t.Errorf("unexpected task status during polling: %s", got.Status)
				return
			}
		}
	}()

	wg.Wait()
}
