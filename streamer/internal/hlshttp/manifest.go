package hlshttp

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"videostream/internal/logging"
	"videostream/internal/validation"

	"videostream/internal/config"
	"videostream/internal/hlsarchive"
)

// sends a JSON error response with the given status code.
func writeJSONError(w http.ResponseWriter, status int, errStr string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":"%s"}`, errStr)
}

// serves the current live HLS manifest.
func ServeLiveManifest(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig) {
	path := filepath.Join(sc.OutputDir, "index.m3u8")
	http.ServeFile(w, r, path)
}

// generates and serves an HLS manifest based on a time range.
func ServeArchiveManifest(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig) {
	logging.Debugf("hls.archive.start stream=%s params=%s", sc.StreamUID, r.URL.RawQuery)
	if sc != nil && sc.ArchiveDisabled {
		logging.Debugf("hls.archive.disabled stream=%s", sc.StreamUID)
		writeJSONError(w, http.StatusBadRequest, "archive disabled")
		return
	}

	startStr := r.URL.Query().Get("startTime")
	if startStr == "" {
		startStr = r.URL.Query().Get("start_time")
	}
	endStr := r.URL.Query().Get("endTime")
	if endStr == "" {
		endStr = r.URL.Query().Get("end_time")
	}

	if startStr == "" || endStr == "" {
		logging.Debugf("hls.archive.err missing_time_params stream=%s", sc.StreamUID)
		writeJSONError(w, http.StatusBadRequest, "startTime and endTime are required")
		return
	}

	start, err := validation.ParseArchiveTime(startStr)
	if err != nil {
		logging.Debugf("hls.archive.err invalid_start stream=%s input=%q", sc.StreamUID, startStr)
		writeJSONError(w, http.StatusBadRequest, "invalid startTime")
		return
	}

	end, err := validation.ParseArchiveTime(endStr)
	if err != nil {
		logging.Debugf("hls.archive.err invalid_end stream=%s input=%q", sc.StreamUID, endStr)
		writeJSONError(w, http.StatusBadRequest, "invalid endTime")
		return
	}

	start = start.In(time.Local)
	end = end.In(time.Local)

	if !start.Before(end) {
		logging.Debugf("hls.archive.err start_ge_end stream=%s start=%s end=%s", sc.StreamUID, start.Format(time.RFC3339), end.Format(time.RFC3339))
		writeJSONError(w, http.StatusBadRequest, "startTime must be before endTime")
		return
	}

	outDir := sc.OutputDir
	logging.Debugf("hls.archive.info stream=%s output_dir=%s start=%s end=%s", sc.StreamUID, outDir, start.Format(time.RFC3339), end.Format(time.RFC3339))

	m3u8, genErr := hlsarchive.GenerateArchiveManifest(sc, start, end)
	if genErr != nil {
		if genErr.Error() == "no segments in range" {
			logging.Debugf("hls.archive.nomatch stream=%s start=%s end=%s", sc.StreamUID, start.Format(time.RFC3339), end.Format(time.RFC3339))
			writeJSONError(w, http.StatusNotFound, "No segments in the requested time range")
			return
		}
		logging.Errorf("hls.archive.err generate_failed stream=%s err=%v", sc.StreamUID, genErr)
		writeJSONError(w, http.StatusInternalServerError, "Internal Server Error")
		return
	}

	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = w.Write([]byte(m3u8))
}

// serves a specific HLS media segment (.ts file).
func ServeSegment(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, relPath string) {
	fullPath := filepath.Join(sc.OutputDir, relPath)
	fullPath = filepath.Clean(fullPath)

	outDirAbs, err := filepath.Abs(filepath.Clean(sc.OutputDir))
	if err != nil {
		logging.Errorf("hls.segment.err resolve_outdir stream=%s err=%v", sc.StreamUID, err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	fullPathAbs, err := filepath.Abs(fullPath)
	if err != nil {
		logging.Warnf("hls.segment.err resolve_fullpath stream=%s rel=%s err=%v", sc.StreamUID, relPath, err)
		writeJSONError(w, http.StatusBadRequest, "invalid path")
		return
	}

	if fullPathAbs != outDirAbs && !strings.HasPrefix(fullPathAbs, outDirAbs+string(filepath.Separator)) {
		writeJSONError(w, http.StatusForbidden, "forbidden")
		return
	}

	if !strings.HasSuffix(fullPathAbs, ".ts") {
		writeJSONError(w, http.StatusBadRequest, "only .ts allowed")
		return
	}

	http.ServeFile(w, r, fullPathAbs)
}
