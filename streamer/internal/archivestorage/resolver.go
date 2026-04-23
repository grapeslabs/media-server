package archivestorage

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"videostream/internal/config"
)

type Resolver struct {
	local   WritableBackend
	remotes []WritableBackend
}

func NewResolver(local Backend, remotes ...Backend) *Resolver {
	writableRemotes := make([]WritableBackend, 0, len(remotes))
	for _, backend := range remotes {
		writableRemotes = append(writableRemotes, wrapLegacyBackend(backend))
	}
	return NewWritableResolver(wrapLegacyBackend(local), writableRemotes...)
}

func NewWritableResolver(local WritableBackend, remotes ...WritableBackend) *Resolver {
	return &Resolver{
		local:   local,
		remotes: remotes,
	}
}

func (r *Resolver) OpenSegment(sc *config.StreamConfig, relPath string) (*SegmentObject, error) {
	return r.OpenSegmentWithHints(sc, OpenRequest{
		RelativePath: relPath,
	})
}

func (r *Resolver) OpenSegmentWithHints(sc *config.StreamConfig, request OpenRequest) (*SegmentObject, error) {
	if r == nil {
		return nil, fmt.Errorf("resolver is nil")
	}

	relativePath := strings.TrimSpace(request.RelativePath)
	ref := ObjectRef{
		RelativePath: relativePath,
		ObjectKey:    relativePath,
	}

	var firstErr error
	if r.local != nil {
		obj, err := r.local.Open(sc, ref)
		if err == nil {
			return obj, nil
		}
		if !errors.Is(err, ErrNotFound) {
			wrappedErr := fmt.Errorf("%s backend: %w", r.local.Name(), err)
			if !ShouldAttemptHintFallback(err) {
				return nil, wrappedErr
			}
			firstErr = wrappedErr
		}
	}

	hints := sanitizeHints(request.Hints)
	if len(hints) > 0 {
		remoteByName := r.namedRemotes()

		for _, hint := range hints {
			backend, ok := remoteByName[hint.BackendName]
			if !ok {
				continue
			}
			hintRef := ref
			hintRef.BackendName = hint.BackendName
			hintRef.ObjectKey = hint.ObjectKey
			if obj, err := r.tryOpen(sc, backend, hintRef, &firstErr); obj != nil || err != nil {
				return obj, err
			}
		}
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, ErrNotFound
	}

	if firstErr != nil {
		return nil, firstErr
	}
	return nil, ErrNotFound
}

func (r *Resolver) OpenSegmentWithHintsOnly(sc *config.StreamConfig, request OpenRequest) (*SegmentObject, error) {
	if r == nil {
		return nil, fmt.Errorf("resolver is nil")
	}

	relativePath := strings.TrimSpace(request.RelativePath)
	ref := ObjectRef{
		RelativePath: relativePath,
		ObjectKey:    relativePath,
	}

	hints := sanitizeHints(request.Hints)
	if len(hints) == 0 {
		return nil, ErrNotFound
	}

	remoteByName := r.namedRemotes()
	var firstErr error
	for _, hint := range hints {
		backend, ok := remoteByName[hint.BackendName]
		if !ok {
			continue
		}
		hintRef := ref
		hintRef.BackendName = hint.BackendName
		hintRef.ObjectKey = hint.ObjectKey
		if obj, err := r.tryOpen(sc, backend, hintRef, &firstErr); obj != nil || err != nil {
			return obj, err
		}
	}

	if firstErr != nil {
		return nil, firstErr
	}
	return nil, ErrNotFound
}

func (r *Resolver) DeleteWithHints(sc *config.StreamConfig, request OpenRequest) error {
	if r == nil {
		return fmt.Errorf("resolver is nil")
	}

	hints := sanitizeHints(request.Hints)
	if len(hints) == 0 {
		return ErrNotFound
	}

	relativePath := strings.TrimSpace(request.RelativePath)
	ref := ObjectRef{
		RelativePath: relativePath,
		ObjectKey:    relativePath,
	}

	remoteByName := r.namedRemotes()
	var firstErr error
	for _, hint := range hints {
		backend, ok := remoteByName[hint.BackendName]
		if !ok {
			continue
		}
		hintRef := ref
		hintRef.BackendName = hint.BackendName
		hintRef.ObjectKey = hint.ObjectKey
		err := backend.Delete(sc, hintRef)
		if err == nil {
			return nil
		}
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("%s backend: %w", backend.Name(), err)
		}
	}

	if firstErr != nil {
		return firstErr
	}
	return ErrNotFound
}

func (r *Resolver) tryOpen(sc *config.StreamConfig, backend WritableBackend, ref ObjectRef, firstErr *error) (*SegmentObject, error) {
	if backend == nil {
		return nil, nil
	}
	obj, err := backend.Open(sc, ref)
	if err == nil {
		return obj, nil
	}
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if *firstErr == nil {
		*firstErr = fmt.Errorf("%s backend: %w", backend.Name(), err)
	}
	return nil, nil
}

func sanitizeHints(hints []BackendHint) []BackendHint {
	out := make([]BackendHint, 0, len(hints))
	seen := make(map[string]struct{}, len(hints))
	for _, hint := range hints {
		backendName := strings.TrimSpace(hint.BackendName)
		objectKey := strings.TrimSpace(hint.ObjectKey)
		if backendName == "" || objectKey == "" {
			continue
		}
		seenKey := backendName + "\n" + objectKey
		if _, ok := seen[seenKey]; ok {
			continue
		}
		seen[seenKey] = struct{}{}
		out = append(out, BackendHint{
			BackendName: backendName,
			ObjectKey:   objectKey,
		})
	}
	return out
}

func (r *Resolver) namedRemotes() map[string]WritableBackend {
	remoteByName := make(map[string]WritableBackend, len(r.remotes))
	for _, backend := range r.remotes {
		if backend == nil {
			continue
		}
		name := strings.TrimSpace(backend.Name())
		if name == "" {
			continue
		}
		if _, ok := remoteByName[name]; !ok {
			remoteByName[name] = backend
		}
	}
	return remoteByName
}

type legacyBackendAdapter struct {
	backend Backend
}

func wrapLegacyBackend(backend Backend) WritableBackend {
	if backend == nil {
		return nil
	}
	if writable, ok := backend.(WritableBackend); ok {
		return writable
	}
	return &legacyBackendAdapter{backend: backend}
}

func (a *legacyBackendAdapter) Name() string {
	return a.backend.Name()
}

func (a *legacyBackendAdapter) Open(sc *config.StreamConfig, ref ObjectRef) (*SegmentObject, error) {
	relPath := strings.TrimSpace(ref.RelativePath)
	if relPath == "" {
		relPath = strings.TrimSpace(ref.ObjectKey)
	}
	return a.backend.OpenSegment(sc, relPath)
}

func (a *legacyBackendAdapter) Put(*config.StreamConfig, ObjectRef, io.Reader, PutMeta) (ObjectStat, error) {
	return ObjectStat{}, fmt.Errorf("%s backend: put is not supported by legacy adapter", a.Name())
}

func (a *legacyBackendAdapter) Stat(*config.StreamConfig, ObjectRef) (ObjectStat, error) {
	return ObjectStat{}, fmt.Errorf("%s backend: stat is not supported by legacy adapter", a.Name())
}

func (a *legacyBackendAdapter) Delete(*config.StreamConfig, ObjectRef) error {
	return fmt.Errorf("%s backend: delete is not supported by legacy adapter", a.Name())
}
