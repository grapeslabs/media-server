package hlsarchive

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/config"
	"videostream/internal/logging"
)

type SegmentRecord struct {
	ID            int64
	StartTime     time.Time
	EndTime       time.Time
	DurationMS    int64
	Discontinuity bool
	RelativePath  string
	SizeBytes     int64
	StorageState  string
}

func QuerySegmentsInRange(sc *config.StreamConfig, start, end time.Time) ([]SegmentRecord, error) {
	if sc == nil {
		return nil, fmt.Errorf("nil stream config")
	}
	if strings.TrimSpace(sc.OutputDir) == "" {
		logging.Errorf("hls.query_segments.err empty_output_dir stream=%s", sc.StreamUID)
		return nil, fmt.Errorf("empty output dir")
	}
	idx, release, err := acquireIndex(sc.OutputDir)
	if err != nil {
		logging.Errorf("hls.query_segments.err open_index stream=%s err=%v", sc.StreamUID, err)
		return nil, err
	}
	defer release()

	out, err := querySegmentsOverlap(idx, start, end)
	if err != nil {
		logging.Errorf("hls.query_segments.err query stream=%s err=%v", sc.StreamUID, err)
		return nil, err
	}
	return out, nil
}

func QueryLatestSegments(sc *config.StreamConfig, limit int) ([]SegmentRecord, error) {
	if sc == nil {
		return nil, fmt.Errorf("nil stream config")
	}
	if strings.TrimSpace(sc.OutputDir) == "" {
		return nil, fmt.Errorf("empty output dir")
	}
	idx, release, err := acquireIndex(sc.OutputDir)
	if err != nil {
		return nil, err
	}
	defer release()

	items, err := idx.QueryLatestSegments(nil, limit)
	if err != nil {
		return nil, err
	}
	out := make([]SegmentRecord, 0, len(items))
	for _, seg := range items {
		out = append(out, SegmentRecord{
			ID:            seg.ID,
			StartTime:     seg.StartTime,
			EndTime:       seg.EndTime,
			DurationMS:    seg.DurationMS,
			Discontinuity: seg.Discontinuity,
			RelativePath:  filepath.ToSlash(seg.RelativePath),
			SizeBytes:     seg.SizeBytes,
			StorageState:  seg.StorageState,
		})
	}
	return out, nil
}

func FindClosestSegment(sc *config.StreamConfig, target time.Time, radius time.Duration) (*SegmentRecord, error) {
	if sc == nil {
		return nil, fmt.Errorf("nil stream config")
	}
	if strings.TrimSpace(sc.OutputDir) == "" {
		return nil, fmt.Errorf("empty output dir")
	}
	idx, release, err := acquireIndex(sc.OutputDir)
	if err != nil {
		return nil, err
	}
	defer release()

	rec, err := idx.FindClosestByStartTime(nil, target, radius)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, nil
	}
	return &SegmentRecord{
		ID:            rec.ID,
		StartTime:     rec.StartTime,
		EndTime:       rec.EndTime,
		DurationMS:    rec.DurationMS,
		Discontinuity: rec.Discontinuity,
		RelativePath:  filepath.ToSlash(rec.RelativePath),
		SizeBytes:     rec.SizeBytes,
		StorageState:  rec.StorageState,
	}, nil
}

func GenerateArchiveManifest(sc *config.StreamConfig, start, end time.Time) (string, error) {
	if sc == nil {
		return "", fmt.Errorf("nil stream config")
	}
	if strings.TrimSpace(sc.OutputDir) == "" {
		logging.Errorf("hls.archive_manifest.err empty_output_dir stream=%s", sc.StreamUID)
		return "", fmt.Errorf("empty output dir")
	}

	idx, release, err := acquireIndex(sc.OutputDir)
	if err != nil {
		logging.Errorf("hls.archive_manifest.err open_index stream=%s err=%v", sc.StreamUID, err)
		return "", err
	}
	defer release()

	segments, err := querySegmentsOverlap(idx, start, end)
	if err != nil {
		logging.Errorf("hls.archive_manifest.err query_segments stream=%s err=%v", sc.StreamUID, err)
		return "", err
	}
	if len(segments) == 0 {
		return "", fmt.Errorf("no segments in range")
	}

	markers, err := queryArchiveMarkersOverlap(idx, start, end)
	if err != nil {
		logging.Errorf("hls.archive_manifest.err query_markers stream=%s err=%v", sc.StreamUID, err)
		return "", err
	}

	maxDur := sc.SegmentDuration
	for _, seg := range segments {
		d := int((float64(seg.DurationMS) / 1000.0) + 0.5)
		if d > maxDur {
			maxDur = d
		}
	}

	lines := []string{
		"#EXTM3U",
		"#EXT-X-VERSION:8",
		fmt.Sprintf("#EXT-X-TARGETDURATION:%d", maxDur+1),
		"#EXT-X-PLAYLIST-TYPE:VOD",
	}

	prevSegmentDiscontinuity := false
	for i, seg := range segments {
		insertedDiscontinuity := false
		if i > 0 && hasMarkerBoundary(markers, segments[i-1], seg) {
			lines = append(lines, "#EXT-X-DISCONTINUITY")
			insertedDiscontinuity = true
		}
		if seg.Discontinuity && !prevSegmentDiscontinuity && !insertedDiscontinuity {
			lines = append(lines, "#EXT-X-DISCONTINUITY")
		}
		lines = append(lines,
			fmt.Sprintf("#EXTINF:%.3f,", float64(seg.DurationMS)/1000.0),
			filepath.ToSlash(seg.RelativePath),
		)
		prevSegmentDiscontinuity = seg.Discontinuity
	}
	lines = append(lines, "#EXT-X-ENDLIST")
	return strings.Join(lines, "\n") + "\n", nil
}

func querySegmentsOverlap(idx *archiveindex.Store, start, end time.Time) ([]SegmentRecord, error) {
	items, err := idx.QuerySegmentsOverlap(nil, start, end)
	if err != nil {
		return nil, err
	}
	out := make([]SegmentRecord, 0, len(items))
	for _, seg := range items {
		out = append(out, SegmentRecord{
			ID:            seg.ID,
			StartTime:     seg.StartTime,
			EndTime:       seg.EndTime,
			DurationMS:    seg.DurationMS,
			Discontinuity: seg.Discontinuity,
			RelativePath:  filepath.ToSlash(seg.RelativePath),
			SizeBytes:     seg.SizeBytes,
			StorageState:  seg.StorageState,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartTime.Equal(out[j].StartTime) {
			return out[i].ID < out[j].ID
		}
		return out[i].StartTime.Before(out[j].StartTime)
	})
	return out, nil
}

func queryArchiveMarkersOverlap(idx *archiveindex.Store, start, end time.Time) ([]archiveindex.ArchiveMarkerRecord, error) {
	items, err := idx.QueryArchiveMarkersOverlap(nil, start, end)
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].StartTime.Equal(items[j].StartTime) {
			return items[i].ID < items[j].ID
		}
		return items[i].StartTime.Before(items[j].StartTime)
	})
	return items, nil
}

func hasMarkerBoundary(markers []archiveindex.ArchiveMarkerRecord, previous, current SegmentRecord) bool {
	for _, marker := range markers {
		if marker.StartTime.After(current.StartTime) {
			break
		}
		if !marker.EndTime.After(previous.EndTime) {
			continue
		}
		return true
	}
	return false
}

func acquireIndex(outputDir string) (*archiveindex.Store, func(), error) {
	idx, err := archiveindex.Acquire(outputDir)
	if err != nil {
		return nil, nil, err
	}
	release := func() {
		if relErr := archiveindex.Release(outputDir); relErr != nil {
			logging.Warnf("hls.archiveindex.release_err output_dir=%s err=%v", outputDir, relErr)
		}
	}
	return idx, release, nil
}
