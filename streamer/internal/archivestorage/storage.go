package archivestorage

import (
	"errors"
	"io"
	"time"

	"videostream/internal/config"
)

var ErrNotFound = errors.New("segment not found")

type SegmentObject struct {
	Name        string
	Size        int64
	ModTime     time.Time
	ContentType string
	Reader      io.ReadSeekCloser
}

type Backend interface {
	Name() string
	OpenSegment(sc *config.StreamConfig, relPath string) (*SegmentObject, error)
}
