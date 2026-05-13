package hlshttp

import (
	"errors"
	"fmt"
	"net/http"
	"time"
	"videostream/internal/archivestorage"
	"videostream/internal/logging"
	"videostream/internal/validation"

	"videostream/internal/config"
	"videostream/internal/hlsarchive"
	"videostream/internal/hlswriter"
)

// sends a JSON error response with the given status code.
func writeJSONError(w http.ResponseWriter, status int, errStr string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":"%s"}`, errStr)
}

// serves the current live HLS manifest.
func ServeLiveManifest(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig) {
	content, ok := hlswriter.LoadLiveManifestContent(sc)
	if !ok {
		http.Error(w, "Live manifest not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = w.Write([]byte(content))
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
	resolver := archivestorage.DefaultResolverSnapshot()
	if resolver == nil {
		writeJSONError(w, http.StatusInternalServerError, "storage resolver not configured")
		return
	}
	obj, err := resolver.OpenSegment(sc, relPath)
	if err != nil {
		primaryErr := err
		if archivestorage.ShouldAttemptHintFallback(primaryErr) {
			hints, hintErr := hlsarchive.BuildResolverHintsByRelativePath(sc, relPath)
			if hintErr != nil {
				logging.Errorf("hls.segment.err hints stream=%s rel=%s err=%v", sc.StreamUID, relPath, hintErr)
				writeJSONError(w, http.StatusInternalServerError, "internal server error")
				return
			}
			obj, err = resolver.OpenSegmentWithHintsOnly(sc, archivestorage.OpenRequest{
				RelativePath: relPath,
				Hints:        hints,
			})
			if err != nil && errors.Is(err, archivestorage.ErrNotFound) && shouldPreservePrimaryHintFallbackError(primaryErr) {
				err = primaryErr
			}
		}
	}
	if err != nil {
		status, message := mapSegmentOpenError(err)
		if status >= http.StatusInternalServerError {
			logging.Errorf("hls.segment.err open stream=%s rel=%s err=%v", sc.StreamUID, relPath, err)
		} else {
			logging.Warnf("hls.segment.err open stream=%s rel=%s err=%v", sc.StreamUID, relPath, err)
		}
		writeJSONError(w, status, message)
		return
	}
	defer obj.Reader.Close()

	if obj.ContentType != "" {
		w.Header().Set("Content-Type", obj.ContentType)
	}
	if obj.Size >= 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", obj.Size))
	}
	http.ServeContent(w, r, obj.Name, obj.ModTime, obj.Reader)
}

func mapSegmentOpenError(err error) (int, string) {
	if errors.Is(err, archivestorage.ErrNotFound) {
		return http.StatusNotFound, "segment not found"
	}
	if errors.Is(err, archivestorage.ErrInvalidPath) {
		return http.StatusBadRequest, "invalid path"
	}
	return http.StatusInternalServerError, "internal server error"
}

func shouldPreservePrimaryHintFallbackError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, archivestorage.ErrNotFound) || errors.Is(err, archivestorage.ErrInvalidPath) {
		return false
	}
	return archivestorage.ShouldAttemptHintFallback(err)
}
