package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"videostream/internal/archivestorage"
	"videostream/internal/hlswriter"
	"videostream/internal/logging"

	"videostream/internal/config"
	"videostream/internal/hlsarchive"
)

var (
	oldManifestPattern  = regexp.MustCompile(`^/([A-Za-z0-9._-]+)/(index|video|mono)\.m3u8$`)
	timeshiftRelPattern = regexp.MustCompile(`^/([A-Za-z0-9._-]+)/(?:.+-timeshift_rel-\d+|timeshift_rel-\d+)\.m3u8$`)
	filteredPattern     = regexp.MustCompile(`^/([A-Za-z0-9._-]+)/(index|video|mono)-(\d+)-(\d+)\.m3u8$`)
	screenshotPattern   = regexp.MustCompile(`^/([A-Za-z0-9._-]+)/(.*)\.jpg$`)
	segmentTimePattern  = regexp.MustCompile(`segment_(\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2})(?:-\d+)?\.ts$`)
)

// adds timeshift-related HTTP endpoints to the muxer.
func registerTimeshiftHandlers(mux *http.ServeMux) {
	mux.HandleFunc("/", handleTimeshiftRoot)
}

// routes incoming HLS and screenshot requests based on their path.
func handleTimeshiftRoot(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	logging.Debugf("timeshift.request method=%s remote=%s path=%s query=%s", r.Method, r.RemoteAddr, path, r.URL.RawQuery)
	uid, rest := splitUIDAndRest(path)
	if uid == "" {
		logging.Debugf("timeshift.bad_path path=%s", path)
		http.NotFound(w, r)
		return
	}
	cm := currentConfigManager()
	if cm == nil {
		logging.Warnf("timeshift.config_manager_unavailable path=%s", path)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	sc, found := cm.FindStreamByUID(uid)
	if !found {
		logging.Debugf("timeshift.stream_not_found uid=%s path=%s", uid, path)
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
		logging.Debugf("timeshift.method_not_allowed uid=%s method=%s path=%s", uid, r.Method, path)
		w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Method == http.MethodOptions {
		setHLSResponseHeaders(w)
		w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if m := oldManifestPattern.FindStringSubmatch(path); m != nil {
		logging.Debugf("timeshift.old_manifest uid=%s type=%s", uid, m[2])
		handleLiveManifest(w, r, &sc)
		return
	}
	if m := timeshiftRelPattern.FindStringSubmatch(path); m != nil {
		parts := strings.Split(strings.TrimPrefix(path, "/"+uid+"/"), "/")
		sub := parts[0]
		logging.Debugf("timeshift.timeshift_rel uid=%s sub=%s", uid, sub)
		handleTimeshiftRel(w, r, &sc, sub)
		return
	}
	if m := filteredPattern.FindStringSubmatch(path); m != nil {
		kind := m[2]
		tsStr := m[3]
		durStr := m[4]
		logging.Debugf("timeshift.filtered uid=%s kind=%s ts=%s dur=%s", uid, kind, tsStr, durStr)
		ts, _ := strconv.ParseInt(tsStr, 10, 64)
		dur, _ := strconv.Atoi(durStr)
		handleFilteredManifest(w, r, &sc, ts, dur)
		return
	}
	if m := screenshotPattern.FindStringSubmatch(path); m != nil {
		datePart := m[2]
		logging.Debugf("timeshift.screenshot uid=%s date=%s", uid, datePart)
		handleScreenshot(w, r, &sc, datePart)
		return
	}
	if strings.HasSuffix(rest, ".ts") {
		logging.Debugf("timeshift.segment uid=%s file=%s", uid, rest)
		if err := serveSegmentDownload(w, r, &sc, rest); err != nil {
			logging.Debugf("timeshift.segment.error uid=%s file=%s err=%v", uid, rest, err)
			switch {
			case errors.Is(err, archivestorage.ErrNotFound):
				http.NotFound(w, r)
			case errors.Is(err, archivestorage.ErrInvalidPath):
				http.Error(w, "invalid path", http.StatusBadRequest)
			default:
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}
		return
	}
	logging.Debugf("timeshift.not_found uid=%s rest=%s", uid, rest)
	http.NotFound(w, r)
}

// parses the stream UID and the remaining path from a URL.
func splitUIDAndRest(path string) (uid, rest string) {
	if path == "" || path[0] != '/' {
		return "", ""
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) == 0 {
		return "", ""
	}
	return parts[0], strings.Join(parts[1:], "/")
}

// serves the current live HLS manifest for a stream.
func handleLiveManifest(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig) {
	content, ok := hlswriter.LoadLiveManifestContent(sc)
	if !ok {
		logging.Debugf("timeshift.live.missing uid=%s", sc.StreamUID)
		http.Error(w, "Live manifest not found", http.StatusNotFound)
		return
	}
	serveM3u8(w, r, content)
}

func handleTimeshiftRel(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, sub string) {
	if sc.ArchiveDisabled {
		http.Error(w, "archive disabled", http.StatusBadRequest)
		return
	}
	offStr := strings.TrimSuffix(sub, ".m3u8")
	parts := strings.Split(offStr, "-")
	if len(parts) < 2 {
		logging.Debugf("timeshift.timeshift_rel.bad_format uid=%s sub=%s", sc.StreamUID, sub)
		http.Error(w, "Invalid timeshift URL", http.StatusBadRequest)
		return
	}
	offset, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		logging.Debugf("timeshift.timeshift_rel.bad_offset uid=%s sub=%s err=%v", sc.StreamUID, sub, err)
		http.Error(w, "Invalid offset", http.StatusBadRequest)
		return
	}
	now := time.Now().Unix()
	start := now - int64(offset)
	end := now
	if strings.HasPrefix(offStr, "video-") || strings.HasPrefix(offStr, "index-") {
		end = start + 60
	}

	m3u8 := buildFilteredManifest(sc, start, end, 4, 10, true)
	if m3u8 == "" {
		logging.Debugf("timeshift.timeshift_rel.no_segments uid=%s offset=%d", sc.StreamUID, offset)
		http.Error(w, "No segments found in the requested time range", http.StatusNotFound)
		return
	}
	serveM3u8(w, r, m3u8)
}

// generates a manifest for a specific time range.
func handleFilteredManifest(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, ts int64, dur int) {
	if sc.ArchiveDisabled {
		http.Error(w, "archive disabled", http.StatusBadRequest)
		return
	}
	m3u8 := buildFilteredManifest(sc, ts, ts+int64(dur), 0, sc.SegmentDuration, false)
	if m3u8 == "" {
		logging.Debugf("timeshift.filtered.no_segments uid=%s ts=%d dur=%d", sc.StreamUID, ts, dur)
		http.Error(w, "No segments in the requested time range", http.StatusNotFound)
		return
	}
	serveM3u8(w, r, m3u8)
}

func segmentStartTimeFromPath(rel string) (time.Time, bool) {
	name := filepath.Base(filepath.ToSlash(rel))
	m := segmentTimePattern.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("2006-01-02_15-04-05", m[1], time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// constructs a continuous HLS playlist from archived segments.
func buildFilteredManifest(sc *config.StreamConfig, startTs, endTs int64, maxSegs, forceTarget int, isLive bool) string {
	enableGapTags := true
	if cm := currentConfigManager(); cm != nil {
		enableGapTags = cm.GetConfig().HLSGapTags
	}

	if startTs == 0 && endTs == 0 {
		now := time.Now().Unix()
		if maxSegs > 0 {
			startTs = now - int64(maxSegs*15)
		} else {
			startTs = now - 60
		}
		endTs = now
	}

	startTimeLocal := time.Unix(startTs, 0).In(time.Local)
	endTimeLocal := time.Unix(endTs, 0).In(time.Local)

	type segEntry struct {
		Start         time.Time
		End           time.Time
		Dur           float64
		Path          string
		Discontinuity bool
	}
	var realSegments []segEntry

	queryStart := startTimeLocal
	queryEnd := endTimeLocal
	if !isLive {
		queryStart = startTimeLocal.Add(-24 * time.Hour)
		queryEnd = endTimeLocal.Add(24 * time.Hour)
	}
	indexSegments, err := hlsarchive.QuerySegmentsInRange(sc, queryStart, queryEnd)
	if err != nil {
		logging.Warnf("timeshift.filtered.index_query_err uid=%s err=%v", sc.StreamUID, err)
	}
	for _, seg := range indexSegments {
		segStart := seg.StartTime.In(time.Local)
		segEnd := seg.EndTime.In(time.Local)
		fallbackDur := time.Duration(seg.DurationMS) * time.Millisecond
		if fallbackDur <= 0 {
			fallbackDur = time.Millisecond
		}
		mediaEnd := segStart.Add(fallbackDur)
		if !segEnd.After(segStart) {
			segEnd = mediaEnd
		}
		// Guard against legacy/inconsistent rows where end_time is shorter than
		// playable segment duration. Timeline coverage must not end before EXTINF.
		if mediaEnd.After(segEnd) {
			segEnd = mediaEnd
		}
		segDur := float64(seg.DurationMS) / 1000.0
		if segDur <= 0 {
			segDur = fallbackDur.Seconds()
		}
		if pathStart, ok := segmentStartTimeFromPath(seg.RelativePath); ok {
			segStart = pathStart
			segEnd = segStart.Add(time.Duration(math.Round(segDur*1000)) * time.Millisecond)
		}
		// Only include segments that fall within or overlap the requested range.
		if segStart.Before(endTimeLocal) && segEnd.After(startTimeLocal) {
			realSegments = append(realSegments, segEntry{
				Start:         segStart,
				End:           segEnd,
				Dur:           segDur,
				Path:          filepath.ToSlash(seg.RelativePath),
				Discontinuity: seg.Discontinuity,
			})
		}
	}

	sort.Slice(realSegments, func(i, j int) bool { return realSegments[i].Start.Before(realSegments[j].Start) })

	if maxSegs > 0 && len(realSegments) > maxSegs {
		realSegments = realSegments[:maxSegs]
		lastSeg := realSegments[len(realSegments)-1]
		endTimeLocal = lastSeg.End
		endTs = endTimeLocal.Unix()
	}

	type timelineItem struct {
		IsGap           bool
		IsDiscontinuity bool
		Dur             float64
		Path            string
		StartTime       time.Time
	}
	var timeline []timelineItem

	currentTime := startTimeLocal

	for i := 0; i < len(realSegments); i++ {
		seg := realSegments[i]
		segStart := seg.Start
		segEnd := seg.End

		if !segEnd.After(currentTime) {
			continue
		}

		if segStart.After(currentTime) {
			gapDur := segStart.Sub(currentTime).Seconds()
			if gapDur > 1.0 {
				timeline = append(timeline, timelineItem{
					IsGap:     true,
					Dur:       gapDur,
					StartTime: currentTime,
					Path:      "gap.ts",
				})
				currentTime = segStart
			} else {

				currentTime = segStart
			}
		}

		timeline = append(timeline, timelineItem{
			IsGap:           false,
			IsDiscontinuity: seg.Discontinuity,
			Dur:             seg.Dur,
			Path:            seg.Path,
			StartTime:       segStart,
		})
		currentTime = segEnd

		if !currentTime.Before(endTimeLocal) {
			break
		}
	}

	if currentTime.Before(endTimeLocal) {
		gapDur := endTimeLocal.Sub(currentTime).Seconds()
		if gapDur > 0.001 {
			timeline = append(timeline, timelineItem{
				IsGap:     true,
				Dur:       gapDur,
				StartTime: currentTime,
				Path:      "gap.ts",
			})
			currentTime = endTimeLocal
		}
	}

	normalizeDur := func(d float64) float64 {
		if forceTarget <= 0 {
			return d
		}
		targetDur := float64(forceTarget)
		diff := d - targetDur
		if diff < 0 {
			diff = -diff
		}
		if diff <= 0.75 {
			return targetDur
		}
		return d
	}

	maxDur := float64(sc.SegmentDuration)
	if maxDur <= 0 {
		maxDur = 10.0
	}

	if !enableGapTags {
		for _, seg := range realSegments {
			d := normalizeDur(seg.Dur)
			if d > maxDur {
				maxDur = d
			}
		}
	} else {
		for _, it := range timeline {
			if !it.IsGap {
				d := normalizeDur(it.Dur)
				if d > maxDur {
					maxDur = d
				}
			}
		}
	}

	td := int(math.Ceil(maxDur))
	if isLive && forceTarget > 0 && forceTarget > td {
		td = forceTarget
	}

	divisor := sc.SegmentDuration
	if divisor <= 0 {
		divisor = 10
	}

	version := 8
	sequence := 1

	if !isLive {
		version = 3
		sequence = 1
	} else {
		if !enableGapTags {
			version = 3
			if len(realSegments) > 0 {
				sequence = int(realSegments[0].Start.Unix() / int64(divisor))
			}
		} else {
			if len(timeline) > 0 {
				sequence = int(timeline[0].StartTime.Unix() / int64(divisor))
			}
		}
	}

	lines := []string{"#EXTM3U"}
	if !isLive {
		lines = append(lines, "#EXT-X-PLAYLIST-TYPE:VOD")
	}

	lines = append(lines,
		fmt.Sprintf("#EXT-X-TARGETDURATION:%d", td),
		fmt.Sprintf("#EXT-X-VERSION:%d", version),
		fmt.Sprintf("#EXT-X-MEDIA-SEQUENCE:%d", sequence),
	)

	if !enableGapTags {
		var realLines []string
		var lastEnd time.Time
		firstSeg := true
		for _, seg := range realSegments {
			if firstSeg {
				t := seg.Start
				pdt := t.In(time.Local).Format(time.RFC3339)
				if !isLive {
					pdt = t.UTC().Format("2006-01-02T15:04:05Z")
				}
				realLines = append(realLines, fmt.Sprintf("#EXT-X-PROGRAM-DATE-TIME:%s", pdt))
				firstSeg = false
			} else {
				gap := seg.Start.Sub(lastEnd).Seconds()
				if seg.Discontinuity || gap > 1.5 || gap < -1.5 {
					realLines = append(realLines, "#EXT-X-DISCONTINUITY")
					t := seg.Start
					pdt := t.In(time.Local).Format(time.RFC3339)
					if !isLive {
						pdt = t.UTC().Format("2006-01-02T15:04:05Z")
					}
					realLines = append(realLines, fmt.Sprintf("#EXT-X-PROGRAM-DATE-TIME:%s", pdt))
				}
			}
			outDur := normalizeDur(seg.Dur)
			realLines = append(realLines, fmt.Sprintf("#EXTINF:%.3f,", outDur))
			realLines = append(realLines, seg.Path)
			lastEnd = seg.End
		}
		if len(realLines) == 0 {
			return ""
		}
		lines = append(lines, realLines...)
		if !isLive {
			lines = append(lines, "#EXT-X-ENDLIST")
		}
		return strings.Join(lines, "\n") + "\n"
	}

	if isLive && enableGapTags {
		lines = append(lines, "#EXT-X-PLAYLIST-TYPE:LIVE")
	}

	lastWasGap := false
	lastWasDiscontinuity := false

	for i, it := range timeline {
		boundaryDiscontinuity := i > 0 && it.IsGap != lastWasGap
		streamDiscontinuity := i > 0 && it.IsDiscontinuity && !lastWasDiscontinuity
		if i == 0 || boundaryDiscontinuity || streamDiscontinuity {
			if i > 0 {
				lines = append(lines, "#EXT-X-DISCONTINUITY")
			}
			pdt := it.StartTime.Format(time.RFC3339)
			if !isLive {
				pdt = it.StartTime.UTC().Format("2006-01-02T15:04:05Z")
			}
			lines = append(lines, fmt.Sprintf("#EXT-X-PROGRAM-DATE-TIME:%s", pdt))
		}

		if it.IsGap {
			rem := it.Dur
			gapChunkDur := float64(divisor)
			if gapChunkDur <= 0 {
				gapChunkDur = 10.0
			}
			for rem > 0 {
				chunk := gapChunkDur
				if rem < gapChunkDur+0.001 {
					chunk = rem
					rem = 0
				} else {
					rem -= chunk
				}
				if chunk < 0.001 {
					break
				}
				lines = append(lines, "#EXT-X-GAP")
				lines = append(lines, fmt.Sprintf("#EXTINF:%.3f,", chunk))
				lines = append(lines, "gap.ts")
			}
		} else {
			outDur := normalizeDur(it.Dur)
			lines = append(lines, fmt.Sprintf("#EXTINF:%.3f,", outDur))
			lines = append(lines, it.Path)
		}

		lastWasGap = it.IsGap
		lastWasDiscontinuity = it.IsDiscontinuity
	}

	if !isLive {
		lines = append(lines, "#EXT-X-ENDLIST")
	}
	return strings.Join(lines, "\n") + "\n"
}

// generates and serves a JPEG image from a specific stream timestamp.
func handleScreenshot(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, datePart string) {
	if sc.ArchiveDisabled {
		http.Error(w, "archive disabled", http.StatusBadRequest)
		return
	}
	var target time.Time
	var err error

	if isNumeric(datePart) {
		ts, _ := strconv.ParseInt(datePart, 10, 64)
		target = time.Unix(ts, 0).UTC()
	} else {
		parts := strings.Split(datePart, "/")
		if len(parts) != 6 {
			http.Error(w, "Invalid date format", http.StatusBadRequest)
			return
		}
		target, err = time.ParseInLocation("2006/01/02/15/04/05", datePart, time.UTC)
		if err != nil {
			http.Error(w, "Invalid date format", http.StatusBadRequest)
			return
		}
	}

	targetLocal := target.In(time.Local)

	segRelPath, bestDiff, err := findClosestSegment(sc, targetLocal, 60)
	if err != nil {
		logging.Debugf("timeshift.screenshot.no_segment uid=%s date=%s utc=%s local=%s err=%v", sc.StreamUID, datePart, target.UTC().Format(time.RFC3339), targetLocal.Format(time.RFC3339), err)
		http.Error(w, "Screenshot not found", http.StatusNotFound)
		return
	}
	logging.Debugf("timeshift.screenshot.found uid=%s date=%s utc=%s local=%s seg=%s diff=%.1f", sc.StreamUID, datePart, target.UTC().Format(time.RFC3339), targetLocal.Format(time.RFC3339), segRelPath, bestDiff)

	jpegData, err := generateScreenshotFromSegment(sc, segRelPath)
	if err != nil {
		if errors.Is(err, archivestorage.ErrNotFound) {
			logging.Debugf("timeshift.screenshot.segment_not_found uid=%s seg=%s", sc.StreamUID, segRelPath)
			http.Error(w, "Screenshot not found", http.StatusNotFound)
			return
		}
		if errors.Is(err, archivestorage.ErrInvalidPath) {
			logging.Debugf("timeshift.screenshot.invalid_path uid=%s seg=%s err=%v", sc.StreamUID, segRelPath, err)
			http.Error(w, "Invalid segment path", http.StatusBadRequest)
			return
		}
		logging.Errorf("timeshift.screenshot.generate_error uid=%s seg=%s err=%v", sc.StreamUID, segRelPath, err)
		http.Error(w, "Failed to generate screenshot", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(jpegData)))
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	_, _ = w.Write(jpegData)
}

// searches the archive for the segment nearest to the target time.
func findClosestSegment(sc *config.StreamConfig, target time.Time, radiusSec int) (string, float64, error) {
	if sc == nil {
		return "", 0, fmt.Errorf("stream config is nil")
	}

	radius := time.Duration(radiusSec) * time.Second
	candidates, err := hlsarchive.QueryReadableSegmentCandidatesInRange(sc, target.Add(-radius), target.Add(radius))
	if err != nil {
		return "", 0, err
	}
	if len(candidates) == 0 {
		return "", 0, fmt.Errorf("no segment within radius")
	}

	bestIdx := -1
	bestDiff := math.MaxFloat64
	for i := range candidates {
		diff := math.Abs(target.Sub(candidates[i].StartTime.In(target.Location())).Seconds())
		if diff > float64(radiusSec) {
			continue
		}
		if bestIdx == -1 || diff < bestDiff {
			bestIdx = i
			bestDiff = diff
			continue
		}
		if diff == bestDiff && candidates[i].ID < candidates[bestIdx].ID {
			bestIdx = i
			bestDiff = diff
		}
	}
	if bestIdx == -1 {
		return "", 0, fmt.Errorf("no segment within radius")
	}
	return filepath.ToSlash(candidates[bestIdx].RelativePath), bestDiff, nil
}

func openArchiveSegment(sc *config.StreamConfig, relPath string) (*archivestorage.SegmentObject, error) {
	resolver := archivestorage.DefaultResolverSnapshot()
	if resolver == nil {
		return nil, fmt.Errorf("storage resolver is not configured")
	}
	obj, err := resolver.OpenSegment(sc, relPath)
	if err == nil {
		return obj, err
	}
	primaryErr := err
	if !archivestorage.ShouldAttemptHintFallback(primaryErr) {
		return nil, primaryErr
	}

	hints, hintErr := hlsarchive.BuildResolverHintsByRelativePath(sc, relPath)
	if hintErr != nil {
		uid := ""
		if sc != nil {
			uid = sc.StreamUID
		}
		logging.Errorf("timeshift.segment.hints_err uid=%s rel=%s err=%v", uid, relPath, hintErr)
		return nil, hintErr
	}
	obj, err = resolver.OpenSegmentWithHintsOnly(sc, archivestorage.OpenRequest{
		RelativePath: relPath,
		Hints:        hints,
	})
	if err != nil && errors.Is(err, archivestorage.ErrNotFound) && shouldPreservePrimaryHintFallbackError(primaryErr) {
		return nil, primaryErr
	}
	return obj, err
}

func generateScreenshotFromSegment(sc *config.StreamConfig, relPath string) ([]byte, error) {
	obj, err := openArchiveSegment(sc, relPath)
	if err != nil {
		if errors.Is(err, archivestorage.ErrNotFound) {
			return nil, archivestorage.ErrNotFound
		}
		return nil, err
	}
	defer obj.Reader.Close()

	tempPath, size, err := copySegmentToTempFile(obj.Reader)
	if err != nil {
		return nil, err
	}
	defer os.Remove(tempPath)
	if size < 1024 {
		return nil, fmt.Errorf("file too small")
	}
	return generateScreenshotFromTSFile(tempPath)
}

func copySegmentToTempFile(src io.Reader) (string, int64, error) {
	tmpFile, err := os.CreateTemp("", "timeshift-screenshot-*.ts")
	if err != nil {
		return "", 0, err
	}
	defer func() {
		_ = tmpFile.Close()
	}()

	size, err := io.Copy(tmpFile, src)
	if err != nil {
		path := tmpFile.Name()
		_ = os.Remove(path)
		return "", 0, err
	}
	if err := tmpFile.Close(); err != nil {
		path := tmpFile.Name()
		_ = os.Remove(path)
		return "", 0, err
	}
	return tmpFile.Name(), size, nil
}

// uses FFmpeg to extract a video frame as a JPEG image.
func generateScreenshotFromTSFile(tsPath string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	vf := "scale=180:144:force_original_aspect_ratio=decrease,pad=180:144:(ow-iw)/2:(oh-ih)/2"
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner",
		"-loglevel", "error",
		"-fflags", "+genpts",
		"-f", "mpegts",
		"-i", tsPath,
		"-frames:v", "1",
		"-vf", vf,
		"-q:v", "3",
		"-f", "mjpeg",
		"-")

	out, err := cmd.Output()
	if err != nil {
		var stderr []byte
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			stderr = exitErr.Stderr
		}
		return nil, fmt.Errorf("ffmpeg error: %v, stderr: %s", err, strings.TrimSpace(string(stderr)))
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("ffmpeg returned empty output")
	}
	return out, nil
}

// writes an HLS playlist response with appropriate headers.
func setHLSResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "x-vsaas-session, x-no-redirect, origin, authorization, accept, range, content-type, x-add-effective, session, x-originator, x-sid")
	w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
}

func serveM3u8(w http.ResponseWriter, r *http.Request, content string) {
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	setHLSResponseHeaders(w)
	if r.Method == http.MethodHead {
		return
	}
	w.Write([]byte(content))
}

func containsInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func isNumeric(s string) bool {
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

// sends a single HLS .ts segment file.
func serveSegmentDownload(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, rest string) error {
	obj, err := openArchiveSegment(sc, rest)
	if err != nil {
		return err
	}
	defer obj.Reader.Close()

	if obj.ContentType != "" {
		w.Header().Set("Content-Type", obj.ContentType)
	} else {
		w.Header().Set("Content-Type", "video/MP2T")
	}
	if obj.Size >= 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", obj.Size))
	}
	setHLSResponseHeaders(w)
	setSegmentMediaResponseHeaders(w)
	suppressSegmentRevalidation(r)
	http.ServeContent(w, r, obj.Name, obj.ModTime, obj.Reader)
	return nil
}

func setSegmentMediaResponseHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
}

func suppressSegmentRevalidation(r *http.Request) {
	r.Header.Del("If-Modified-Since")
	r.Header.Del("If-None-Match")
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
