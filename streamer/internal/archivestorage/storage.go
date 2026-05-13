package archivestorage

import (
	"errors"
	"fmt"
	"io"
	"time"

	"videostream/internal/config"
)

var ErrNotFound = errors.New("segment not found")
var ErrInvalidPath = errors.New("invalid segment path")

var maxRemoteOpenReadBytes int64 = 256 * 1024 * 1024

type retryableError interface {
	Retryable() bool
}

type StorageError struct {
	err       error
	retryable bool
}

func (e *StorageError) Error() string {
	if e == nil || e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *StorageError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func (e *StorageError) Retryable() bool {
	if e == nil {
		return false
	}
	return e.retryable
}

func WrapRetryable(err error, retryable bool) error {
	if err == nil {
		return nil
	}
	return &StorageError{
		err:       err,
		retryable: retryable,
	}
}

func Retryable(err error) error {
	return WrapRetryable(err, true)
}

func IsRetryable(err error) bool {
	var marked retryableError
	if errors.As(err, &marked) {
		return marked.Retryable()
	}
	return false
}

// ShouldAttemptHintFallback returns true when it is safe to attempt remote-hinted
// fallback after a primary open failure.
func ShouldAttemptHintFallback(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNotFound) {
		return true
	}
	if errors.Is(err, ErrInvalidPath) {
		return false
	}
	return IsRetryable(err)
}

func readRemotePayloadBounded(r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("nil reader")
	}

	limit := maxRemoteOpenReadBytes
	if limit <= 0 {
		limit = 256 * 1024 * 1024
	}

	limited := &io.LimitedReader{
		R: r,
		N: limit + 1,
	}
	payload, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(payload)) > limit {
		return nil, fmt.Errorf("remote payload exceeds read limit: max_bytes=%d", limit)
	}
	return payload, nil
}

func validateRemotePayloadSize(sizeBytes int64) error {
	if sizeBytes <= 0 {
		return nil
	}
	limit := maxRemoteOpenReadBytes
	if limit <= 0 {
		limit = 256 * 1024 * 1024
	}
	if sizeBytes > limit {
		return fmt.Errorf("remote payload exceeds read limit: size_bytes=%d max_bytes=%d", sizeBytes, limit)
	}
	return nil
}

type SegmentObject struct {
	Name        string
	Size        int64
	ModTime     time.Time
	ContentType string
	Reader      io.ReadSeekCloser
}

type ObjectRef struct {
	BackendName  string
	ObjectKey    string
	RelativePath string
	SegmentID    int64
}

type ObjectStat struct {
	BackendName string
	ObjectKey   string
	Size        int64
	ModTime     time.Time
	ContentType string
	ETag        string
}

type PutMeta struct {
	ContentType string
}

type BackendHint struct {
	BackendName string
	ObjectKey   string
}

type OpenRequest struct {
	RelativePath string
	Hints        []BackendHint
}

type WritableBackend interface {
	Name() string
	Open(sc *config.StreamConfig, ref ObjectRef) (*SegmentObject, error)
	Put(sc *config.StreamConfig, ref ObjectRef, r io.Reader, meta PutMeta) (ObjectStat, error)
	Stat(sc *config.StreamConfig, ref ObjectRef) (ObjectStat, error)
	Delete(sc *config.StreamConfig, ref ObjectRef) error
}

// Backend is a legacy resolver-facing backend contract kept for call-site compatibility.
type Backend interface {
	Name() string
	OpenSegment(sc *config.StreamConfig, relPath string) (*SegmentObject, error)
}
