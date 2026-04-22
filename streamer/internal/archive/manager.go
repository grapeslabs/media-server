package archive

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"videostream/internal/logging"

	"videostream/internal/config"
)

type Manager struct {
	cfg             *config.Config
	mu              sync.RWMutex
	tasks           map[string]*DownloadTask
	processes       map[string]*exec.Cmd
	statusDir       string
	archiveDir      string
	lifetimeMinutes int
	requestSeq      uint64
}

func NewManager(cfg *config.Config) *Manager {
	m := &Manager{
		cfg:             cfg,
		statusDir:       cfg.StatusFileDir,
		archiveDir:      cfg.ArchiveDir,
		lifetimeMinutes: cfg.ArchiveLifetime,
		tasks:           make(map[string]*DownloadTask),
		processes:       make(map[string]*exec.Cmd),
	}
	_ = os.MkdirAll(m.statusDir, 0755)
	_ = os.MkdirAll(m.archiveDir, 0755)
	logging.Infof("archive.manager: new manager created, archiveDir=%s, lifetimeMinutes=%d", m.archiveDir, m.lifetimeMinutes)
	return m
}

func (m *Manager) CreateTask(uid string, start, end time.Time) (*DownloadTask, error) {
	requestID := m.nextRequestID(uid)
	expiresAt := time.Now().UTC().Add(time.Duration(m.lifetimeMinutes) * time.Minute)

	task := &DownloadTask{
		RequestID: requestID,
		UID:       uid,
		StartTime: start,
		EndTime:   end,
		Status:    StatusStarted,
		ExpiresAt: &expiresAt,
		Error:     nil,
	}

	streamDir := filepath.Join(m.archiveDir, uid)
	if err := os.MkdirAll(streamDir, 0755); err != nil {
		return nil, err
	}
	task.Path = filepath.Join(streamDir, requestID+".mp4")

	if err := m.saveTask(task); err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.tasks[requestID] = task
	m.mu.Unlock()
	logging.Infof("archive.manager: created task request_id=%s stream=%s", requestID, uid)

	return cloneTask(task), nil
}

func (m *Manager) GetTask(requestID string) (*DownloadTask, error) {
	requestID = NormalizeRequestID(requestID)

	m.mu.RLock()
	if task, ok := m.tasks[requestID]; ok {
		cloned := cloneTask(task)
		m.mu.RUnlock()
		return cloned, nil
	}
	m.mu.RUnlock()

	loaded, err := m.loadTask(requestID)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if task, ok := m.tasks[requestID]; ok {
		cloned := cloneTask(task)
		m.mu.Unlock()
		return cloned, nil
	}
	m.tasks[requestID] = loaded
	cloned := cloneTask(loaded)
	m.mu.Unlock()
	return cloned, nil
}

func (m *Manager) DeleteTask(requestID string) error {
	requestID = NormalizeRequestID(requestID)
	logging.Infof("archive.manager: deleting task %s", requestID)

	task, err := m.GetTask(requestID)
	if err == nil {
		if task.Status == StatusStarted || task.Status == StatusInProgress {
			m.UpdateTaskStatus(requestID, StatusDeleting, "")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		logging.Warnf("archive.manager.delete_warn: get task failed for %s: %v", requestID, err)
	}

	m.StopProcess(requestID)

	mp4Path := m.archivePathByRequestID(requestID)
	if task != nil && task.Path != "" {
		mp4Path = task.Path
	}
	m.removeTaskFiles(requestID, mp4Path)
	m.cleanupEmptyStreamDir(requestID)

	m.mu.Lock()
	delete(m.tasks, requestID)
	delete(m.processes, requestID)
	m.mu.Unlock()

	return nil
}

func (m *Manager) UpdateTaskStatus(requestID string, status TaskStatus, errMsg string) {
	requestID = NormalizeRequestID(requestID)

	_, err := m.getTaskRef(requestID)
	if err != nil {
		logging.Debugf("archive.manager.update_err: task %s not found", requestID)
		return
	}

	m.mu.Lock()
	task, ok := m.tasks[requestID]
	if !ok {
		m.mu.Unlock()
		logging.Debugf("archive.manager.update_err: task %s not found after load", requestID)
		return
	}
	task.Status = status
	if errMsg != "" {
		msg := errMsg
		task.Error = &msg
	} else {
		task.Error = nil
	}
	snapshot := cloneTask(task)
	m.mu.Unlock()

	if status == StatusDeleted {
		// Keep behavior parity with Python lifecycle by cleaning files on deleted state.
		m.removeTaskFiles(requestID, snapshot.Path)
	}
	if err := m.saveTask(snapshot); err != nil {
		logging.Errorf("archive.manager.save_err: %v", err)
	}
}

func (m *Manager) RegisterProcess(requestID string, cmd *exec.Cmd) {
	requestID = NormalizeRequestID(requestID)
	m.mu.Lock()
	m.processes[requestID] = cmd
	m.mu.Unlock()
}

func (m *Manager) UnregisterProcess(requestID string, cmd *exec.Cmd) {
	requestID = NormalizeRequestID(requestID)
	m.mu.Lock()
	current, ok := m.processes[requestID]
	if ok && current == cmd {
		delete(m.processes, requestID)
	}
	m.mu.Unlock()
}

func (m *Manager) StopProcess(requestID string) {
	requestID = NormalizeRequestID(requestID)

	m.mu.RLock()
	cmd, ok := m.processes[requestID]
	m.mu.RUnlock()
	if !ok || cmd == nil || cmd.Process == nil {
		return
	}

	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		_ = cmd.Process.Kill()
	} else {
		pid := cmd.Process.Pid
		go func() {
			time.Sleep(2 * time.Second)
			m.mu.RLock()
			current, stillRunning := m.processes[requestID]
			m.mu.RUnlock()
			if stillRunning && current == cmd && current.Process != nil && current.Process.Pid == pid {
				_ = current.Process.Kill()
			}
		}()
	}
}

// StopAllProcesses stops all tracked archive conversion processes.
func (m *Manager) StopAllProcesses() {
	m.mu.RLock()
	ids := make([]string, 0, len(m.processes))
	for id := range m.processes {
		ids = append(ids, id)
	}
	m.mu.RUnlock()

	for _, id := range ids {
		m.StopProcess(id)
	}
}

func (m *Manager) TaskExists(requestID string) bool {
	requestID = NormalizeRequestID(requestID)
	if m.hasTaskInMemory(requestID) {
		return true
	}
	_, err := os.Stat(m.statusPath(requestID))
	return err == nil
}

func (m *Manager) saveTask(t *DownloadTask) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}

	tmpPath := filepath.Join(m.statusDir, t.RequestID+".tmp")
	finalPath := m.statusPath(t.RequestID)

	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		// Fallback for filesystems that don't replace existing file on rename.
		if removeErr := os.Remove(finalPath); removeErr == nil {
			if retryErr := os.Rename(tmpPath, finalPath); retryErr == nil {
				return nil
			} else {
				_ = os.Remove(tmpPath)
				return retryErr
			}
		}
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (m *Manager) loadTask(requestID string) (*DownloadTask, error) {
	path := m.statusPath(requestID)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var task DownloadTask
	if err := json.Unmarshal(data, &task); err != nil {
		return nil, err
	}

	task.RequestID = requestID
	task.UID = StreamUIDFromRequestID(requestID)
	task.Path = m.archivePathByRequestID(requestID)
	return &task, nil
}

func (m *Manager) statusPath(requestID string) string {
	return filepath.Join(m.statusDir, NormalizeRequestID(requestID)+".json")
}

func (m *Manager) archivePathByRequestID(requestID string) string {
	requestID = NormalizeRequestID(requestID)
	uid := StreamUIDFromRequestID(requestID)
	if uid == "" {
		return filepath.Join(m.archiveDir, requestID+".mp4")
	}
	return filepath.Join(m.archiveDir, uid, requestID+".mp4")
}

func (m *Manager) removeTaskFiles(requestID, mp4Path string) {
	requestID = NormalizeRequestID(requestID)
	if mp4Path == "" {
		mp4Path = m.archivePathByRequestID(requestID)
	}
	if mp4Path != "" {
		logging.Debugf("archive.remove: deleting mp4 request_id=%s path=%s", requestID, mp4Path)
		_ = os.Remove(mp4Path)
	}
	statusPath := m.statusPath(requestID)
	logging.Debugf("archive.remove: deleting status request_id=%s path=%s", requestID, statusPath)
	_ = os.Remove(statusPath)
}

func (m *Manager) cleanupEmptyStreamDir(requestID string) {
	requestID = NormalizeRequestID(requestID)
	streamUID := StreamUIDFromRequestID(requestID)
	if streamUID == "" {
		return
	}
	streamDir := filepath.Join(m.archiveDir, streamUID)
	entries, err := os.ReadDir(streamDir)
	if err == nil && len(entries) == 0 {
		_ = os.Remove(streamDir)
	}
}

func (m *Manager) hasTaskInMemory(requestID string) bool {
	m.mu.RLock()
	_, ok := m.tasks[NormalizeRequestID(requestID)]
	m.mu.RUnlock()
	return ok
}

func (m *Manager) nextRequestID(uid string) string {
	nowMilli := time.Now().UTC().UnixMilli()
	seq := atomic.AddUint64(&m.requestSeq, 1) % 1_000_000
	return fmt.Sprintf("%s_%d", uid, nowMilli*1_000_000+int64(seq))
}

func (m *Manager) getTaskRef(requestID string) (*DownloadTask, error) {
	requestID = NormalizeRequestID(requestID)

	m.mu.RLock()
	if task, ok := m.tasks[requestID]; ok {
		m.mu.RUnlock()
		return task, nil
	}
	m.mu.RUnlock()

	loaded, err := m.loadTask(requestID)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if task, ok := m.tasks[requestID]; ok {
		m.mu.Unlock()
		return task, nil
	}
	m.tasks[requestID] = loaded
	m.mu.Unlock()
	return loaded, nil
}

func cloneTask(task *DownloadTask) *DownloadTask {
	if task == nil {
		return nil
	}
	copyTask := *task
	if task.ExpiresAt != nil {
		expiresAt := *task.ExpiresAt
		copyTask.ExpiresAt = &expiresAt
	}
	if task.Error != nil {
		errText := *task.Error
		copyTask.Error = &errText
	}
	return &copyTask
}
