package api

import (
	"bytes"
	"context"
	"fmt"
	"io/ioutil"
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
	"videostream/internal/logging"

	"videostream/internal/apihelper"
	"videostream/internal/config"
	"videostream/internal/hls"
)

var (
	oldManifestPattern  = regexp.MustCompile(`^/([A-Za-z0-9._-]+)/(index|video|mono)\.m3u8$`)
	timeshiftRelPattern = regexp.MustCompile(`^/([A-Za-z0-9._-]+)/(?:.+-timeshift_rel-\d+|timeshift_rel-\d+)\.m3u8$`)
	filteredPattern     = regexp.MustCompile(`^/([A-Za-z0-9._-]+)/(index|video|mono)-(\d+)-(\d+)\.m3u8$`)
	screenshotPattern   = regexp.MustCompile(`^/([A-Za-z0-9._-]+)/(.*)\.jpg$`)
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
	sc := apihelper.GlobalConfigManager.FindStreamByUID(uid)
	if sc == nil {
		logging.Debugf("timeshift.stream_not_found uid=%s path=%s", uid, path)
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		logging.Debugf("timeshift.method_not_allowed uid=%s method=%s path=%s", uid, r.Method, path)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if m := oldManifestPattern.FindStringSubmatch(path); m != nil {
		logging.Debugf("timeshift.old_manifest uid=%s type=%s", uid, m[2])
		handleLiveManifest(w, r, sc)
		return
	}
	if m := timeshiftRelPattern.FindStringSubmatch(path); m != nil {
		parts := strings.Split(strings.TrimPrefix(path, "/"+uid+"/"), "/")
		sub := parts[0]
		logging.Debugf("timeshift.timeshift_rel uid=%s sub=%s", uid, sub)
		handleTimeshiftRel(w, r, sc, sub)
		return
	}
	if m := filteredPattern.FindStringSubmatch(path); m != nil {
		kind := m[2]
		tsStr := m[3]
		durStr := m[4]
		logging.Debugf("timeshift.filtered uid=%s kind=%s ts=%s dur=%s", uid, kind, tsStr, durStr)
		ts, _ := strconv.ParseInt(tsStr, 10, 64)
		dur, _ := strconv.Atoi(durStr)
		handleFilteredManifest(w, r, sc, ts, dur)
		return
	}
	if m := screenshotPattern.FindStringSubmatch(path); m != nil {
		datePart := m[2]
		logging.Debugf("timeshift.screenshot uid=%s date=%s", uid, datePart)
		handleScreenshot(w, r, sc, datePart)
		return
	}
	if strings.HasSuffix(rest, ".ts") {
		logging.Debugf("timeshift.segment uid=%s file=%s", uid, rest)
		if err := serveSegmentDownload(w, r, sc, rest); err != nil {
			logging.Debugf("timeshift.segment.error uid=%s file=%s err=%v", uid, rest, err)
			http.NotFound(w, r)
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
	data, err := ioutil.ReadFile(filepath.Join(sc.OutputDir, "index.m3u8"))
	if err != nil {
		logging.Debugf("timeshift.live.missing uid=%s err=%v", sc.StreamUID, err)
		http.Error(w, "Live manifest not found", http.StatusNotFound)
		return
	}
	serveM3u8(w, string(data))
}

func handleTimeshiftRel(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, sub string) {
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

	baseData, _ := ioutil.ReadFile(filepath.Join(sc.OutputDir, "index.m3u8"))
	m3u8 := buildFilteredManifest(sc, string(baseData), start, end, 4, 10, true)
	if m3u8 == "" {
		logging.Debugf("timeshift.timeshift_rel.no_segments uid=%s offset=%d", sc.StreamUID, offset)
		http.Error(w, "No segments found in the requested time range", http.StatusNotFound)
		return
	}
	serveM3u8(w, m3u8)
}

// generates a manifest for a specific time range.
func handleFilteredManifest(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, ts int64, dur int) {
	data, err := ioutil.ReadFile(filepath.Join(sc.OutputDir, "index.m3u8"))
	base := ""
	if err == nil {
		base = string(data)
	}
	m3u8 := buildFilteredManifest(sc, base, ts, ts+int64(dur), 0, sc.SegmentDuration, false)
	if m3u8 == "" {
		logging.Debugf("timeshift.filtered.no_segments uid=%s ts=%d dur=%d", sc.StreamUID, ts, dur)
		http.Error(w, "No segments in the requested time range", http.StatusNotFound)
		return
	}
	serveM3u8(w, m3u8)
}

// constructs a continuous HLS playlist from archived segments.
func buildFilteredManifest(sc *config.StreamConfig, baseManifest string, startTs, endTs int64, maxSegs, forceTarget int, isLive bool) string {
	enableGapTags := true
	if cm := apihelper.GlobalConfigManager; cm != nil {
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
		Ts            int64
		Dur           float64
		Path          string
		Discontinuity bool
		Filename      string
	}
	var realSegments []segEntry

	currentHour := startTimeLocal.Truncate(time.Hour)
	for !currentHour.After(endTimeLocal) {
		hourRel := currentHour.Format("2006/01/02/15")
		hourDir := filepath.Join(sc.OutputDir, hourRel)

		list, err := hls.LoadHourArchive(hourDir)
		if err == nil {
			for _, e := range list {
				t, err := parseSegmentTime(e.Filename)
				if err != nil {
					continue
				}
				ts := t.Unix()
				// Only include segments that fall within or overlap the requested range
				segEndTs := ts + int64(math.Ceil(e.Duration))
				if ts < endTs && segEndTs > startTs {
					realSegments = append(realSegments, segEntry{
						Ts:            ts,
						Dur:           float64(e.Duration),
						Path:          filepath.ToSlash(filepath.Join(hourRel, e.Filename)),
						Discontinuity: e.Discontinuity,
						Filename:      e.Filename,
					})
				}
			}
		}
		currentHour = currentHour.Add(time.Hour)
	}

	sort.Slice(realSegments, func(i, j int) bool { return realSegments[i].Ts < realSegments[j].Ts })

	if maxSegs > 0 && len(realSegments) > maxSegs {
		realSegments = realSegments[:maxSegs]
		lastSeg := realSegments[len(realSegments)-1]
		endTs = lastSeg.Ts + int64(math.Ceil(lastSeg.Dur))
		endTimeLocal = time.Unix(endTs, 0).In(time.Local)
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
		segStart := time.Unix(seg.Ts, 0).In(time.Local)
		segEnd := segStart.Add(time.Duration(seg.Dur * float64(time.Second)))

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
	if !isLive {
		td = int(endTs - startTs)
	} else if forceTarget > 0 && forceTarget > td {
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
				sequence = int(realSegments[0].Ts / int64(divisor))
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
		var lastTs int64
		var lastDur float64
		firstSeg := true
		for _, seg := range realSegments {
			if firstSeg {
				t := time.Unix(seg.Ts, 0)
				pdt := t.In(time.Local).Format(time.RFC3339)
				if !isLive {
					pdt = t.UTC().Format("2006-01-02T15:04:05Z")
				}
				realLines = append(realLines, fmt.Sprintf("#EXT-X-PROGRAM-DATE-TIME:%s", pdt))
				firstSeg = false
			} else {
				gap := float64(seg.Ts) - (float64(lastTs) + lastDur)
				if seg.Discontinuity || gap > 1.5 || gap < -1.5 {
					realLines = append(realLines, "#EXT-X-DISCONTINUITY")
					t := time.Unix(seg.Ts, 0)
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
			lastTs = seg.Ts
			lastDur = seg.Dur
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
			for rem > 0 {
				chunk := 10.0
				if rem < 10.0+0.001 {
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

// extracts the timestamp from a standard segment filename.
func parseSegmentTime(filename string) (time.Time, error) {
	base := strings.TrimSuffix(filename, ".ts")
	if len(base) > 4 {
		lastDash := strings.LastIndex(base, "-")
		if lastDash != -1 {
			suffix := base[lastDash+1:]
			if len(suffix) == 3 && isAllDigits(suffix) {
				base = base[:lastDash]
			}
		}
	}
	return time.ParseInLocation("segment_2006-01-02_15-04-05", base, time.Local)
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// generates and serves a JPEG image from a specific stream timestamp.
func handleScreenshot(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, datePart string) {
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

	tsPath, bestDiff, err := findClosestSegment(sc.OutputDir, targetLocal, 60)
	if err != nil {
		logging.Debugf("timeshift.screenshot.no_segment uid=%s date=%s utc=%s local=%s err=%v", sc.StreamUID, datePart, target.UTC().Format(time.RFC3339), targetLocal.Format(time.RFC3339), err)
		http.Error(w, "Screenshot not found", http.StatusNotFound)
		return
	}
	logging.Debugf("timeshift.screenshot.found uid=%s date=%s utc=%s local=%s seg=%s diff=%.1f", sc.StreamUID, datePart, target.UTC().Format(time.RFC3339), targetLocal.Format(time.RFC3339), tsPath, bestDiff)

	jpegData, err := generateScreenshotFromTS(tsPath)
	if err != nil {
		logging.Errorf("timeshift.screenshot.generate_error uid=%s seg=%s err=%v", sc.StreamUID, tsPath, err)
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
func findClosestSegment(outputDir string, target time.Time, radiusSec int) (string, float64, error) {
	start := target.Add(-1 * time.Hour).Truncate(time.Hour)
	end := target.Add(1 * time.Hour).Truncate(time.Hour)

	best := ""
	bestDiff := math.MaxFloat64

	for cur := start; !cur.After(end); cur = cur.Add(time.Hour) {
		hourRel := cur.Format("2006/01/02/15")
		hourDir := filepath.Join(outputDir, hourRel)
		files, err := ioutil.ReadDir(hourDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".ts") {
				continue
			}
			t, err := parseSegmentTime(f.Name())
			if err != nil {
				continue
			}
			diff := math.Abs(target.Sub(t).Seconds())
			if diff < bestDiff {
				bestDiff = diff
				best = filepath.Join(hourDir, f.Name())
			}
		}
	}
	if best == "" || bestDiff > float64(radiusSec) {
		return "", 0, fmt.Errorf("no segment within radius")
	}
	return best, bestDiff, nil
}

// uses FFmpeg to extract a video frame as a JPEG image.
func generateScreenshotFromTS(tsPath string) ([]byte, error) {
	stat, err := os.Stat(tsPath)
	if err != nil {
		return nil, fmt.Errorf("stat error: %w", err)
	}
	if stat.Size() < 1024 {
		return nil, fmt.Errorf("file too small")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	vf := "scale=180:144:force_original_aspect_ratio=decrease,pad=180:144:(ow-iw)/2:(oh-ih)/2"
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner",
		"-loglevel", "error",
		"-fflags", "+genpts",
		"-i", tsPath,
		"-frames:v", "1",
		"-vf", vf,
		"-q:v", "3",
		"-f", "mjpeg",
		"-")

	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg error: %v, stderr: %s", err, stderr.String())
	}

	data := out.Bytes()
	if len(data) == 0 {
		return nil, fmt.Errorf("ffmpeg returned empty output")
	}
	return data, nil
}

// writes an HLS playlist response with appropriate headers.
func serveM3u8(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "x-vsaas-session, x-no-redirect, origin, authorization, accept, range, content-type, x-add-effective, session, x-originator, x-sid")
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

// sends a single HLS .ts segment file as an attachment.
func serveSegmentDownload(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig, rest string) error {
	rel := filepath.FromSlash(rest)
	fullPath := filepath.Join(sc.OutputDir, rel)

	absBase, err := filepath.Abs(sc.OutputDir)
	if err != nil {
		return err
	}
	absFull, err := filepath.Abs(fullPath)
	if err != nil {
		return err
	}
	if absFull != absBase && !strings.HasPrefix(absFull, absBase+string(os.PathSeparator)) {
		return fmt.Errorf("access outside of output dir")
	}

	fi, err := os.Stat(absFull)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return fmt.Errorf("is directory")
	}

	filename := filepath.Base(absFull)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Content-Type", "video/MP2T")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", fi.Size()))
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	http.ServeFile(w, r, absFull)
	return nil
}
