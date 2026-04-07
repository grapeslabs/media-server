package api

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"videostream/internal/logging"

	"videostream/internal/apihelper"
	"videostream/internal/stream"
)

var (
	rtspArchivePattern = regexp.MustCompile(`^/api/v1/stream/rtsp/([A-Za-z0-9._-]+)/rtsp-(\d+)-(\d+)$`)
)

func registerRTSPArchiveHandlers(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/stream/rtsp/", handleRTSPArchiveRequest)
}

func handleRTSPArchiveRequest(w http.ResponseWriter, r *http.Request) {
	logging.Debugf("rtsp_archive.request method=%s remote=%s path=%s query=%s", r.Method, r.RemoteAddr, r.URL.Path, r.URL.RawQuery)

	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}

	m := rtspArchivePattern.FindStringSubmatch(r.URL.Path)
	if m == nil {
		logging.Debugf("rtsp_archive.bad_path path=%s", r.URL.Path)
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid path format"})
		return
	}

	uid := m[1]
	tsStr := m[2]
	durStr := m[3]

	ts, _ := strconv.ParseInt(tsStr, 10, 64)
	dur, _ := strconv.Atoi(durStr)

	sc, found := apihelper.GlobalConfigManager.FindStreamByUID(uid)
	if !found {
		logging.Debugf("rtsp_archive.stream_not_found uid=%s", uid)
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "stream not found"})
		return
	}
	if sc.ArchiveDisabled {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "archive disabled"})
		return
	}

	mountPath, err := stream.StartArchiveStream(&sc, ts, dur)
	if err != nil {
		logging.Errorf("rtsp_archive.start_error uid=%s ts=%d dur=%d err=%v", uid, ts, dur, err)
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: err.Error()})
		return
	}

	host := r.Host
	if colon := strings.Index(host, ":"); colon != -1 {
		host = host[:colon]
	}

	// Get RTSP port from config
	cfg := apihelper.GlobalConfigManager.GetConfig()
	rtspPort := ""
	if cfg.RTSPAddress != "" {
		if colon := strings.LastIndex(cfg.RTSPAddress, ":"); colon != -1 {
			rtspPort = cfg.RTSPAddress[colon+1:]
		}
	}
	if rtspPort == "" {
		logging.Errorf("rtsp_archive.error: rtsp_address not configured or invalid")
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "RTSP server port not configured"})
		return
	}
	rtspURL := fmt.Sprintf("rtsp://%s:%s/%s", host, rtspPort, mountPath)
	logging.Infof("rtsp_archive.create ok uid=%s ts=%d dur=%d mount=%s remote=%s",
		uid, ts, dur, mountPath, r.RemoteAddr)

	writeJSON(w, http.StatusOK, apiResponse{
		Status: "ok",
		Data: map[string]string{
			"url": rtspURL,
		},
	})
}
