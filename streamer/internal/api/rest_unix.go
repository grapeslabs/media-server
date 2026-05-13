package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"videostream/internal/apihelper"
	"videostream/internal/archiveindex"
	"videostream/internal/config"
	"videostream/internal/hlsbitrate"
	"videostream/internal/logging"
	"videostream/internal/validation"

	sentryhttp "github.com/getsentry/sentry-go/http"
	"github.com/google/uuid"
)

type apiResponse struct {
	Status string      `json:"status"`
	Data   interface{} `json:"data,omitempty"`
	Error  string      `json:"error,omitempty"`
}

type apiStatusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *apiStatusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func withManagementAPILogging(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &apiStatusRecorder{ResponseWriter: w, status: http.StatusOK}
		handler(rec, r)
		msg := fmt.Sprintf(
			"api.request method=%s remote=%s path=%s query=%s status=%d dur_ms=%d",
			r.Method,
			r.RemoteAddr,
			r.URL.Path,
			r.URL.RawQuery,
			rec.status,
			time.Since(started).Milliseconds(),
		)
		isReadOnlyGet := r.Method == http.MethodGet &&
			(r.URL.Path == "/api/v1/stream/list" || r.URL.Path == "/api/v1/stream/get")
		if isReadOnlyGet {
			logging.Debug(msg)
		} else {
			logging.Info(msg)
		}
	}
}

var (
	restMu           sync.Mutex
	restTCPServer    *http.Server
	restUnixServer   *http.Server
	restUnixListener net.Listener
	restUnixPath     string
)

const unixSocketFileMode = 0o660

var (
	archiveRemovalRetryDelay           = 2 * time.Second
	archiveRemovalStableChecksRequired = 10
	deferredStopRetryDelay             = 2 * time.Second
	deferredStopMaxAttempts            = 30
)

const (
	archiveIndexDBFileName   = "archive.db"
	restReadHeaderTimeout    = 5 * time.Second
	restIdleTimeout          = 2 * time.Minute
	restMaxHeaderBytes       = 1 << 20
	archiveRemovalQueryBatch = 512
)

// sends a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// returns a list of all configured streams.
func handleListStreamsHTTP(w http.ResponseWriter, r *http.Request) {
	cm, ok := requireConfigManager(w)
	if !ok {
		return
	}
	cfg := cm.GetConfig()
	list := make([]map[string]interface{}, 0, len(cfg.Streams))
	for _, s := range cfg.Streams {
		bitrateKbps := int64(0)
		if s.EnableHLS {
			bitrateKbps = hlsbitrate.GetBitrateKbps(s.StreamUID)
		}
		streamInfo := map[string]interface{}{
			"stream_uid":            s.StreamUID,
			"url":                   s.InputURL,
			"output_dir":            s.OutputDir,
			"segment_duration":      s.SegmentDuration,
			"mount_path":            s.MountPath,
			"transcode_mount_path":  s.TranscodeMountPath,
			"enable_hls":            s.EnableHLS,
			"enable_rtsp":           s.EnableRTSP,
			"transcode_video_codec": s.TranscodeVideoCodec,
			"transcode_audio_codec": s.TranscodeAudioCodec,
			"archive": map[string]interface{}{
				"depthHours":                    s.ArchiveDepthHours,
				"disabled":                      s.ArchiveDisabled,
				"archive_offload_backend":       s.ArchiveOffloadBackend,
				"archive_local_retention_hours": s.ArchiveLocalRetentionHours,
			},
			"bitrate_kbps": bitrateKbps,
		}
		list = append(list, streamInfo)
	}
	writeJSON(w, http.StatusOK, apiResponse{Status: "ok", Data: map[string]interface{}{"count": len(list), "streams": list}})
}

// returns configuration for a single stream by UID.
func handleGetStreamHTTP(w http.ResponseWriter, r *http.Request) {
	cm, ok := requireConfigManager(w)
	if !ok {
		return
	}
	uid := r.URL.Query().Get("stream_uid")
	if uid == "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "stream_uid required"})
		return
	}
	sc, found := cm.FindStreamByUID(uid)
	if !found {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "stream not found"})
		return
	}
	bitrateKbps := int64(0)
	if sc.EnableHLS {
		bitrateKbps = hlsbitrate.GetBitrateKbps(sc.StreamUID)
	}
	streamInfo := map[string]interface{}{
		"stream_uid":            sc.StreamUID,
		"url":                   sc.InputURL,
		"output_dir":            sc.OutputDir,
		"segment_duration":      sc.SegmentDuration,
		"mount_path":            sc.MountPath,
		"transcode_mount_path":  sc.TranscodeMountPath,
		"enable_hls":            sc.EnableHLS,
		"enable_rtsp":           sc.EnableRTSP,
		"transcode_video_codec": sc.TranscodeVideoCodec,
		"transcode_audio_codec": sc.TranscodeAudioCodec,
		"archive": map[string]interface{}{
			"depthHours":                    sc.ArchiveDepthHours,
			"disabled":                      sc.ArchiveDisabled,
			"archive_offload_backend":       sc.ArchiveOffloadBackend,
			"archive_local_retention_hours": sc.ArchiveLocalRetentionHours,
		},
		"bitrate_kbps": bitrateKbps,
	}
	writeJSON(w, http.StatusOK, apiResponse{Status: "ok", Data: map[string]interface{}{"stream": streamInfo}})
}

// decodes a JSON request body into the provided value.
func readJSONBody(r *http.Request, v interface{}) error {
	const maxBody = 1 << 20 // 1MB
	r.Body = http.MaxBytesReader(nil, r.Body, maxBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return io.ErrUnexpectedEOF
	}
	var tail interface{}
	if err := dec.Decode(&tail); err != io.EOF {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// adds a new stream to the configuration.
func handleAddStreamHTTP(w http.ResponseWriter, r *http.Request) {
	cm, ok := requireConfigManager(w)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	var input struct {
		URL                string `json:"url"`
		StreamUID          string `json:"stream_uid,omitempty"`
		OutputDir          string `json:"output_dir,omitempty"`
		SegmentDuration    *int   `json:"segment_duration,omitempty"`
		MountPath          string `json:"mount_path,omitempty"`
		TranscodeMountPath string `json:"transcode_mount_path,omitempty"`
		EnableHLS          bool   `json:"enable_hls"`
		EnableRTSP         bool   `json:"enable_rtsp"`

		TranscodeVideoCodec        string `json:"transcode_video_codec,omitempty"`
		TranscodeAudioCodec        string `json:"transcode_audio_codec,omitempty"`
		ArchiveDepthHours          int    `json:"depthHours,omitempty"`
		ArchiveDisabled            bool   `json:"archive_disabled,omitempty"`
		ArchiveOffloadBackend      string `json:"archive_offload_backend,omitempty"`
		ArchiveLocalRetentionHours int    `json:"archive_local_retention_hours,omitempty"`
	}
	if err := readJSONBody(r, &input); err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid json: " + err.Error()})
		return
	}
	if input.URL == "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "url is required"})
		return
	}
	if !validation.ValidateInputURL(input.URL) {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid input url"})
		return
	}
	uid := input.StreamUID
	if uid == "" {
		uid = uuid.NewString()
	}
	if !validation.ValidateStreamUID(uid) {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid stream_uid format"})
		return
	}
	if input.SegmentDuration != nil && !validation.ValidateSegmentDuration(*input.SegmentDuration) {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "segment_duration must be integer in range [4..59]"})
		return
	}
	segmentDuration := validation.DefaultSegmentDuration
	if input.SegmentDuration != nil {
		segmentDuration = *input.SegmentDuration
	}

	sc := config.StreamConfig{
		StreamUID:                  uid,
		InputURL:                   input.URL,
		OutputDir:                  input.OutputDir,
		SegmentDuration:            segmentDuration,
		MountPath:                  input.MountPath,
		TranscodeMountPath:         input.TranscodeMountPath,
		EnableHLS:                  input.EnableHLS,
		EnableRTSP:                 input.EnableRTSP,
		ArchiveDepthHours:          input.ArchiveDepthHours,
		ArchiveDisabled:            input.ArchiveDisabled,
		ArchiveOffloadBackend:      input.ArchiveOffloadBackend,
		ArchiveLocalRetentionHours: input.ArchiveLocalRetentionHours,
		TranscodeVideoCodec:        input.TranscodeVideoCodec,
		TranscodeAudioCodec:        input.TranscodeAudioCodec,
	}
	isNew, stored, err := cm.SaveStream(sc, apihelper.StreamSaveModeAdd)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: err.Error()})
		return
	}
	expectedRevision := cm.CurrentStreamRevision(stored.StreamUID)
	if err := cm.SaveToDisk(); err != nil {
		logging.Errorf("api.stream.add save_config_err uid=%s remote=%s err=%v", uid, r.RemoteAddr, err)
		if removed := cm.RemoveStream(stored.StreamUID); !removed {
			logging.Errorf("api.stream.add rollback_remove_failed uid=%s remote=%s", uid, r.RemoteAddr)
		}
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "failed to persist config"})
		return
	}
	if isNew {
		go apihelper.StartStreamWithSnapshot(cm, stored, expectedRevision)
	}
	syncOffloadStreamRegistration(stored)
	logging.Infof("api.stream.add ok uid=%s remote=%s", uid, r.RemoteAddr)
	writeJSON(w, http.StatusOK, apiResponse{Status: "ok", Data: map[string]string{"stream_uid": uid}})
}

// stops a running stream.
func handlePauseStreamHTTP(w http.ResponseWriter, r *http.Request) {
	cm, ok := requireConfigManager(w)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	var in struct {
		StreamUID string `json:"stream_uid"`
	}
	if err := readJSONBody(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid json: " + err.Error()})
		return
	}
	if in.StreamUID == "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "stream_uid required"})
		return
	}
	if !cm.IsStreamExists(in.StreamUID) {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "not found"})
		return
	}
	apihelper.StopStream(in.StreamUID)
	logging.Infof("api.stream.pause ok uid=%s remote=%s", in.StreamUID, r.RemoteAddr)
	writeJSON(w, http.StatusOK, apiResponse{Status: "ok"})
}

// starts a paused stream.
func handleResumeStreamHTTP(w http.ResponseWriter, r *http.Request) {
	cm, ok := requireConfigManager(w)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	var in struct {
		StreamUID string `json:"stream_uid"`
	}
	if err := readJSONBody(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid json: " + err.Error()})
		return
	}
	if in.StreamUID == "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "stream_uid required"})
		return
	}
	if !cm.IsStreamExists(in.StreamUID) {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "not found"})
		return
	}
	stored, found := cm.FindStreamByUID(in.StreamUID)
	if !found {
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "internal error"})
		return
	}
	syncOffloadStreamRegistration(stored)
	expectedRevision := cm.CurrentStreamRevision(stored.StreamUID)
	go apihelper.StartStreamWithSnapshot(cm, stored, expectedRevision)
	logging.Infof("api.stream.resume ok uid=%s remote=%s", in.StreamUID, r.RemoteAddr)
	writeJSON(w, http.StatusOK, apiResponse{Status: "ok"})
}

// updates an existing stream's configuration.
func handleUpdateStreamHTTP(w http.ResponseWriter, r *http.Request) {
	cm, ok := requireConfigManager(w)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	var input struct {
		StreamUID          string  `json:"stream_uid"`
		URL                *string `json:"url,omitempty"`
		OutputDir          *string `json:"output_dir,omitempty"`
		SegmentDuration    *int    `json:"segment_duration,omitempty"`
		MountPath          *string `json:"mount_path,omitempty"`
		TranscodeMountPath *string `json:"transcode_mount_path,omitempty"`
		EnableHLS          *bool   `json:"enable_hls,omitempty"`
		EnableRTSP         *bool   `json:"enable_rtsp,omitempty"`

		TranscodeVideoCodec        *string `json:"transcode_video_codec,omitempty"`
		TranscodeAudioCodec        *string `json:"transcode_audio_codec,omitempty"`
		ArchiveDepthHours          *int    `json:"depthHours,omitempty"`
		ArchiveDisabled            *bool   `json:"archive_disabled,omitempty"`
		ArchiveOffloadBackend      *string `json:"archive_offload_backend,omitempty"`
		ArchiveLocalRetentionHours *int    `json:"archive_local_retention_hours,omitempty"`
	}
	if err := readJSONBody(r, &input); err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid json: " + err.Error()})
		return
	}
	if input.StreamUID == "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "stream_uid required"})
		return
	}
	if !validation.ValidateStreamUID(input.StreamUID) {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid stream_uid format"})
		return
	}
	if !cm.IsStreamExists(input.StreamUID) {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "not found"})
		return
	}
	prev, prevFound := cm.FindStreamByUID(input.StreamUID)
	if !prevFound {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "not found"})
		return
	}
	oldOutputDir := prev.OutputDir
	if input.URL != nil && *input.URL == "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "url is required"})
		return
	}
	if input.URL != nil && !validation.ValidateInputURL(*input.URL) {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid input url"})
		return
	}
	if input.SegmentDuration != nil && !validation.ValidateSegmentDuration(*input.SegmentDuration) {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "segment_duration must be integer in range [4..59]"})
		return
	}

	updated := prev
	if input.URL != nil {
		updated.InputURL = *input.URL
	}
	if updated.InputURL == "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "url is required"})
		return
	}
	if !validation.ValidateInputURL(updated.InputURL) {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid input url"})
		return
	}
	if input.OutputDir != nil {
		updated.OutputDir = *input.OutputDir
	}
	if input.SegmentDuration != nil {
		updated.SegmentDuration = *input.SegmentDuration
	}
	if input.MountPath != nil {
		updated.MountPath = *input.MountPath
	}
	if input.TranscodeMountPath != nil {
		updated.TranscodeMountPath = *input.TranscodeMountPath
	}
	if input.EnableHLS != nil {
		updated.EnableHLS = *input.EnableHLS
	}
	if input.EnableRTSP != nil {
		updated.EnableRTSP = *input.EnableRTSP
	}
	if input.ArchiveDepthHours != nil {
		updated.ArchiveDepthHours = *input.ArchiveDepthHours
	}
	if input.ArchiveDisabled != nil {
		updated.ArchiveDisabled = *input.ArchiveDisabled
	}
	if input.ArchiveOffloadBackend != nil {
		updated.ArchiveOffloadBackend = *input.ArchiveOffloadBackend
	}
	if input.ArchiveLocalRetentionHours != nil {
		updated.ArchiveLocalRetentionHours = *input.ArchiveLocalRetentionHours
	}
	if input.TranscodeVideoCodec != nil {
		updated.TranscodeVideoCodec = *input.TranscodeVideoCodec
	}
	if input.TranscodeAudioCodec != nil {
		updated.TranscodeAudioCodec = *input.TranscodeAudioCodec
	}

	_, stored, err := cm.SaveStream(updated, apihelper.StreamSaveModeUpdateReplace)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: err.Error()})
		return
	}
	expectedRevision := cm.CurrentStreamRevision(stored.StreamUID)
	if err := cm.SaveToDisk(); err != nil {
		logging.Errorf("api.stream.update save_config_err uid=%s remote=%s err=%v", input.StreamUID, r.RemoteAddr, err)
		if _, _, rollbackErr := cm.SaveStream(prev, apihelper.StreamSaveModeUpdateReplace); rollbackErr != nil {
			logging.Errorf("api.stream.update rollback_restore_failed uid=%s remote=%s err=%v", input.StreamUID, r.RemoteAddr, rollbackErr)
		}
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "failed to persist config"})
		return
	}
	syncOffloadStreamRegistration(stored)
	go apihelper.StartStreamWithSnapshot(cm, stored, expectedRevision)
	if oldOutputDir != "" && !sameOutputDirPath(oldOutputDir, stored.OutputDir) {
		go removeArchiveDirOnOutputChangeInBackground(input.StreamUID, oldOutputDir)
	}
	logging.Infof("api.stream.update ok uid=%s remote=%s", input.StreamUID, r.RemoteAddr)
	writeJSON(w, http.StatusOK, apiResponse{Status: "ok"})
}

// removes a stream and optionally its archive.
func handleDeleteStreamHTTP(w http.ResponseWriter, r *http.Request) {
	cm, ok := requireConfigManager(w)
	if !ok {
		return
	}
	if r.Method != http.MethodDelete {
		writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
		return
	}
	uid := r.URL.Query().Get("stream_uid")
	if uid == "" {
		var in struct {
			StreamUID string `json:"stream_uid"`
		}
		if r.Body == nil {
			writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "stream_uid required"})
			return
		}
		if err := readJSONBody(r, &in); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "invalid json"})
			return
		}
		uid = in.StreamUID
	}
	if uid == "" {
		writeJSON(w, http.StatusBadRequest, apiResponse{Status: "error", Error: "stream_uid required"})
		return
	}
	if !cm.IsStreamExists(uid) {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "stream not found"})
		return
	}
	sc, scFound := cm.FindStreamByUID(uid)
	if !scFound {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "stream not found"})
		return
	}
	var outDir string
	outDir = sc.OutputDir
	removed := cm.RemoveStream(uid)
	if !removed {
		writeJSON(w, http.StatusNotFound, apiResponse{Status: "error", Error: "stream not found"})
		return
	}
	if err := cm.SaveToDisk(); err != nil {
		logging.Errorf("api.stream.del save_config_err uid=%s remote=%s err=%v", uid, r.RemoteAddr, err)
		if _, _, rollbackErr := cm.SaveStream(sc, apihelper.StreamSaveModeAdd); rollbackErr != nil {
			logging.Errorf("api.stream.del rollback_restore_failed uid=%s remote=%s err=%v", uid, r.RemoteAddr, rollbackErr)
		}
		writeJSON(w, http.StatusInternalServerError, apiResponse{Status: "error", Error: "failed to persist config"})
		return
	}

	syncOffloadStreamRemoval(uid, outDir)
	stopTimedOut := false
	if sf := currentStreamFactory(); sf != nil {
		if !sf.RemoveCompletely(uid) {
			stopTimedOut = true
			logging.Warnf("api.stream.del stop_timeout uid=%s remote=%s; continuing asynchronous shutdown", uid, r.RemoteAddr)
			go continueRemovingStreamInBackground(uid)
		}
	}
	hlsbitrate.DeleteBitrate(uid)

	if outDir != "" {
		go removeArchiveDirInBackground(uid, outDir)
	}

	if stopTimedOut {
		logging.Infof("api.stream.del ok uid=%s remote=%s async_stop=true", uid, r.RemoteAddr)
	} else {
		logging.Infof("api.stream.del ok uid=%s remote=%s", uid, r.RemoteAddr)
	}
	writeJSON(w, http.StatusOK, apiResponse{Status: "ok", Data: map[string]string{"deleted": uid}})
}

func continueRemovingStreamInBackground(uid string) {
	retryDelay := deferredStopRetryDelay
	maxAttempts := deferredStopMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if cm := currentConfigManager(); cm != nil && cm.IsStreamExists(uid) {
			logging.Infof("api.stream.del deferred_stop_abort uid=%s reason=stream_recreated", uid)
			return
		}
		sf := currentStreamFactory()
		if sf == nil {
			logging.Warnf("api.stream.del deferred_stop_abort uid=%s reason=factory_unavailable", uid)
			return
		}
		if !sf.IsRunnerActive(uid) {
			logging.Infof("api.stream.del deferred_stop_complete uid=%s reason=runner_absent", uid)
			return
		}
		if sf.RemoveCompletely(uid) {
			logging.Infof("api.stream.del deferred_stop_complete uid=%s attempt=%d", uid, attempt)
			return
		}
		if attempt < maxAttempts {
			time.Sleep(retryDelay)
		}
	}
	logging.Warnf("api.stream.del deferred_stop_gave_up uid=%s attempts=%d", uid, maxAttempts)
}

func removeArchiveDirInBackground(uid, outDir string) {
	removeArchiveDirInBackgroundInternal(uid, outDir, true)
}

func removeArchiveDirOnOutputChangeInBackground(uid, outDir string) {
	removeArchiveDirInBackgroundInternal(uid, outDir, false)
}

func removeArchiveDirInBackgroundInternal(uid, outDir string, waitRunnerStop bool) {
	retryDelay := archiveRemovalRetryDelay
	stableChecksRequired := archiveRemovalStableChecksRequired

	absPath, err := filepath.Abs(filepath.Clean(outDir))
	if err != nil {
		logging.Errorf("archive removal (bg): failed to resolve path %q for stream:%s: %v", outDir, uid, err)
		return
	}

	cfgSnapshot := func() *config.Config {
		if cm := currentConfigManager(); cm != nil {
			return cm.GetConfig()
		}
		return nil
	}()

	stableChecks := 0
	attempt := 0

	for {
		attempt++
		// Do not start archive directory deletion while runner is still active.
		if sf := currentStreamFactory(); waitRunnerStop && sf != nil && sf.IsRunnerActive(uid) {
			logging.Debugf("archive removal (bg): stream %s is still stopping, delaying delete for %s", uid, outDir)
			stableChecks = 0
			time.Sleep(retryDelay)
			continue
		}

		wasPresent := pathExists(absPath)

		if cm := currentConfigManager(); cm != nil {
			if cfg := cm.GetConfig(); cfg != nil {
				cfgSnapshot = cfg
			}
		}
		if cfgSnapshot == nil {
			logging.Warnf("archive removal (bg): skip for stream %s: config manager not initialized", uid)
			return
		}
		removed, skipped, err := removeArchiveDirForDeletedStream(uid, outDir, cfgSnapshot)
		if skipped {
			return
		}
		if err != nil {
			logging.Warnf("archive removal (bg): attempt %d failed for %s (stream:%s): %v", attempt, outDir, uid, err)
			stableChecks = 0
			time.Sleep(retryDelay)
			continue
		}

		if removed && wasPresent {
			logging.Debugf("archive removal (bg): removed path %s (stream:%s), waiting for stable absence", absPath, uid)
		}

		if pathExists(absPath) {
			stableChecks = 0
			logging.Debugf("archive removal (bg): path still exists, retrying %s (stream:%s)", outDir, uid)
			time.Sleep(retryDelay)
			continue
		}

		stableChecks++
		if stableChecks >= stableChecksRequired {
			logging.Infof("archive removal (bg): confirmed removed %s (stream:%s)", absPath, uid)
			return
		}
		time.Sleep(retryDelay)
	}
}

func sameOutputDirPath(a, b string) bool {
	cleanA := filepath.Clean(a)
	cleanB := filepath.Clean(b)
	if cleanA == cleanB {
		return true
	}

	absA, errA := filepath.Abs(cleanA)
	absB, errB := filepath.Abs(cleanB)
	if errA != nil || errB != nil {
		return cleanA == cleanB
	}

	evalA := absA
	if v, err := filepath.EvalSymlinks(absA); err == nil {
		evalA = v
	}
	evalB := absB
	if v, err := filepath.EvalSymlinks(absB); err == nil {
		evalB = v
	}
	return evalA == evalB
}

func removeArchiveDirForDeletedStream(uid, outDir string, cfg *config.Config) (removed bool, skipped bool, err error) {
	absPath, err := filepath.Abs(filepath.Clean(outDir))
	if err != nil {
		return false, false, fmt.Errorf("failed to resolve path: %w", err)
	}
	if !isSafeDeletionPath(absPath) {
		return false, true, fmt.Errorf("unsafe path: %s", absPath)
	}
	if _, statErr := os.Stat(absPath); os.IsNotExist(statErr) {
		return true, false, nil
	} else if statErr != nil {
		return false, false, statErr
	}

	absEval := absPath
	if eval, errEval := filepath.EvalSymlinks(absPath); errEval == nil {
		absEval = eval
	}

	used := false
	for _, s := range cfg.Streams {
		if s.OutputDir == "" {
			continue
		}
		otherAbs, errOther := filepath.Abs(filepath.Clean(s.OutputDir))
		if errOther != nil {
			continue
		}
		otherEval := otherAbs
		if eval2, errEval2 := filepath.EvalSymlinks(otherAbs); errEval2 == nil {
			otherEval = eval2
		}

		if otherEval == absEval {
			used = true
			break
		}
		if rel, errRel := filepath.Rel(absEval, otherEval); errRel == nil {
			if rel != ".." && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !strings.HasPrefix(rel, "..") {
				used = true
				break
			}
		}
	}
	if used {
		logging.Warnf("archive removal: skipped because path %s is still used by other streams", absPath)
		return false, true, nil
	}

	logging.Infof("archive removal: start safe cleanup %s (stream:%s)", absPath, uid)
	removedAny, empty, err := removeManagedArchiveDirContents(absPath)
	if err != nil {
		return false, false, err
	}
	if !empty {
		logging.Warnf("archive removal: leaving non-empty directory %s (stream:%s) after managed cleanup", absPath, uid)
		return removedAny, true, nil
	}
	if err := os.Remove(absPath); err != nil && !os.IsNotExist(err) {
		return removedAny, false, err
	}
	logging.Infof("archive removal: removed %s (stream:%s)", absPath, uid)
	return true, false, nil
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func applyUnixSocketPermissions(socketPath string) error {
	return os.Chmod(socketPath, unixSocketFileMode)
}

func removeExistingUnixSocket(socketPath string) error {
	info, err := os.Lstat(socketPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("unix socket path exists and is not a socket: %s", socketPath)
	}
	return os.Remove(socketPath)
}

func cleanupUnixSocketPath(socketPath string) {
	if socketPath == "" {
		return
	}
	info, err := os.Lstat(socketPath)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		logging.Debugf("unix api socket cleanup stat failed: %v", err)
		return
	}
	if info.Mode()&os.ModeSocket == 0 {
		logging.Warnf("unix api socket cleanup skipped: non-socket path %s", socketPath)
		return
	}
	if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		logging.Debugf("unix api socket cleanup failed: %v", err)
	}
}

func newManagementHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: restReadHeaderTimeout,
		IdleTimeout:       restIdleTimeout,
		MaxHeaderBytes:    restMaxHeaderBytes,
	}
}

func removeManagedArchiveDirContents(root string) (removedAny bool, empty bool, err error) {
	root = filepath.Clean(root)
	if !pathExists(root) {
		return true, true, nil
	}

	dbPath := filepath.Join(root, archiveIndexDBFileName)
	if pathExists(dbPath) {
		store, err := archiveindex.Acquire(root)
		if err != nil {
			return false, false, err
		}
		storeDBPath := store.DBPath()
		releaseStore := true
		defer func() {
			if releaseStore {
				if releaseErr := archiveindex.Release(root); releaseErr != nil && err == nil {
					err = releaseErr
				}
			}
		}()

		threshold := time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC)
		for {
			candidates, queryErr := store.QueryCleanupCandidates(nil, threshold, archiveRemovalQueryBatch)
			if queryErr != nil {
				return removedAny, false, queryErr
			}
			if len(candidates) == 0 {
				break
			}
			for _, candidate := range candidates {
				segmentPath, pathErr := resolveArchiveRelativePath(root, candidate.RelativePath)
				if pathErr != nil {
					return removedAny, false, pathErr
				}
				if removeErr := os.Remove(segmentPath); removeErr == nil {
					removedAny = true
				} else if !os.IsNotExist(removeErr) {
					return removedAny, false, removeErr
				}
				removeEmptyArchiveParents(root, filepath.Dir(segmentPath))
				if deleteErr := store.DeleteSegmentByID(nil, candidate.ID); deleteErr != nil {
					return removedAny, false, deleteErr
				}
			}
		}

		releaseStore = false
		if releaseErr := archiveindex.Release(root); releaseErr != nil {
			return removedAny, false, releaseErr
		}
		if storeDBPath != "" {
			dbPath = storeDBPath
		}
	}

	if pathWithinRoot(root, dbPath) {
		if removeErr := os.Remove(dbPath); removeErr == nil {
			removedAny = true
		} else if !os.IsNotExist(removeErr) {
			return removedAny, false, removeErr
		}
	}

	removedResiduals, err := removeManagedArchiveResiduals(root)
	if err != nil {
		return removedAny, false, err
	}
	removedAny = removedAny || removedResiduals

	empty, err = isDirEmpty(root)
	return removedAny, empty, err
}

func removeManagedArchiveResiduals(root string) (removedAny bool, err error) {
	root = filepath.Clean(root)
	if !pathExists(root) {
		return true, nil
	}

	var dirs []string
	err = filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if info == nil || path == root {
			return nil
		}
		if info.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		if !isManagedArchiveResidualPath(root, path) {
			return nil
		}
		if removeErr := os.Remove(path); removeErr == nil {
			removedAny = true
		} else if !os.IsNotExist(removeErr) {
			return removeErr
		}
		return nil
	})
	if err != nil {
		return removedAny, err
	}

	for i := len(dirs) - 1; i >= 0; i-- {
		empty, emptyErr := isDirEmpty(dirs[i])
		if emptyErr != nil {
			return removedAny, emptyErr
		}
		if !empty {
			continue
		}
		if removeErr := os.Remove(dirs[i]); removeErr == nil {
			removedAny = true
		} else if !os.IsNotExist(removeErr) {
			return removedAny, removeErr
		}
	}

	return removedAny, nil
}

func isManagedArchiveResidualPath(root, path string) bool {
	if !pathWithinRoot(root, path) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	switch rel {
	case archiveIndexDBFileName,
		archiveIndexDBFileName + "-wal",
		archiveIndexDBFileName + "-shm",
		archiveIndexDBFileName + "-journal":
		return true
	}
	return isManagedArchiveSegmentPath(rel)
}

func isManagedArchiveSegmentPath(rel string) bool {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 5 {
		return false
	}
	if !digitsOnly(parts[0], 4) ||
		!digitsOnly(parts[1], 2) ||
		!digitsOnly(parts[2], 2) ||
		!digitsOnly(parts[3], 2) {
		return false
	}
	name := parts[4]
	return strings.HasPrefix(name, "segment_") &&
		(strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".ts.tmp"))
}

func digitsOnly(s string, length int) bool {
	if len(s) != length {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func resolveArchiveRelativePath(root, rel string) (string, error) {
	cleanRel := filepath.Clean(filepath.FromSlash(rel))
	if cleanRel == "." || cleanRel == "" || filepath.IsAbs(cleanRel) {
		return "", fmt.Errorf("archive removal: invalid relative path %q", rel)
	}
	if cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("archive removal: escaped relative path %q", rel)
	}
	fullPath := filepath.Join(root, cleanRel)
	if !pathWithinRoot(root, fullPath) {
		return "", fmt.Errorf("archive removal: path %q escapes root %q", rel, root)
	}
	return fullPath, nil
}

func removeEmptyArchiveParents(root, dir string) {
	root = filepath.Clean(root)
	for {
		dir = filepath.Clean(dir)
		if dir == root || dir == "." || dir == string(filepath.Separator) || !pathWithinRoot(root, dir) {
			return
		}
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func pathWithinRoot(root, candidate string) bool {
	rootAbs, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return false
	}
	candidateAbs, err := filepath.Abs(filepath.Clean(candidate))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, candidateAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func isDirEmpty(dir string) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

// checks if a path is safe to remove recursively.
func isSafeDeletionPath(p string) bool {
	if p == "" {
		return false
	}
	if !filepath.IsAbs(p) {
		return false
	}
	clean := filepath.Clean(p)
	if clean == "/" || len(clean) < 4 {
		return false
	}
	if strings.Contains(clean, "..") {
		return false
	}
	parts := strings.Split(clean, string(filepath.Separator))
	if len(parts) < 3 {
		return false
	}
	return true
}

// Start REST API over unix socket (HTTP)
func StartRESTUnixAPI(socketPath string) error {
	if socketPath == "" {
		socketPath = "/tmp/videostream.sock"
	}
	if err := removeExistingUnixSocket(socketPath); err != nil {
		return err
	}
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	if err := applyUnixSocketPermissions(socketPath); err != nil {
		_ = ln.Close()
		return fmt.Errorf("set unix socket permissions: %w", err)
	}
	logging.Infof("REST API (unix socket) listening on %s", socketPath)

	mux := http.NewServeMux()
	registerHandlers(mux)
	handler := wrapAPIHandler(mux)
	server := newManagementHTTPServer("", handler)

	restMu.Lock()
	if restUnixServer != nil || restUnixListener != nil {
		restMu.Unlock()
		_ = ln.Close()
		return fmt.Errorf("unix rest api already started")
	}
	restUnixServer = server
	restUnixListener = ln
	restUnixPath = socketPath
	restMu.Unlock()

	go func() {
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			logging.Fatalf("unix http serve failed: %v", err)
		}
	}()
	return nil
}

// Start REST API over TCP (HTTP) - listens on addr like "0.0.0.0:8555" or "127.0.0.1:8555"
func StartRESTTCPAPI(listenAddr string) error {
	if listenAddr == "" {
		listenAddr = ":8555"
	}
	mux := http.NewServeMux()
	registerHandlers(mux)
	handler := wrapAPIHandler(mux)

	server := newManagementHTTPServer(listenAddr, handler)
	restMu.Lock()
	if restTCPServer != nil {
		restMu.Unlock()
		return fmt.Errorf("tcp rest api already started")
	}
	restTCPServer = server
	restMu.Unlock()
	go func() {
		logging.Infof("REST API (tcp) listening on %s", listenAddr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logging.Fatalf("tcp http serve failed: %v", err)
		}
	}()
	return nil
}

// ShutdownRESTAPI gracefully shuts down REST API servers with a bounded timeout.
func ShutdownRESTAPI(timeout time.Duration) {
	restMu.Lock()
	tcpServer := restTCPServer
	unixServer := restUnixServer
	unixListener := restUnixListener
	unixPath := restUnixPath
	restMu.Unlock()

	if tcpServer == nil && unixServer == nil {
		return
	}

	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if tcpServer != nil {
		if err := tcpServer.Shutdown(ctx); err != nil {
			logging.Warnf("tcp api shutdown failed: %v", err)
			_ = tcpServer.Close()
		}
	}

	if unixServer != nil {
		if err := unixServer.Shutdown(ctx); err != nil {
			logging.Warnf("unix api shutdown failed: %v", err)
			_ = unixServer.Close()
		}
	} else if unixListener != nil {
		_ = unixListener.Close()
	}
	cleanupUnixSocketPath(unixPath)

	restMu.Lock()
	if restTCPServer == tcpServer {
		restTCPServer = nil
	}
	if restUnixServer == unixServer {
		restUnixServer = nil
	}
	if restUnixListener == unixListener {
		restUnixListener = nil
	}
	if restUnixPath == unixPath {
		restUnixPath = ""
	}
	restMu.Unlock()
}

// registers all API route handlers.
func registerHandlers(mux *http.ServeMux) {
	// List
	mux.HandleFunc("/api/v1/stream/list", withManagementAPILogging(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
			return
		}
		handleListStreamsHTTP(w, r)
	}))
	// Get
	mux.HandleFunc("/api/v1/stream/get", withManagementAPILogging(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
			return
		}
		handleGetStreamHTTP(w, r)
	}))
	// Add
	mux.HandleFunc("/api/v1/stream/add", withManagementAPILogging(handleAddStreamHTTP))
	// Update
	mux.HandleFunc("/api/v1/stream/update", withManagementAPILogging(handleUpdateStreamHTTP))
	// Pause
	mux.HandleFunc("/api/v1/stream/pause", withManagementAPILogging(handlePauseStreamHTTP))
	// Resume
	mux.HandleFunc("/api/v1/stream/resume", withManagementAPILogging(handleResumeStreamHTTP))
	// Delete
	mux.HandleFunc("/api/v1/stream/del", withManagementAPILogging(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			writeJSON(w, http.StatusMethodNotAllowed, apiResponse{Status: "error", Error: "method not allowed"})
			return
		}
		handleDeleteStreamHTTP(w, r)
	}))
	registerHLSHandlers(mux)
	registerTimeshiftHandlers(mux)
	registerRTSPArchiveHandlers(mux)
	registerCameraScanHandlers(mux)

}

func wrapAPIHandler(handler http.Handler) http.Handler {
	sh := sentryhttp.New(sentryhttp.Options{
		Repanic: false,
	})
	return sh.Handle(handler)
}
