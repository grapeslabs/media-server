package archivestorage

import (
	"errors"
	"fmt"

	"videostream/internal/config"
)

type Resolver struct {
	local   Backend
	remotes []Backend
}

func NewResolver(local Backend, remotes ...Backend) *Resolver {
	return &Resolver{
		local:   local,
		remotes: remotes,
	}
}

var DefaultResolver = NewResolver(NewLocalBackend())

func (r *Resolver) OpenSegment(sc *config.StreamConfig, relPath string) (*SegmentObject, error) {
	if r == nil {
		return nil, fmt.Errorf("resolver is nil")
	}

	backends := make([]Backend, 0, 1+len(r.remotes))
	if r.local != nil {
		backends = append(backends, r.local)
	}
	backends = append(backends, r.remotes...)

	var firstErr error
	for _, backend := range backends {
		obj, err := backend.OpenSegment(sc, relPath)
		if err == nil {
			return obj, nil
		}
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("%s backend: %w", backend.Name(), err)
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, ErrNotFound
}
