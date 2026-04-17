package api

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestOpenAPIStreamOperationsDocumentExpectedResponses(t *testing.T) {
	spec := readOpenAPISpec(t)

	cases := []struct {
		name         string
		pathMarker   string
		methodMarker string
		responses    []string
	}{
		{
			name:         "stream list",
			pathMarker:   "  /api/v1/stream/list:",
			methodMarker: "\n    get:",
			responses:    []string{`"200":`, `"405":`},
		},
		{
			name:         "stream get",
			pathMarker:   "  /api/v1/stream/get:",
			methodMarker: "\n    get:",
			responses:    []string{`"200":`, `"400":`, `"404":`, `"405":`},
		},
		{
			name:         "stream add",
			pathMarker:   "  /api/v1/stream/add:",
			methodMarker: "\n    post:",
			responses:    []string{`"200":`, `"400":`, `"405":`},
		},
		{
			name:         "stream update",
			pathMarker:   "  /api/v1/stream/update:",
			methodMarker: "\n    post:",
			responses:    []string{`"200":`, `"400":`, `"404":`, `"405":`},
		},
		{
			name:         "stream pause",
			pathMarker:   "  /api/v1/stream/pause:",
			methodMarker: "\n    post:",
			responses:    []string{`"200":`, `"400":`, `"404":`, `"405":`},
		},
		{
			name:         "stream resume",
			pathMarker:   "  /api/v1/stream/resume:",
			methodMarker: "\n    post:",
			responses:    []string{`"200":`, `"400":`, `"404":`, `"405":`},
		},
		{
			name:         "stream delete",
			pathMarker:   "  /api/v1/stream/del:",
			methodMarker: "\n    delete:",
			responses:    []string{`"200":`, `"400":`, `"404":`, `"405":`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pathBlock := extractBlock(t, spec, tc.pathMarker)
			methodBlock := blockFromMarker(t, pathBlock, tc.methodMarker)
			for _, code := range tc.responses {
				if !strings.Contains(methodBlock, code) {
					t.Fatalf("%s must document response %s", tc.name, code)
				}
			}
			for _, unexpected := range []string{`"409":`, `"500":`} {
				if strings.Contains(methodBlock, unexpected) {
					t.Fatalf("%s must not document unexpected response %s", tc.name, unexpected)
				}
			}
			gotCodes := documentedResponseCodes(methodBlock)
			wantCodes := responseCodeNumbers(tc.responses)
			if !sameIntSlice(gotCodes, wantCodes) {
				t.Fatalf("%s documented response codes mismatch: got=%v want=%v", tc.name, gotCodes, wantCodes)
			}
		})
	}
}

func documentedResponseCodes(methodBlock string) []int {
	matches := regexp.MustCompile(`(?m)^ {8}"(\d{3})":`).FindAllStringSubmatch(methodBlock, -1)
	codes := make([]int, 0, len(matches))
	for _, match := range matches {
		code, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		codes = append(codes, code)
	}
	sort.Ints(codes)
	return codes
}

func responseCodeNumbers(markers []string) []int {
	codes := make([]int, 0, len(markers))
	for _, marker := range markers {
		code, err := strconv.Atoi(strings.Trim(marker, `":`))
		if err != nil {
			continue
		}
		codes = append(codes, code)
	}
	sort.Ints(codes)
	return codes
}

func sameIntSlice(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func extractSchemaBlock(t *testing.T, spec, schemaName string) string {
	t.Helper()
	marker := "    " + schemaName + ":"
	start := strings.Index(spec, marker)
	if start < 0 {
		t.Fatalf("schema marker %q not found", marker)
	}
	lines := strings.Split(spec[start:], "\n")
	if len(lines) == 0 {
		t.Fatalf("schema %q block is empty", schemaName)
	}
	blockLines := make([]string, 0, len(lines))
	for idx, line := range lines {
		if idx > 0 && strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "      ") {
			break
		}
		blockLines = append(blockLines, line)
	}
	return strings.Join(blockLines, "\n")
}

func TestOpenAPIStreamSchemasDocumentOffloadPolicy(t *testing.T) {
	spec := readOpenAPISpec(t)

	archiveSchema := extractSchemaBlock(t, spec, "StreamArchiveInfo")
	for _, marker := range []string{
		"archive_offload_backend:",
		"archive_local_retention_hours:",
		"minimum: 0",
	} {
		if !strings.Contains(archiveSchema, marker) {
			t.Fatalf("StreamArchiveInfo must include %q", marker)
		}
	}

	streamAddSchema := extractSchemaBlock(t, spec, "StreamAddRequest")
	for _, marker := range []string{
		"archive_offload_backend:",
		"archive_local_retention_hours:",
	} {
		if !strings.Contains(streamAddSchema, marker) {
			t.Fatalf("StreamAddRequest must include %q", marker)
		}
	}
}

func TestStorageBackendCRUDRoutesNotExposed(t *testing.T) {
	spec := readOpenAPISpec(t)

	for _, pathMarker := range []string{
		"\n  /api/v1/storage-backends/list:",
		"\n  /api/v1/storage-backends/get:",
		"\n  /api/v1/storage-backends/add:",
		"\n  /api/v1/storage-backends/update:",
		"\n  /api/v1/storage-backends/del:",
	} {
		if strings.Contains(spec, pathMarker) {
			t.Fatalf("OpenAPI must not document runtime storage backend CRUD path %q", strings.TrimSpace(pathMarker))
		}
	}
}
