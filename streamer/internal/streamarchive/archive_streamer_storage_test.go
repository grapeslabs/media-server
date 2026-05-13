package streamarchive

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
)

type archiveReadSeekNopCloser struct {
	*bytes.Reader
}

func (r archiveReadSeekNopCloser) Close() error {
	return nil
}

type archiveResolverFixtureBackend struct {
	name         string
	payloadByKey map[string][]byte
	calls        []archivestorage.ObjectRef
}

func (b *archiveResolverFixtureBackend) Name() string {
	if strings.TrimSpace(b.name) == "" {
		return "fixture"
	}
	return b.name
}

func (b *archiveResolverFixtureBackend) Open(_ *config.StreamConfig, ref archivestorage.ObjectRef) (*archivestorage.SegmentObject, error) {
	b.calls = append(b.calls, ref)
	keys := []string{
		filepath.ToSlash(strings.TrimSpace(ref.ObjectKey)),
		filepath.ToSlash(strings.TrimSpace(ref.RelativePath)),
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		payload, ok := b.payloadByKey[key]
		if !ok {
			continue
		}
		name := filepath.Base(filepath.FromSlash(key))
		return &archivestorage.SegmentObject{
			Name:        name,
			Size:        int64(len(payload)),
			ModTime:     time.Now(),
			ContentType: "video/MP2T",
			Reader:      archiveReadSeekNopCloser{Reader: bytes.NewReader(payload)},
		}, nil
	}
	return nil, archivestorage.ErrNotFound
}

func (b *archiveResolverFixtureBackend) Put(*config.StreamConfig, archivestorage.ObjectRef, io.Reader, archivestorage.PutMeta) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, nil
}

func (b *archiveResolverFixtureBackend) Stat(*config.StreamConfig, archivestorage.ObjectRef) (archivestorage.ObjectStat, error) {
	return archivestorage.ObjectStat{}, archivestorage.ErrNotFound
}

func (b *archiveResolverFixtureBackend) Delete(*config.StreamConfig, archivestorage.ObjectRef) error {
	return nil
}

func (b *archiveResolverFixtureBackend) CallCount() int {
	return len(b.calls)
}

func TestResolveArchiveSegmentPathPrefersLocalFile(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "archive_stream_local_first",
		OutputDir: t.TempDir(),
	}
	relPath := "2026/04/11/10/segment_2026-04-11_10-00-00.ts"
	localPath, err := archivestorage.ResolveLocalSegmentPath(sc.OutputDir, relPath)
	if err != nil {
		t.Fatalf("ResolveLocalSegmentPath() failed: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		t.Fatalf("MkdirAll() failed: %v", err)
	}
	if err := os.WriteFile(localPath, []byte("local-segment"), 0o644); err != nil {
		t.Fatalf("WriteFile() failed: %v", err)
	}

	remote := &archiveResolverFixtureBackend{
		name: "remote-main",
		payloadByKey: map[string][]byte{
			"remote/object.ts": []byte("remote-segment"),
		},
	}
	previousResolver := archivestorage.DefaultResolverSnapshot()
	archivestorage.SetDefaultResolver(archivestorage.NewWritableResolver(archivestorage.NewLocalBackend(), remote))
	t.Cleanup(func() {
		archivestorage.SetDefaultResolver(previousResolver)
	})

	stagingRoot := t.TempDir()
	resolved, err := resolveArchiveSegmentPath(sc, archiveSegment{
		Path: relPath,
		Hints: []archivestorage.BackendHint{
			{BackendName: "remote-main", ObjectKey: "remote/object.ts"},
		},
	}, stagingRoot)
	if err != nil {
		t.Fatalf("resolveArchiveSegmentPath() error = %v", err)
	}
	if resolved.staged {
		t.Fatal("expected local path to be used without staging")
	}
	if resolved.path != localPath {
		t.Fatalf("resolved path = %q, want %q", resolved.path, localPath)
	}
	if remote.CallCount() != 0 {
		t.Fatalf("remote backend call count = %d, want 0", remote.CallCount())
	}
}

func TestResolveArchiveSegmentPathStagesHintedRemotePayload(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "archive_stream_stage_remote",
		OutputDir: t.TempDir(),
	}
	relPath := "2026/04/11/10/segment_2026-04-11_10-00-00.ts"
	remotePayload := []byte("remote-segment-payload")

	remote := &archiveResolverFixtureBackend{
		name: "remote-main",
		payloadByKey: map[string][]byte{
			"remote/object.ts": remotePayload,
		},
	}
	previousResolver := archivestorage.DefaultResolverSnapshot()
	archivestorage.SetDefaultResolver(archivestorage.NewWritableResolver(archivestorage.NewLocalBackend(), remote))
	t.Cleanup(func() {
		archivestorage.SetDefaultResolver(previousResolver)
	})

	stagingRoot := t.TempDir()
	resolved, err := resolveArchiveSegmentPath(sc, archiveSegment{
		Path: relPath,
		Hints: []archivestorage.BackendHint{
			{BackendName: "remote-main", ObjectKey: "remote/object.ts"},
		},
	}, stagingRoot)
	if err != nil {
		t.Fatalf("resolveArchiveSegmentPath() error = %v", err)
	}
	if !resolved.staged {
		t.Fatal("expected remote payload to be staged locally")
	}
	if !strings.HasPrefix(resolved.path, stagingRoot) {
		t.Fatalf("staged path = %q, want under %q", resolved.path, stagingRoot)
	}
	if remote.CallCount() != 1 {
		t.Fatalf("remote backend call count = %d, want 1", remote.CallCount())
	}
	data, err := os.ReadFile(resolved.path)
	if err != nil {
		t.Fatalf("ReadFile(staged) failed: %v", err)
	}
	if !bytes.Equal(data, remotePayload) {
		t.Fatalf("staged payload mismatch: got=%q want=%q", string(data), string(remotePayload))
	}
	if _, err := os.Stat(resolved.path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("staging tmp file must be cleaned up, err=%v", err)
	}
}

func TestResolveArchiveSegmentPathReturnsNotFoundWithoutHints(t *testing.T) {
	sc := &config.StreamConfig{
		StreamUID: "archive_stream_no_hints",
		OutputDir: t.TempDir(),
	}
	relPath := "2026/04/11/10/segment_2026-04-11_10-00-00.ts"

	remote := &archiveResolverFixtureBackend{
		name: "remote-main",
		payloadByKey: map[string][]byte{
			"remote/object.ts": []byte("remote-segment"),
		},
	}
	previousResolver := archivestorage.DefaultResolverSnapshot()
	archivestorage.SetDefaultResolver(archivestorage.NewWritableResolver(archivestorage.NewLocalBackend(), remote))
	t.Cleanup(func() {
		archivestorage.SetDefaultResolver(previousResolver)
	})

	_, err := resolveArchiveSegmentPath(sc, archiveSegment{
		Path: relPath,
	}, t.TempDir())
	if !errors.Is(err, archivestorage.ErrNotFound) {
		t.Fatalf("resolveArchiveSegmentPath() error = %v, want ErrNotFound", err)
	}
}
