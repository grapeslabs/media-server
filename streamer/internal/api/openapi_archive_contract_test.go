package api

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func readOpenAPISpec(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
	specPath := filepath.Join(root, "docs", "openapi.yaml")
	data, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read OpenAPI spec failed: %v", err)
	}
	return string(data)
}

func extractBlock(t *testing.T, source, marker string) string {
	t.Helper()
	start := strings.Index(source, marker)
	if start < 0 {
		t.Fatalf("marker %q not found", marker)
	}
	tail := source[start:]
	nextPath := strings.Index(tail[1:], "\n  /")
	nextComponents := strings.Index(tail[1:], "\ncomponents:")
	endOffset := -1
	if nextPath >= 0 {
		endOffset = nextPath + 1
	}
	if nextComponents >= 0 && (endOffset < 0 || nextComponents+1 < endOffset) {
		endOffset = nextComponents + 1
	}
	if endOffset < 0 {
		return tail
	}
	return tail[:endOffset]
}

func blockFromMarker(t *testing.T, source, marker string) string {
	t.Helper()
	start := strings.Index(source, marker)
	if start < 0 {
		t.Fatalf("marker %q not found", marker)
	}
	return source[start:]
}

func TestOpenAPIArchiveCreateDocuments404(t *testing.T) {
	spec := readOpenAPISpec(t)
	pathBlock := extractBlock(t, spec, "  /api/v1/stream/{stream_uid}/archive/download:")
	postBlock := blockFromMarker(t, pathBlock, "\n    post:")
	if !strings.Contains(postBlock, "\"404\":") {
		t.Fatalf("archive create operation must document 404 response")
	}
}

func TestOpenAPIArchiveStatusDocuments400(t *testing.T) {
	spec := readOpenAPISpec(t)
	pathBlock := extractBlock(t, spec, "  /api/v1/stream/{stream_uid}/archive/status/{request_id}:")
	getBlock := blockFromMarker(t, pathBlock, "\n    get:")
	if !strings.Contains(getBlock, "\"400\":") {
		t.Fatalf("archive status operation must document 400 response")
	}
}

func TestOpenAPIArchiveDeleteDocuments400(t *testing.T) {
	spec := readOpenAPISpec(t)
	pathBlock := extractBlock(t, spec, "  /api/v1/stream/{stream_uid}/archive/download/{request_id}:")
	deleteBlock := blockFromMarker(t, pathBlock, "\n    delete:")
	if !strings.Contains(deleteBlock, "\"400\":") {
		t.Fatalf("archive delete operation must document 400 response")
	}
	if !strings.Contains(deleteBlock, "\"404\":") {
		t.Fatalf("archive delete operation must document 404 response")
	}
}
