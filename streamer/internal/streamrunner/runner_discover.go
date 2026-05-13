package streamrunner

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"videostream/internal/logging"
	"videostream/internal/streamio"

	"github.com/asticode/go-astiav"
)

func (r *StreamRunner) discoverInputStreamState(idx int) *StreamState {
	if r == nil || r.IFC == nil {
		return nil
	}

	for _, is := range r.IFC.Streams() {
		if is.Index() != idx {
			continue
		}
		mt := is.CodecParameters().MediaType()
		if mt != astiav.MediaTypeVideo && mt != astiav.MediaTypeAudio {
			return nil
		}

		ss := &StreamState{
			InputStream:       is,
			CachedMediaType:   mt,
			CachedCodecID:     is.CodecParameters().CodecID(),
			CachedTimeBase:    is.TimeBase(),
			SeenKeyFrame:      false,
			LastPts:           -1,
			LastRTSPPlayEpoch: 0,
			SentInitNALUs:     false,
		}
		if err := initBSF(ss); err != nil {
			logging.Warnf("failed to init BSF for dynamically discovered stream idx:%d uid:%s: %v", idx, r.SC.StreamUID, err)
			ss.Close()
			return nil
		}
		primeTranscodeOverrides(r.SC, map[int]*StreamState{idx: ss})

		r.StreamsMu.Lock()
		if r.Streams == nil {
			r.Streams = make(map[int]*StreamState)
		}
		if existing := r.Streams[idx]; existing != nil {
			r.StreamsMu.Unlock()
			ss.Close()
			return existing
		}
		r.Streams[idx] = ss
		r.StreamsMu.Unlock()

		logging.Warnf("discovered new input stream idx:%d media:%v codec:%v uid:%s",
			idx, ss.CachedMediaType, ss.CachedCodecID, r.SC.StreamUID)
		return ss
	}
	return nil
}

func logInputOpenStats(streamUID string, action string, stats streamio.InputOpenStats) {
	if strings.TrimSpace(streamUID) == "" {
		streamUID = "unknown"
	}
	logging.Infof(
		"%s diagnostics (uid:%s): open_ms=%.1f probe_ms=%.1f total_ms=%.1f streams=%s",
		action,
		streamUID,
		float64(stats.OpenDuration)/float64(time.Millisecond),
		float64(stats.StreamInfoDuration)/float64(time.Millisecond),
		float64(stats.TotalDuration)/float64(time.Millisecond),
		stats.StreamSummary(),
	)
}

func (r *StreamRunner) startUnknownStreamGraceWindow() {
	if r == nil {
		return
	}
	r.UnknownStreamMu.Lock()
	r.UnknownStreamGraceUntil = time.Now().Add(postReopenUnknownStreamGraceWindow)
	r.UnknownStreamGraceMissCount = make(map[int]int)
	r.UnknownStreamGraceLogged = make(map[int]bool)
	r.UnknownStreamIgnoredInputLogged = make(map[int]bool)
	r.UnknownStreamPostReopenActive = true
	r.UnknownStreamLastDiscoveredIndex = -1
	r.UnknownStreamMu.Unlock()
}

func (r *StreamRunner) clearUnknownStreamMiss(idx int) {
	if r == nil {
		return
	}
	r.UnknownStreamMu.Lock()
	if r.UnknownStreamGraceMissCount != nil {
		delete(r.UnknownStreamGraceMissCount, idx)
	}
	if r.UnknownStreamGraceLogged != nil {
		delete(r.UnknownStreamGraceLogged, idx)
	}
	if r.UnknownStreamIgnoredInputLogged != nil {
		delete(r.UnknownStreamIgnoredInputLogged, idx)
	}
	r.UnknownStreamLastDiscoveredIndex = idx
	r.UnknownStreamMu.Unlock()
}

func (r *StreamRunner) classifyInputStreamIndex(idx int) (bool, bool, astiav.MediaType, astiav.CodecID) {
	if r == nil || r.IFC == nil {
		return false, false, 0, 0
	}
	for _, is := range r.IFC.Streams() {
		if is == nil || is.Index() != idx || is.CodecParameters() == nil {
			continue
		}
		mt := is.CodecParameters().MediaType()
		recoverable := mt == astiav.MediaTypeVideo || mt == astiav.MediaTypeAudio
		return true, recoverable, mt, is.CodecParameters().CodecID()
	}
	return false, false, 0, 0
}

func (r *StreamRunner) noteIgnoredNonAVInputStream(idx int, mediaType astiav.MediaType, codecID astiav.CodecID) {
	if r == nil {
		return
	}
	r.UnknownStreamMu.Lock()
	if r.UnknownStreamIgnoredInputLogged == nil {
		r.UnknownStreamIgnoredInputLogged = make(map[int]bool)
	}
	if r.UnknownStreamIgnoredInputLogged[idx] {
		r.UnknownStreamMu.Unlock()
		return
	}
	r.UnknownStreamIgnoredInputLogged[idx] = true
	if r.UnknownStreamGraceMissCount != nil {
		delete(r.UnknownStreamGraceMissCount, idx)
	}
	if r.UnknownStreamGraceLogged != nil {
		delete(r.UnknownStreamGraceLogged, idx)
	}
	r.UnknownStreamMu.Unlock()

	uid := "unknown"
	if r.SC != nil {
		uid = r.SC.StreamUID
	}
	logging.Warnf(
		"ignoring known non-A/V input stream (uid:%s idx:%d media:%s codec:%v known=%s input=%s)",
		uid,
		idx,
		mediaTypeLabel(mediaType),
		codecID,
		r.knownStreamIndexesSnapshot(),
		r.inputStreamIndexesSnapshot(),
	)
}

func (r *StreamRunner) knownStreamIndexesSnapshot() string {
	if r == nil {
		return "-"
	}
	r.StreamsMu.RLock()
	defer r.StreamsMu.RUnlock()
	if len(r.Streams) == 0 {
		return "-"
	}
	indexes := make([]int, 0, len(r.Streams))
	for idx := range r.Streams {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	parts := make([]string, 0, len(indexes))
	for _, idx := range indexes {
		ss := r.Streams[idx]
		if ss == nil {
			parts = append(parts, fmt.Sprintf("%d:nil", idx))
			continue
		}
		parts = append(parts, fmt.Sprintf("%d:%s/%v", idx, mediaTypeLabel(ss.CachedMediaType), ss.CachedCodecID))
	}
	return strings.Join(parts, ",")
}

func (r *StreamRunner) inputStreamIndexesSnapshot() string {
	if r == nil || r.IFC == nil {
		return "-"
	}
	streams := r.IFC.Streams()
	if len(streams) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(streams))
	for _, is := range streams {
		if is == nil || is.CodecParameters() == nil {
			continue
		}
		parts = append(parts, fmt.Sprintf("%d:%s/%v", is.Index(), mediaTypeLabel(is.CodecParameters().MediaType()), is.CodecParameters().CodecID()))
	}
	if len(parts) == 0 {
		return "-"
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func (r *StreamRunner) lookupOrRecoverStreamState(idx int, now time.Time) (*StreamState, bool, string) {
	if r == nil {
		return nil, false, ""
	}

	r.StreamsMu.RLock()
	s := r.Streams[idx]
	r.StreamsMu.RUnlock()
	if s != nil {
		return s, false, ""
	}

	if exists, recoverable, mediaType, codecID := r.classifyInputStreamIndex(idx); exists && !recoverable {
		r.noteIgnoredNonAVInputStream(idx, mediaType, codecID)
		return nil, true, ""
	}

	if discovered := r.discoverInputStreamState(idx); discovered != nil {
		r.clearUnknownStreamMiss(idx)
		uid := "unknown"
		if r.SC != nil {
			uid = r.SC.StreamUID
		}
		logging.Warnf(
			"late input stream discovered after reopen (uid:%s idx:%d media:%s codec:%v known=%s input=%s)",
			uid,
			idx,
			mediaTypeLabel(discovered.CachedMediaType),
			discovered.CachedCodecID,
			r.knownStreamIndexesSnapshot(),
			r.inputStreamIndexesSnapshot(),
		)
		return discovered, false, ""
	}

	r.UnknownStreamMu.Lock()
	defer r.UnknownStreamMu.Unlock()

	missCount := 1
	if r.UnknownStreamGraceMissCount == nil {
		r.UnknownStreamGraceMissCount = make(map[int]int)
	} else {
		missCount = r.UnknownStreamGraceMissCount[idx] + 1
	}
	r.UnknownStreamGraceMissCount[idx] = missCount
	graceActive := r.UnknownStreamPostReopenActive && now.Before(r.UnknownStreamGraceUntil)
	if graceActive && missCount <= postReopenUnknownStreamMissLimit {
		if r.UnknownStreamGraceLogged == nil {
			r.UnknownStreamGraceLogged = make(map[int]bool)
		}
		if !r.UnknownStreamGraceLogged[idx] {
			r.UnknownStreamGraceLogged[idx] = true
			uid := "unknown"
			if r.SC != nil {
				uid = r.SC.StreamUID
			}
			logging.Warnf(
				"suppressing reconnect during open/reopen grace (uid:%s idx:%d misses=%d known=%s input=%s)",
				uid,
				idx,
				missCount,
				r.knownStreamIndexesSnapshot(),
				r.inputStreamIndexesSnapshot(),
			)
		}
		return nil, true, ""
	}

	r.UnknownStreamPostReopenActive = false
	reason := fmt.Sprintf("unknown stream index persisted after open/reopen grace idx:%d misses=%d known=%s input=%s",
		idx, missCount, r.knownStreamIndexesSnapshot(), r.inputStreamIndexesSnapshot())
	return nil, false, reason
}
