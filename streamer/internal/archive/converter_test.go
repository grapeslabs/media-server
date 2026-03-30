package archive

import (
	"path/filepath"
	"testing"
	"time"
)

func TestCheckDirectoryWritable(t *testing.T) {
	dir := t.TempDir()
	if err := checkDirectoryWritable(dir); err != nil {
		t.Fatalf("expected writable temp dir, got error: %v", err)
	}

	missing := filepath.Join(dir, "missing", "subdir")
	if err := checkDirectoryWritable(missing); err == nil {
		t.Fatal("expected error for missing directory")
	}
}

func TestTaskIsDeleting(t *testing.T) {
	m := newTestArchiveManager(t)
	task, err := m.CreateTask("stream_del_state", time.Now().Add(-time.Minute), time.Now())
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	if m.taskIsDeleting(task.RequestID) {
		t.Fatal("task must not be deleting initially")
	}

	m.UpdateTaskStatus(task.RequestID, StatusDeleting, "")
	if !m.taskIsDeleting(task.RequestID) {
		t.Fatal("task must be deleting after StatusDeleting")
	}

	m.UpdateTaskStatus(task.RequestID, StatusDeleted, "")
	if !m.taskIsDeleting(task.RequestID) {
		t.Fatal("task must be deleting after StatusDeleted")
	}
}

func TestFailTaskIfExists(t *testing.T) {
	m := newTestArchiveManager(t)
	task, err := m.CreateTask("stream_fail", time.Now().Add(-time.Minute), time.Now())
	if err != nil {
		t.Fatalf("CreateTask() failed: %v", err)
	}

	m.failTaskIfExists(task.RequestID, "failed reason", task.Path)
	updated, err := m.GetTask(task.RequestID)
	if err != nil {
		t.Fatalf("GetTask() failed: %v", err)
	}
	if updated.Status != StatusFailed {
		t.Fatalf("expected StatusFailed, got %s", updated.Status)
	}
	if updated.Error == nil || *updated.Error != "failed reason" {
		t.Fatalf("expected error message to be set, got %#v", updated.Error)
	}

	m.failTaskIfExists("missing_123", "ignored", "")
}
