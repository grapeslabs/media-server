package api

import (
	"bytes"
	"net/http"
	"runtime/debug"
	"strings"
	"videostream/internal/logging"

	"videostream/internal/hlshttp"
)

// sets up the HLS-specific HTTP routes.
func registerHLSHandlers(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/stream/", handleStreamHLS)
}

// wraps http.ResponseWriter to capture status and body for logging.
type loggingResponseWriter struct {
	http.ResponseWriter
	status int
	buf    *bytes.Buffer
}

func newLoggingResponseWriter(w http.ResponseWriter) *loggingResponseWriter {
	return &loggingResponseWriter{
		ResponseWriter: w,
		status:         0,
		buf:            &bytes.Buffer{},
	}
}

func (l *loggingResponseWriter) WriteHeader(code int) {
	l.status = code
	l.ResponseWriter.WriteHeader(code)
}

func (l *loggingResponseWriter) Write(b []byte) (int, error) {
	if l.status == 0 {
		l.status = http.StatusOK
	}
	const capSize = 32 * 1024
	if l.buf.Len() < capSize {
		remaining := capSize - l.buf.Len()
		if remaining > len(b) {
			l.buf.Write(b)
		} else {
			l.buf.Write(b[:remaining])
		}
	}
	return l.ResponseWriter.Write(b)
}

// routes HLS manifest and segment requests.
func handleStreamHLS(w http.ResponseWriter, r *http.Request) {
	logging.Debugf("http.request method=%s remote=%s path=%s query=%s", r.Method, r.RemoteAddr, r.URL.Path, r.URL.RawQuery)

	defer func() {
		if rec := recover(); rec != nil {
			logging.Criticalf("http.panic %v\n%s", rec, debug.Stack())
			writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "internal server error"})
		}
	}()

	path := strings.TrimPrefix(r.URL.Path, "/api/v1/stream/")
	if path == "" || strings.HasPrefix(path, "/") {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid path"})
		return
	}

	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "stream_uid required"})
		return
	}

	uid := parts[0]
	kind := parts[1]
	rest := ""
	if len(parts) == 3 {
		rest = parts[2]
	}

	cm := currentConfigManager()
	if cm == nil {
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "config manager not initialized"})
		return
	}
	sc, found := cm.FindStreamByUID(uid)
	if !found {
		logging.Debugf("hls.route stream_not_found stream_uid=%s", uid)
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "stream not found"})
		return
	}
	if kind == "archive" && sc.ArchiveDisabled {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "archive disabled"})
		return
	}

	switch {
	case kind == "live" && rest == "index.m3u8":
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
			return
		}
		lrw := newLoggingResponseWriter(w)
		hlshttp.ServeLiveManifest(lrw, r, &sc)
		if lrw.status >= 500 {
			logging.Infof("hls.handler.live response status=%d body=%q", lrw.status, lrw.buf.String())
		} else if lrw.status >= 400 {
			logging.Debugf("hls.handler.live response status=%d body=%q", lrw.status, lrw.buf.String())
		}
	case kind == "archive" && (rest == "download" || strings.HasPrefix(rest, "download/") || strings.HasPrefix(rest, "status/")):
		logging.Debugf("hls.route archive_api stream=%s query=%s", uid, r.URL.RawQuery)
		HandleArchiveAPI(w, r, &sc, rest)
	case kind == "archive" && strings.HasPrefix(rest, "index.m3u8"):
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
			return
		}
		logging.Debugf("hls.route archive_request stream=%s query=%s", uid, r.URL.RawQuery)
		lrw := newLoggingResponseWriter(w)
		hlshttp.ServeArchiveManifest(lrw, r, &sc)
		if lrw.status >= 500 {
			logging.Infof("hls.handler.archive response status=%d body=%q", lrw.status, lrw.buf.String())
		} else if lrw.status >= 400 {
			logging.Debugf("hls.handler.archive response status=%d body=%q", lrw.status, lrw.buf.String())
		}
	case (kind == "live" || kind == "archive") && strings.HasSuffix(rest, ".ts"):
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
			return
		}
		hlshttp.ServeSegment(w, r, &sc, rest)
	default:
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "not found"})
	}
}
