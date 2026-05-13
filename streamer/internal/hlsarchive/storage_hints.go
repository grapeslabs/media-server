package hlsarchive

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"videostream/internal/archiveindex"
	"videostream/internal/archivestorage"
	"videostream/internal/config"
)

const storageObjectStateActive = "active"

type ReadableSegmentCandidate struct {
	ID            int64
	StartTime     time.Time
	EndTime       time.Time
	DurationMS    int64
	Discontinuity bool
	RelativePath  string
	SizeBytes     int64
	StorageState  string
	ResolverHints []archivestorage.BackendHint
}

func BuildResolverHintsByRelativePath(sc *config.StreamConfig, relPath string) ([]archivestorage.BackendHint, error) {
	return buildResolverHints(sc, relPath, 0)
}

func BuildResolverHintsBySegmentID(sc *config.StreamConfig, segmentID int64) ([]archivestorage.BackendHint, error) {
	return buildResolverHints(sc, "", segmentID)
}

func BuildResolverHints(sc *config.StreamConfig, relPath string, segmentID int64) ([]archivestorage.BackendHint, error) {
	return buildResolverHints(sc, relPath, segmentID)
}

func buildResolverHints(sc *config.StreamConfig, relPath string, segmentID int64) ([]archivestorage.BackendHint, error) {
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

	resolvedSegmentID := segmentID
	if resolvedSegmentID <= 0 {
		seg, findErr := idx.FindSegmentByRelativePath(nil, relPath)
		if findErr != nil {
			return nil, findErr
		}
		if seg == nil {
			return []archivestorage.BackendHint{}, nil
		}
		resolvedSegmentID = seg.ID
	}

	if resolvedSegmentID <= 0 {
		return []archivestorage.BackendHint{}, nil
	}

	objects, err := idx.QueryStorageObjectsBySegment(nil, resolvedSegmentID)
	if err != nil {
		return nil, err
	}

	return collectActiveRemoteHints(objects), nil
}

func QueryReadableSegmentCandidatesInRange(sc *config.StreamConfig, start, end time.Time) ([]ReadableSegmentCandidate, error) {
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

	segments, err := querySegmentsOverlap(idx, start, end)
	if err != nil {
		return nil, err
	}

	out := make([]ReadableSegmentCandidate, 0, len(segments))
	for _, seg := range segments {
		objects, err := idx.QueryStorageObjectsBySegment(nil, seg.ID)
		if err != nil {
			return nil, err
		}
		hints := collectActiveRemoteHints(objects)
		if !storageStateHasReadableLocalCopy(seg.StorageState) && len(hints) == 0 {
			continue
		}
		out = append(out, ReadableSegmentCandidate{
			ID:            seg.ID,
			StartTime:     seg.StartTime,
			EndTime:       seg.EndTime,
			DurationMS:    seg.DurationMS,
			Discontinuity: seg.Discontinuity,
			RelativePath:  filepath.ToSlash(seg.RelativePath),
			SizeBytes:     seg.SizeBytes,
			StorageState:  seg.StorageState,
			ResolverHints: hints,
		})
	}
	return out, nil
}

func collectActiveRemoteHints(objects []archiveindex.StorageObjectRecord) []archivestorage.BackendHint {
	out := make([]archivestorage.BackendHint, 0, len(objects))
	seen := make(map[string]struct{}, len(objects))
	for _, object := range objects {
		if strings.TrimSpace(object.State) != storageObjectStateActive {
			continue
		}
		backendName := strings.TrimSpace(object.BackendName)
		if backendName == "" || backendName == archiveindex.LocalBackendName {
			continue
		}
		objectKey := normalizeStorageObjectKey(object.ObjectKey)
		if objectKey == "" {
			continue
		}
		seenKey := backendName + "\n" + objectKey
		if _, ok := seen[seenKey]; ok {
			continue
		}
		seen[seenKey] = struct{}{}
		out = append(out, archivestorage.BackendHint{
			BackendName: backendName,
			ObjectKey:   objectKey,
		})
	}
	return out
}

func normalizeStorageObjectKey(objectKey string) string {
	out := strings.TrimSpace(objectKey)
	out = strings.ReplaceAll(out, `\`, `/`)
	return filepath.ToSlash(out)
}

func storageStateHasReadableLocalCopy(state string) bool {
	return strings.ToLower(strings.TrimSpace(state)) != "remote"
}
