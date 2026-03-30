package hls

import (
	"fmt"
	"videostream/internal/logging"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"videostream/internal/config"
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

// handles timezone offsets in RFC3339 strings.
func fixPlusInOffset(s string) string {
	if strings.Contains(s, " ") && strings.Count(s, ":") >= 3 {
		return strings.Replace(s, " ", "+", 1)
	}
	return s
}

// generates and serves an HLS manifest based on a time range.
func ServeArchiveManifest(w http.ResponseWriter, r *http.Request, sc *config.StreamConfig) {
	logging.Debugf("hls.archive.start stream=%s params=%s", sc.StreamUID, r.URL.RawQuery)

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

	startStr = fixPlusInOffset(startStr)
	endStr = fixPlusInOffset(endStr)

	var start, end time.Time
	var err error

	start, err = time.Parse(time.RFC3339, startStr)
	if err != nil {
		start, err = time.Parse(time.RFC3339Nano, startStr)
	}
	if err != nil {
		start, err = time.ParseInLocation("2006-01-02T15:04:05", startStr, time.Local)
	}
	if err != nil {
		logging.Debugf("hls.archive.err invalid_start stream=%s input=%q", sc.StreamUID, startStr)
		writeJSONError(w, http.StatusBadRequest, "invalid startTime")
		return
	}

	end, err = time.Parse(time.RFC3339, endStr)
	if err != nil {
		end, err = time.Parse(time.RFC3339Nano, endStr)
	}
	if err != nil {
		end, err = time.ParseInLocation("2006-01-02T15:04:05", endStr, time.Local)
	}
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

	m3u8, genErr := GenerateArchiveManifest(sc, start, end)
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

// extracts the timestamp from an HLS segment filename.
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

// creates an HLS VOD playlist for the specified time range.
func GenerateArchiveManifest(sc *config.StreamConfig, start, end time.Time) (string, error) {
	type foundItem struct {
		Entry   ArchiveEntry
		Time    time.Time
		HourRel string
	}

	var entries []foundItem
	hoursScanned := 0
	archivesFound := 0
	totalArchiveEntries := 0
	foundEntries := 0

	if sc.OutputDir == "" {
		logging.Errorf("hls.generate.err empty_output_dir stream=%s", sc.StreamUID)
	}

	err := filepath.Walk(sc.OutputDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info == nil || !info.IsDir() {
			return nil
		}

		rel, relErr := filepath.Rel(sc.OutputDir, path)
		if relErr != nil {
			return nil
		}
		parts := strings.Split(rel, string(filepath.Separator))
		if len(parts) != 4 {
			return nil
		}

		hoursScanned++
		hourTime, perr := time.ParseInLocation("2006/01/02/15", rel, time.Local)
		if perr != nil {
			return nil
		}
		if hourTime.Add(time.Hour).Before(start) || hourTime.After(end) {
			return nil
		}

		archivePath := filepath.Join(path, "archive.bin")
		if _, statErr := os.Stat(archivePath); statErr != nil {
			if !os.IsNotExist(statErr) {
				logging.Warnf("hls.generate.err stat_archive stream=%s archive=%s err=%v", sc.StreamUID, archivePath, statErr)
			}
			return nil
		}

		archivesFound++
		list, loadErr := LoadHourArchive(path)
		if loadErr != nil {
			if !os.IsNotExist(loadErr) {
				logging.Warnf("hls.generate.err load_archive stream=%s archive=%s err=%v", sc.StreamUID, archivePath, loadErr)
			}
			return nil
		}
		totalArchiveEntries += len(list)

		for _, e := range list {
			t, perr := parseSegmentTime(e.Filename)
			if perr != nil {
				continue
			}
			inRange := (t.Equal(start) || t.After(start)) && (t.Equal(end) || t.Before(end))
			if inRange {
				entries = append(entries, foundItem{Entry: e, Time: t, HourRel: rel})
				foundEntries++
			}
		}
		return nil
	})

	if err != nil {
		logging.Errorf("hls.generate.err walk_failed stream=%s err=%v", sc.StreamUID, err)
		return "", err
	}

	logging.Debugf("hls.generate.summary stream=%s hours_scanned=%d archives_found=%d total_archive_entries=%d matched_entries=%d",
		sc.StreamUID, hoursScanned, archivesFound, totalArchiveEntries, foundEntries)

	if len(entries) == 0 {
		return "", fmt.Errorf("no segments in range")
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Time.Before(entries[j].Time)
	})

	maxDur := sc.SegmentDuration
	for _, e := range entries {
		if int(e.Entry.Duration+0.5) > maxDur {
			maxDur = int(e.Entry.Duration + 0.5)
		}
	}

	lines := []string{
		"#EXTM3U",
		"#EXT-X-VERSION:8",
		fmt.Sprintf("#EXT-X-TARGETDURATION:%d", maxDur+1),
		"#EXT-X-PLAYLIST-TYPE:VOD",
	}

	prevDiscontinuity := false
	for _, e := range entries {
		if e.Entry.Discontinuity && !prevDiscontinuity {
			lines = append(lines, "#EXT-X-DISCONTINUITY")
		}
		lines = append(lines,
			fmt.Sprintf("#EXTINF:%.3f,", e.Entry.Duration),
			filepath.ToSlash(filepath.Join(e.HourRel, e.Entry.Filename)),
		)
		prevDiscontinuity = e.Entry.Discontinuity
	}
	lines = append(lines, "#EXT-X-ENDLIST")

	return strings.Join(lines, "\n") + "\n", nil
}
