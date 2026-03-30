package hlsarchive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"videostream/internal/config"
	"videostream/internal/logging"
)

type FoundItem struct {
	Entry   ArchiveEntry
	Time    time.Time
	HourRel string
}

func ParseSegmentTime(filename string) (time.Time, error) {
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

func FindSegmentsInRange(sc *config.StreamConfig, start, end time.Time) ([]FoundItem, error) {
	var entries []FoundItem
	hoursScanned := 0
	archivesFound := 0
	totalArchiveEntries := 0
	foundEntries := 0

	if sc.OutputDir == "" {
		logging.Errorf("hls.find_segments.err empty_output_dir stream=%s", sc.StreamUID)
	}

	err := filepath.Walk(sc.OutputDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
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
		hourTime, parseErr := time.ParseInLocation("2006/01/02/15", rel, time.Local)
		if parseErr != nil {
			return nil
		}
		if hourTime.Add(time.Hour).Before(start) || hourTime.After(end) {
			return nil
		}

		archivePath := filepath.Join(path, "archive.bin")
		if _, statErr := os.Stat(archivePath); statErr != nil {
			if !os.IsNotExist(statErr) {
				logging.Warnf("hls.find_segments.err stat_archive stream=%s archive=%s err=%v", sc.StreamUID, archivePath, statErr)
			}
			return nil
		}

		archivesFound++
		list, loadErr := LoadHourArchive(path)
		if loadErr != nil {
			if !os.IsNotExist(loadErr) {
				logging.Warnf("hls.find_segments.err load_archive stream=%s archive=%s err=%v", sc.StreamUID, archivePath, loadErr)
			}
			return nil
		}
		totalArchiveEntries += len(list)

		for _, e := range list {
			t, segErr := ParseSegmentTime(e.Filename)
			if segErr != nil {
				continue
			}
			inRange := (t.Equal(start) || t.After(start)) && (t.Equal(end) || t.Before(end))
			if inRange {
				entries = append(entries, FoundItem{Entry: e, Time: t, HourRel: rel})
				foundEntries++
			}
		}
		return nil
	})
	if err != nil {
		logging.Errorf("hls.find_segments.err walk_failed stream=%s err=%v", sc.StreamUID, err)
		return nil, err
	}

	logging.Debugf("hls.find_segments.summary stream=%s hours_scanned=%d archives_found=%d total_archive_entries=%d matched_entries=%d",
		sc.StreamUID, hoursScanned, archivesFound, totalArchiveEntries, foundEntries)

	if len(entries) == 0 {
		return nil, errors.New("no segments in range")
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Time.Before(entries[j].Time)
	})

	return entries, nil
}

func GenerateArchiveManifest(sc *config.StreamConfig, start, end time.Time) (string, error) {
	var entries []FoundItem
	hoursScanned := 0
	archivesFound := 0
	totalArchiveEntries := 0
	foundEntries := 0

	if sc.OutputDir == "" {
		logging.Errorf("hls.generate.err empty_output_dir stream=%s", sc.StreamUID)
	}

	err := filepath.Walk(sc.OutputDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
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
		hourTime, parseErr := time.ParseInLocation("2006/01/02/15", rel, time.Local)
		if parseErr != nil {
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
			t, parseErr := ParseSegmentTime(e.Filename)
			if parseErr != nil {
				continue
			}
			inRange := (t.Equal(start) || t.After(start)) && (t.Equal(end) || t.Before(end))
			if inRange {
				entries = append(entries, FoundItem{Entry: e, Time: t, HourRel: rel})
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
