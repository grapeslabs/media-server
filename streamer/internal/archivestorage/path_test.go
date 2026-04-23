package archivestorage

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"videostream/internal/config"
)

func TestWritableBackendContractMethods(t *testing.T) {
	tp := reflect.TypeOf((*WritableBackend)(nil)).Elem()
	want := []string{"Open", "Put", "Stat", "Delete"}
	for _, method := range want {
		if _, ok := tp.MethodByName(method); !ok {
			t.Fatalf("WritableBackend missing %s", method)
		}
	}
}

func TestResolverRequestAndReferenceTypes(t *testing.T) {
	req := OpenRequest{
		RelativePath: "2026/04/07/19/segment.ts",
		Hints: []BackendHint{
			{BackendName: "s3-main", ObjectKey: "camera/segment.ts"},
		},
	}
	ref := ObjectRef{
		BackendName:  "s3-main",
		ObjectKey:    "camera/segment.ts",
		RelativePath: req.RelativePath,
		SegmentID:    42,
	}
	if req.RelativePath == "" {
		t.Fatal("expected non-empty relative path")
	}
	if len(req.Hints) != 1 || req.Hints[0].ObjectKey == "" {
		t.Fatal("expected backend hint object key")
	}
	if ref.SegmentID != 42 || ref.ObjectKey == "" {
		t.Fatal("expected object reference metadata")
	}
}

func TestResolvePathWithinOutput(t *testing.T) {
	outputDir := t.TempDir()

	resolved, err := ResolvePathWithinOutput(outputDir, "2026/04/07/19/segment.ts")
	if err != nil {
		t.Fatalf("ResolvePathWithinOutput() error = %v", err)
	}
	if !strings.HasPrefix(resolved, outputDir+string(filepath.Separator)) {
		t.Fatalf("resolved path %q is outside output dir %q", resolved, outputDir)
	}
}

func TestResolveLocalSegmentPathRejectsInvalid(t *testing.T) {
	outputDir := t.TempDir()
	cases := []string{
		"",
		"/etc/passwd",
		"..\\segment.ts",
		"../segment.ts",
		"segment.m3u8",
	}
	for _, in := range cases {
		t.Run(strings.ReplaceAll(in, "/", "_"), func(t *testing.T) {
			if _, err := ResolveLocalSegmentPath(outputDir, in); err == nil {
				t.Fatalf("ResolveLocalSegmentPath(%q) expected error", in)
			}
		})
	}
}

func TestBuildRemoteObjectKey(t *testing.T) {
	key, err := BuildRemoteObjectKey("camera-1", "2026/04/08/10/segment.ts")
	if err != nil {
		t.Fatalf("BuildRemoteObjectKey() error = %v", err)
	}
	if key != "camera-1/2026/04/08/10/segment.ts" {
		t.Fatalf("BuildRemoteObjectKey() = %q", key)
	}
}

func TestJoinRemotePrefixAvoidsDoublePrefix(t *testing.T) {
	key := joinRemotePrefix("streams", "streams/camera-1/segment.ts")
	if key != "streams/camera-1/segment.ts" {
		t.Fatalf("joinRemotePrefix() = %q", key)
	}
}

func TestLocalBackendOpen(t *testing.T) {
	backend := NewLocalBackend()
	sc := &config.StreamConfig{
		StreamUID: "cam1",
		OutputDir: t.TempDir(),
	}

	t.Run("missing file returns ErrNotFound", func(t *testing.T) {
		_, err := backend.OpenSegment(sc, "2026/04/07/19/missing.ts")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("OpenSegment() error = %v, want ErrNotFound", err)
		}
	})

	t.Run("existing file opens segment object", func(t *testing.T) {
		relPath := "2026/04/07/19/segment.ts"
		fullPath, err := ResolveLocalSegmentPath(sc.OutputDir, relPath)
		if err != nil {
			t.Fatalf("ResolveLocalSegmentPath() error = %v", err)
		}
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("MkdirAll() error = %v", err)
		}
		content := []byte("test-segment")
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}

		obj, err := backend.OpenSegment(sc, relPath)
		if err != nil {
			t.Fatalf("OpenSegment() error = %v", err)
		}
		defer obj.Reader.Close()

		if obj.Name != "segment.ts" {
			t.Fatalf("obj.Name = %q, want %q", obj.Name, "segment.ts")
		}
		if obj.Size != int64(len(content)) {
			t.Fatalf("obj.Size = %d, want %d", obj.Size, len(content))
		}
		if obj.ModTime.IsZero() || obj.ModTime.After(time.Now().Add(time.Second)) {
			t.Fatalf("obj.ModTime looks invalid: %v", obj.ModTime)
		}
	})
}

func TestShouldAttemptHintFallback(t *testing.T) {
	if !ShouldAttemptHintFallback(ErrNotFound) {
		t.Fatal("ErrNotFound must allow hint fallback")
	}
	if !ShouldAttemptHintFallback(Retryable(errors.New("transient io"))) {
		t.Fatal("retryable errors must allow hint fallback")
	}
	if ShouldAttemptHintFallback(ErrInvalidPath) {
		t.Fatal("invalid path must not allow hint fallback")
	}
	if ShouldAttemptHintFallback(errors.New("permission denied")) {
		t.Fatal("non-retryable errors must not allow hint fallback")
	}
}
