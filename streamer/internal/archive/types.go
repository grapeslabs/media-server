package archive

import (
	"regexp"
	"strings"
	"time"
)

type TaskStatus string

const (
	StatusStarted    TaskStatus = "Started"
	StatusInProgress TaskStatus = "In Progress"
	StatusCompleted  TaskStatus = "Completed"
	StatusFailed     TaskStatus = "Failed"
	StatusDeleting   TaskStatus = "Deleting"
	StatusDeleted    TaskStatus = "Deleted"
)

var requestIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+_\d+$`)

type DownloadTask struct {
	RequestID string     `json:"requestId"`
	Status    TaskStatus `json:"status"`
	ExpiresAt *time.Time `json:"expires_at"`
	Error     *string    `json:"error"`

	// These are internal and not serialized to parity JSON
	UID       string    `json:"-"`
	StartTime time.Time `json:"-"`
	EndTime   time.Time `json:"-"`
	Path      string    `json:"-"`
}

func NormalizeRequestID(requestID string) string {
	return strings.TrimSuffix(strings.TrimSpace(requestID), ".mp4")
}

func IsValidRequestID(requestID string) bool {
	return requestIDPattern.MatchString(NormalizeRequestID(requestID))
}

func StreamUIDFromRequestID(requestID string) string {
	cleanID := NormalizeRequestID(requestID)
	idx := strings.LastIndex(cleanID, "_")
	if idx <= 0 {
		return ""
	}
	return cleanID[:idx]
}
