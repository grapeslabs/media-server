package archivestorage

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"videostream/internal/config"
)

type testReadSeekCloser struct {
	*bytes.Reader
}

func (r testReadSeekCloser) Close() error {
	return nil
}

type resolverTestBackend struct {
	name        string
	openFn      func(ObjectRef) (*SegmentObject, error)
	deleteFn    func(ObjectRef) error
	callOrder   *[]string
	calls       []ObjectRef
	deleteCalls []ObjectRef
}

func (b *resolverTestBackend) Name() string {
	return b.name
}

func (b *resolverTestBackend) Open(_ *config.StreamConfig, ref ObjectRef) (*SegmentObject, error) {
	b.calls = append(b.calls, ref)
	if b.callOrder != nil {
		*b.callOrder = append(*b.callOrder, b.name)
	}
	if b.openFn == nil {
		return nil, ErrNotFound
	}
	return b.openFn(ref)
}

func (b *resolverTestBackend) Put(*config.StreamConfig, ObjectRef, io.Reader, PutMeta) (ObjectStat, error) {
	return ObjectStat{}, nil
}

func (b *resolverTestBackend) Stat(*config.StreamConfig, ObjectRef) (ObjectStat, error) {
	return ObjectStat{}, ErrNotFound
}

func (b *resolverTestBackend) Delete(_ *config.StreamConfig, ref ObjectRef) error {
	b.deleteCalls = append(b.deleteCalls, ref)
	if b.deleteFn == nil {
		return nil
	}
	return b.deleteFn(ref)
}

func segmentFromBackend(name string) *SegmentObject {
	return &SegmentObject{
		Name:   name + ".ts",
		Reader: testReadSeekCloser{Reader: bytes.NewReader([]byte(name))},
	}
}

func TestResolverLocalFirst(t *testing.T) {
	order := make([]string, 0)
	local := &resolverTestBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrNotFound
		},
	}
	remote := &resolverTestBackend{
		name:      "remote-main",
		callOrder: &order,
		openFn: func(ref ObjectRef) (*SegmentObject, error) {
			if ref.ObjectKey != "bucket/segment.ts" {
				return nil, ErrNotFound
			}
			return segmentFromBackend("remote-main"), nil
		},
	}

	resolver := NewWritableResolver(local, remote)
	obj, err := resolver.OpenSegmentWithHints(nil, OpenRequest{
		RelativePath: "2026/04/07/20/segment.ts",
		Hints: []BackendHint{
			{BackendName: "remote-main", ObjectKey: "bucket/segment.ts"},
		},
	})
	if err != nil {
		t.Fatalf("OpenSegmentWithHints() failed: %v", err)
	}
	if obj == nil {
		t.Fatal("expected segment object")
	}
	if len(order) < 2 {
		t.Fatalf("call order too short: %v", order)
	}
	if order[0] != "local" || order[1] != "remote-main" {
		t.Fatalf("call order = %v, want local first then hinted remote", order)
	}
}

func TestResolverUsesHintsBeforeFallback(t *testing.T) {
	order := make([]string, 0)
	local := &resolverTestBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrNotFound
		},
	}
	firstRemote := &resolverTestBackend{
		name:      "remote-a",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrNotFound
		},
	}
	secondRemote := &resolverTestBackend{
		name:      "remote-b",
		callOrder: &order,
		openFn: func(ref ObjectRef) (*SegmentObject, error) {
			if ref.ObjectKey != "target/object.ts" {
				return nil, ErrNotFound
			}
			return segmentFromBackend("remote-b"), nil
		},
	}

	resolver := NewWritableResolver(local, firstRemote, secondRemote)
	obj, err := resolver.OpenSegmentWithHints(nil, OpenRequest{
		RelativePath: "2026/04/07/20/segment.ts",
		Hints: []BackendHint{
			{BackendName: "remote-b", ObjectKey: "target/object.ts"},
		},
	})
	if err != nil {
		t.Fatalf("OpenSegmentWithHints() failed: %v", err)
	}
	if obj == nil {
		t.Fatal("expected segment object")
	}
	if len(order) != 2 {
		t.Fatalf("call order = %v, expected local + hinted backend only", order)
	}
	if order[0] != "local" || order[1] != "remote-b" {
		t.Fatalf("unexpected call order: %v", order)
	}
	if len(firstRemote.calls) != 0 {
		t.Fatalf("non-hinted remote was probed: %+v", firstRemote.calls)
	}
}

func TestResolverSuppressesBlindProbeWithHints(t *testing.T) {
	order := make([]string, 0)
	local := &resolverTestBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrNotFound
		},
	}
	hinted := &resolverTestBackend{
		name:      "remote-hinted",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrNotFound
		},
	}
	blind := &resolverTestBackend{
		name:      "remote-blind",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return segmentFromBackend("remote-blind"), nil
		},
	}

	resolver := NewWritableResolver(local, hinted, blind)
	obj, err := resolver.OpenSegmentWithHints(nil, OpenRequest{
		RelativePath: "2026/04/07/20/missing.ts",
		Hints: []BackendHint{
			{BackendName: "remote-hinted", ObjectKey: "bucket/missing.ts"},
		},
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("OpenSegmentWithHints() error = %v, want ErrNotFound", err)
	}
	if obj != nil {
		t.Fatalf("expected nil object, got %+v", obj)
	}
	if len(blind.calls) != 0 {
		t.Fatalf("blind backend was probed despite hints")
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "remote-hinted" {
		t.Fatalf("unexpected call order: %v", order)
	}
}

func TestResolverWithoutHintsSkipsRemoteBlindProbing(t *testing.T) {
	order := make([]string, 0)
	local := &resolverTestBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrNotFound
		},
	}
	firstRemote := &resolverTestBackend{
		name:      "remote-a",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, errors.New("backend unavailable")
		},
	}
	secondRemote := &resolverTestBackend{
		name:      "remote-b",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, errors.New("timeout")
		},
	}

	resolver := NewWritableResolver(local, firstRemote, secondRemote)
	obj, err := resolver.OpenSegment(nil, "2026/04/07/20/segment.ts")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound when no hints are provided, got %v", err)
	}
	if obj != nil {
		t.Fatalf("expected nil object, got %+v", obj)
	}
	if len(order) != 1 || order[0] != "local" {
		t.Fatalf("unexpected call order: %v", order)
	}
	if len(firstRemote.calls) != 0 || len(secondRemote.calls) != 0 {
		t.Fatalf("remotes must not be probed without hints: first=%d second=%d", len(firstRemote.calls), len(secondRemote.calls))
	}
}

func TestResolverDoesNotFallbackOnInvalidPath(t *testing.T) {
	order := make([]string, 0, 2)
	local := &resolverTestBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrInvalidPath
		},
	}
	hinted := &resolverTestBackend{
		name:      "remote-a",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return segmentFromBackend("remote-a"), nil
		},
	}

	resolver := NewWritableResolver(local, hinted)
	obj, err := resolver.OpenSegmentWithHints(nil, OpenRequest{
		RelativePath: "../segment.ts",
		Hints: []BackendHint{
			{BackendName: "remote-a", ObjectKey: "bucket/segment.ts"},
		},
	})
	if !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("OpenSegmentWithHints() error = %v, want ErrInvalidPath", err)
	}
	if obj != nil {
		t.Fatalf("expected nil object, got %+v", obj)
	}
	if len(order) != 1 || order[0] != "local" {
		t.Fatalf("unexpected call order: %v", order)
	}
	if len(hinted.calls) != 0 {
		t.Fatalf("hinted backend must not be called on invalid path error")
	}
}

func TestResolverFallsBackOnRetryableLocalError(t *testing.T) {
	order := make([]string, 0, 2)
	local := &resolverTestBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, Retryable(errors.New("transient local io error"))
		},
	}
	hinted := &resolverTestBackend{
		name:      "remote-a",
		callOrder: &order,
		openFn: func(ref ObjectRef) (*SegmentObject, error) {
			if ref.ObjectKey != "bucket/segment.ts" {
				return nil, ErrNotFound
			}
			return segmentFromBackend("remote-a"), nil
		},
	}

	resolver := NewWritableResolver(local, hinted)
	obj, err := resolver.OpenSegmentWithHints(nil, OpenRequest{
		RelativePath: "2026/04/07/20/segment.ts",
		Hints: []BackendHint{
			{BackendName: "remote-a", ObjectKey: "bucket/segment.ts"},
		},
	})
	if err != nil {
		t.Fatalf("OpenSegmentWithHints() failed: %v", err)
	}
	if obj == nil {
		t.Fatal("expected segment object")
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "remote-a" {
		t.Fatalf("unexpected call order: %v", order)
	}
}

func TestResolverUsesConfiguredS3HintedRemote(t *testing.T) {
	order := make([]string, 0)
	local := &resolverTestBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrNotFound
		},
	}
	s3Remote := &resolverTestBackend{
		name:      "archive-s3",
		callOrder: &order,
		openFn: func(ref ObjectRef) (*SegmentObject, error) {
			if ref.BackendName != "archive-s3" {
				t.Fatalf("unexpected backend hint name: %q", ref.BackendName)
			}
			if ref.ObjectKey != "archive/prefix/segment.ts" {
				return nil, ErrNotFound
			}
			return segmentFromBackend("archive-s3"), nil
		},
	}
	otherRemote := &resolverTestBackend{
		name:      "archive-fallback",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return segmentFromBackend("archive-fallback"), nil
		},
	}

	resolver := NewWritableResolver(local, s3Remote, otherRemote)
	obj, err := resolver.OpenSegmentWithHints(nil, OpenRequest{
		RelativePath: "2026/04/07/segment.ts",
		Hints: []BackendHint{
			{BackendName: "archive-s3", ObjectKey: "archive/prefix/segment.ts"},
		},
	})
	if err != nil {
		t.Fatalf("OpenSegmentWithHints() failed: %v", err)
	}
	if obj == nil {
		t.Fatal("expected segment object")
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "archive-s3" {
		t.Fatalf("unexpected call order: %v", order)
	}
	if len(otherRemote.calls) != 0 {
		t.Fatalf("non-hinted remote was probed: %+v", otherRemote.calls)
	}
}

func TestResolverUsesConfiguredSFTPHintedRemote(t *testing.T) {
	order := make([]string, 0)
	local := &resolverTestBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrNotFound
		},
	}
	sftpRemote := &resolverTestBackend{
		name:      "archive-sftp",
		callOrder: &order,
		openFn: func(ref ObjectRef) (*SegmentObject, error) {
			if ref.BackendName != "archive-sftp" {
				t.Fatalf("unexpected backend hint name: %q", ref.BackendName)
			}
			if ref.ObjectKey != "archive/streams/camera-2/2026/04/segment.ts" {
				return nil, ErrNotFound
			}
			return segmentFromBackend("archive-sftp"), nil
		},
	}
	otherRemote := &resolverTestBackend{
		name:      "archive-fallback",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return segmentFromBackend("archive-fallback"), nil
		},
	}

	resolver := NewWritableResolver(local, sftpRemote, otherRemote)
	obj, err := resolver.OpenSegmentWithHints(nil, OpenRequest{
		RelativePath: "2026/04/segment.ts",
		Hints: []BackendHint{
			{BackendName: "archive-sftp", ObjectKey: "archive/streams/camera-2/2026/04/segment.ts"},
		},
	})
	if err != nil {
		t.Fatalf("OpenSegmentWithHints() failed: %v", err)
	}
	if obj == nil {
		t.Fatal("expected segment object")
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "archive-sftp" {
		t.Fatalf("unexpected call order: %v", order)
	}
	if len(otherRemote.calls) != 0 {
		t.Fatalf("non-hinted remote was probed: %+v", otherRemote.calls)
	}
}

func TestResolverUsesConfiguredFTPHintedRemote(t *testing.T) {
	order := make([]string, 0)
	local := &resolverTestBackend{
		name:      "local",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return nil, ErrNotFound
		},
	}
	ftpRemote := &resolverTestBackend{
		name:      "archive-ftp",
		callOrder: &order,
		openFn: func(ref ObjectRef) (*SegmentObject, error) {
			if ref.BackendName != "archive-ftp" {
				t.Fatalf("unexpected backend hint name: %q", ref.BackendName)
			}
			if ref.ObjectKey != "archive/streams/camera-3/2026/04/segment.ts" {
				return nil, ErrNotFound
			}
			return segmentFromBackend("archive-ftp"), nil
		},
	}
	otherRemote := &resolverTestBackend{
		name:      "archive-fallback",
		callOrder: &order,
		openFn: func(ObjectRef) (*SegmentObject, error) {
			return segmentFromBackend("archive-fallback"), nil
		},
	}

	resolver := NewWritableResolver(local, ftpRemote, otherRemote)
	obj, err := resolver.OpenSegmentWithHints(nil, OpenRequest{
		RelativePath: "2026/04/segment.ts",
		Hints: []BackendHint{
			{BackendName: "archive-ftp", ObjectKey: "archive/streams/camera-3/2026/04/segment.ts"},
		},
	})
	if err != nil {
		t.Fatalf("OpenSegmentWithHints() failed: %v", err)
	}
	if obj == nil {
		t.Fatal("expected segment object")
	}
	if len(order) != 2 || order[0] != "local" || order[1] != "archive-ftp" {
		t.Fatalf("unexpected call order: %v", order)
	}
	if len(otherRemote.calls) != 0 {
		t.Fatalf("non-hinted remote was probed: %+v", otherRemote.calls)
	}
}

func TestResolverDeleteWithHintsTargetsHintedBackend(t *testing.T) {
	remoteA := &resolverTestBackend{
		name: "remote-a",
		deleteFn: func(ObjectRef) error {
			return ErrNotFound
		},
	}
	remoteB := &resolverTestBackend{
		name: "remote-b",
		deleteFn: func(ref ObjectRef) error {
			if ref.BackendName != "remote-b" {
				t.Fatalf("unexpected backend name: %q", ref.BackendName)
			}
			if ref.ObjectKey != "bucket/segment.ts" {
				t.Fatalf("unexpected object key: %q", ref.ObjectKey)
			}
			return nil
		},
	}

	resolver := NewWritableResolver(&resolverTestBackend{name: "local"}, remoteA, remoteB)
	err := resolver.DeleteWithHints(nil, OpenRequest{
		RelativePath: "archive/2026/segment.ts",
		Hints: []BackendHint{
			{BackendName: "remote-b", ObjectKey: "bucket/segment.ts"},
		},
	})
	if err != nil {
		t.Fatalf("DeleteWithHints() failed: %v", err)
	}
	if len(remoteA.deleteCalls) != 0 {
		t.Fatalf("non-hinted backend was probed: %+v", remoteA.deleteCalls)
	}
	if len(remoteB.deleteCalls) != 1 {
		t.Fatalf("hinted backend delete calls = %d, want 1", len(remoteB.deleteCalls))
	}
}

func TestResolverDeleteWithHintsTreatsNotFoundAsMissing(t *testing.T) {
	remote := &resolverTestBackend{
		name: "remote-a",
		deleteFn: func(ObjectRef) error {
			return ErrNotFound
		},
	}

	resolver := NewWritableResolver(&resolverTestBackend{name: "local"}, remote)
	err := resolver.DeleteWithHints(nil, OpenRequest{
		RelativePath: "archive/2026/missing.ts",
		Hints: []BackendHint{
			{BackendName: "remote-a", ObjectKey: "bucket/missing.ts"},
		},
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteWithHints() error = %v, want ErrNotFound", err)
	}
}

func TestResolverDeleteWithHintsReturnsContextualBackendError(t *testing.T) {
	remote := &resolverTestBackend{
		name: "remote-a",
		deleteFn: func(ObjectRef) error {
			return errors.New("permission denied")
		},
	}

	resolver := NewWritableResolver(&resolverTestBackend{name: "local"}, remote)
	err := resolver.DeleteWithHints(nil, OpenRequest{
		RelativePath: "archive/2026/segment.ts",
		Hints: []BackendHint{
			{BackendName: "remote-a", ObjectKey: "bucket/segment.ts"},
		},
	})
	if err == nil {
		t.Fatal("expected delete error")
	}
	if !strings.Contains(err.Error(), "remote-a backend") || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("error = %q, expected backend context + cause", err.Error())
	}
}

func TestDefaultResolverAccessorRoundTrip(t *testing.T) {
	previous := DefaultResolverSnapshot()
	t.Cleanup(func() {
		SetDefaultResolver(previous)
	})

	custom := NewWritableResolver(&resolverTestBackend{name: "local"}, &resolverTestBackend{name: "remote"})
	SetDefaultResolver(custom)

	got := DefaultResolverSnapshot()
	if got != custom {
		t.Fatalf("DefaultResolverSnapshot() = %#v, want %#v", got, custom)
	}
}

func TestDefaultResolverAccessorSupportsConcurrentReadAndWrite(t *testing.T) {
	previous := DefaultResolverSnapshot()
	t.Cleanup(func() {
		SetDefaultResolver(previous)
	})

	first := NewWritableResolver(&resolverTestBackend{name: "local-a"})
	second := NewWritableResolver(&resolverTestBackend{name: "local-b"})

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				if resolver := DefaultResolverSnapshot(); resolver == nil {
					t.Error("DefaultResolverSnapshot() returned nil")
					return
				}
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 1000; j++ {
			SetDefaultResolver(first)
			SetDefaultResolver(second)
		}
	}()

	wg.Wait()
}
