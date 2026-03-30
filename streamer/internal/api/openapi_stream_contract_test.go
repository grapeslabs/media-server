package api

import (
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
		})
	}
}
