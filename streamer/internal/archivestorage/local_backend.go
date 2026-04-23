package archivestorage

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"videostream/internal/config"
)

type LocalBackend struct{}

func NewLocalBackend() *LocalBackend {
	return &LocalBackend{}
}

func (b *LocalBackend) Name() string {
	return "local"
}

func (b *LocalBackend) OpenSegment(sc *config.StreamConfig, relPath string) (*SegmentObject, error) {
	return b.Open(sc, ObjectRef{RelativePath: relPath})
}

func (b *LocalBackend) Open(sc *config.StreamConfig, ref ObjectRef) (*SegmentObject, error) {
	if sc == nil {
		return nil, fmt.Errorf("nil stream config")
	}
	relPath := strings.TrimSpace(ref.RelativePath)
	if relPath == "" {
		relPath = strings.TrimSpace(ref.ObjectKey)
	}
	fullPath, err := ResolveLocalSegmentPath(sc.OutputDir, relPath)
	if err != nil {
		return nil, err
	}

	f, err := os.Open(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, err
		}
		return nil, Retryable(err)
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, err
		}
		return nil, Retryable(err)
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, ErrNotFound
	}

	return &SegmentObject{
		Name:        filepath.Base(fullPath),
		Size:        info.Size(),
		ModTime:     info.ModTime(),
		ContentType: "video/MP2T",
		Reader:      f,
	}, nil
}

func (b *LocalBackend) Put(sc *config.StreamConfig, ref ObjectRef, r io.Reader, meta PutMeta) (ObjectStat, error) {
	if sc == nil {
		return ObjectStat{}, fmt.Errorf("nil stream config")
	}
	if r == nil {
		return ObjectStat{}, fmt.Errorf("nil reader")
	}

	rel := strings.TrimSpace(ref.ObjectKey)
	if rel == "" {
		rel = strings.TrimSpace(ref.RelativePath)
	}
	fullPath, err := ResolvePathWithinOutput(sc.OutputDir, rel)
	if err != nil {
		return ObjectStat{}, err
	}
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		return ObjectStat{}, err
	}

	dst, err := os.Create(fullPath)
	if err != nil {
		return ObjectStat{}, err
	}
	_, copyErr := io.Copy(dst, r)
	closeErr := dst.Close()
	if copyErr != nil {
		_ = os.Remove(fullPath)
		return ObjectStat{}, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(fullPath)
		return ObjectStat{}, closeErr
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		return ObjectStat{}, err
	}
	return ObjectStat{
		BackendName: b.Name(),
		ObjectKey:   filepath.ToSlash(rel),
		Size:        info.Size(),
		ModTime:     info.ModTime(),
		ContentType: meta.ContentType,
	}, nil
}

func (b *LocalBackend) Stat(sc *config.StreamConfig, ref ObjectRef) (ObjectStat, error) {
	if sc == nil {
		return ObjectStat{}, fmt.Errorf("nil stream config")
	}

	rel := strings.TrimSpace(ref.ObjectKey)
	if rel == "" {
		rel = strings.TrimSpace(ref.RelativePath)
	}
	fullPath, err := ResolvePathWithinOutput(sc.OutputDir, rel)
	if err != nil {
		return ObjectStat{}, err
	}

	info, err := os.Stat(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ObjectStat{}, ErrNotFound
		}
		return ObjectStat{}, err
	}
	if info.IsDir() {
		return ObjectStat{}, ErrNotFound
	}

	return ObjectStat{
		BackendName: b.Name(),
		ObjectKey:   filepath.ToSlash(rel),
		Size:        info.Size(),
		ModTime:     info.ModTime(),
	}, nil
}

func (b *LocalBackend) Delete(sc *config.StreamConfig, ref ObjectRef) error {
	if sc == nil {
		return fmt.Errorf("nil stream config")
	}

	rel := strings.TrimSpace(ref.ObjectKey)
	if rel == "" {
		rel = strings.TrimSpace(ref.RelativePath)
	}
	fullPath, err := ResolvePathWithinOutput(sc.OutputDir, rel)
	if err != nil {
		return err
	}
	if err := os.Remove(fullPath); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	return nil
}
