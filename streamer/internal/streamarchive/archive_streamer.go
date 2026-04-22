package streamarchive

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"videostream/internal/archivestorage"
	"videostream/internal/logging"
	"videostream/internal/rtputil"

	"videostream/internal/config"
	"videostream/internal/hlsarchive"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
)

var (
	archiveActiveSessions   int64
	archiveReclaimMu        sync.Mutex
	archiveLastReclaimAt    time.Time
	archiveReclaimMinPeriod = 3 * time.Second
)

func logArchiveMemStats(phase, mountPath string) {
	if !logging.Enabled(logging.LevelDebug) {
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	logging.Debugf("archive.mem phase=%s mount=%s heap_alloc_mb=%.1f heap_inuse_mb=%.1f heap_idle_mb=%.1f heap_released_mb=%.1f num_gc=%d goroutines=%d",
		phase,
		mountPath,
		float64(ms.HeapAlloc)/(1024*1024),
		float64(ms.HeapInuse)/(1024*1024),
		float64(ms.HeapIdle)/(1024*1024),
		float64(ms.HeapReleased)/(1024*1024),
		ms.NumGC,
		runtime.NumGoroutine(),
	)
}

func tryArchiveMemoryReclaim(host Host, mountPath string, activeSessions int64) {
	if activeSessions > 0 {
		if logging.Enabled(logging.LevelDebug) {
			logging.Debugf("archive.mem reclaim skipped mount=%s active_sessions=%d", mountPath, activeSessions)
		}
		return
	}

	archiveReclaimMu.Lock()
	defer archiveReclaimMu.Unlock()

	now := time.Now()
	if !archiveLastReclaimAt.IsZero() && now.Sub(archiveLastReclaimAt) < archiveReclaimMinPeriod {
		if logging.Enabled(logging.LevelDebug) {
			logging.Debugf("archive.mem reclaim throttled mount=%s since_last=%s", mountPath, now.Sub(archiveLastReclaimAt))
		}
		return
	}
	archiveLastReclaimAt = now

	if logging.Enabled(logging.LevelDebug) {
		logging.Debugf("archive.mem reclaim start mount=%s", mountPath)
	}
	runtime.GC()
	debug.FreeOSMemory()
	if host != nil {
		host.TrimProcessMemory()
	}
	if logging.Enabled(logging.LevelDebug) {
		logging.Debugf("archive.mem reclaim done mount=%s", mountPath)
	}
}

// StartArchiveStream creates a new RTSP stream from archived segments and returns its URL.
func StartArchiveStream(host Host, sc *config.StreamConfig, startTs int64, duration int) (string, error) {
	if host == nil {
		return "", fmt.Errorf("archive host not initialized")
	}
	if host.RTSPServer() == nil {
		return "", fmt.Errorf("rtsp server not initialized")
	}
	if sc == nil {
		return "", fmt.Errorf("stream config is nil")
	}
	if sc.ArchiveDisabled {
		return "", fmt.Errorf("archive disabled")
	}

	segments, err := collectSegments(sc, startTs, int64(duration))
	if err != nil {
		return "", fmt.Errorf("collect segments: %w", err)
	}
	if len(segments) == 0 {
		return "", fmt.Errorf("no segments found in the requested range")
	}

	stagingRoot, err := os.MkdirTemp(sc.OutputDir, ".archive-rtsp-stage-*")
	if err != nil {
		return "", fmt.Errorf("create staging dir: %w", err)
	}
	keepStaging := false
	defer func() {
		if keepStaging {
			return
		}
		_ = os.RemoveAll(stagingRoot)
	}()

	firstResolved, err := resolveArchiveSegmentPath(sc, segments[0], stagingRoot)
	if err != nil {
		return "", fmt.Errorf("resolve first segment path: %w", err)
	}

	desc, err := buildDescriptionFromSegment(host, firstResolved.path)
	if err != nil {
		return "", fmt.Errorf("build description: %w", err)
	}

	mountPath := fmt.Sprintf("archive/%s/%d/%d", sc.StreamUID, startTs, duration)
	stream := &gortsplib.ServerStream{
		Server: host.RTSPServer(),
		Desc:   desc,
	}
	if err := stream.Initialize(); err != nil {
		return "", fmt.Errorf("stream initialize: %w", err)
	}

	host.AddStream(mountPath, stream, sc.StreamUID)
	logging.Infof("ArchiveStream: RTSP mount created /%s", mountPath)

	keepStaging = true
	go runArchiveStream(host, sc, segments, stream, mountPath, stagingRoot, firstResolved)

	return mountPath, nil
}

type archiveSegment struct {
	Ts    int64
	Dur   float64
	Path  string
	Hints []archivestorage.BackendHint
}

type resolvedArchiveSegment struct {
	path     string
	staged   bool
	sizeByte int64
}

func collectSegments(sc *config.StreamConfig, startTs, duration int64) ([]archiveSegment, error) {
	endTs := startTs + duration
	startTimeLocal := time.Unix(startTs, 0).In(time.Local)
	endTimeLocal := time.Unix(endTs, 0).In(time.Local)

	records, err := hlsarchive.QueryReadableSegmentCandidatesInRange(sc, startTimeLocal, endTimeLocal)
	if err != nil {
		return nil, err
	}

	segments := make([]archiveSegment, 0, len(records))
	for _, rec := range records {
		ts := rec.StartTime.Unix()
		segEndTs := rec.EndTime.Unix()
		if ts < endTs && segEndTs > startTs {
			segments = append(segments, archiveSegment{
				Ts:    ts,
				Dur:   float64(rec.DurationMS) / 1000.0,
				Path:  filepath.ToSlash(rec.RelativePath),
				Hints: append([]archivestorage.BackendHint(nil), rec.ResolverHints...),
			})
		}
	}
	sort.Slice(segments, func(i, j int) bool { return segments[i].Ts < segments[j].Ts })
	return segments, nil
}

func resolveArchiveSegmentPath(sc *config.StreamConfig, seg archiveSegment, stagingRoot string) (resolvedArchiveSegment, error) {
	if sc == nil {
		return resolvedArchiveSegment{}, fmt.Errorf("nil stream config")
	}
	relPath := filepath.ToSlash(strings.TrimSpace(seg.Path))
	if relPath == "" {
		return resolvedArchiveSegment{}, fmt.Errorf("empty segment path")
	}

	localPath, err := archivestorage.ResolveLocalSegmentPath(sc.OutputDir, relPath)
	if err != nil {
		return resolvedArchiveSegment{}, err
	}
	if info, statErr := os.Stat(localPath); statErr == nil {
		if info.IsDir() {
			return resolvedArchiveSegment{}, fmt.Errorf("segment path points to directory: %s", localPath)
		}
		return resolvedArchiveSegment{
			path:     localPath,
			staged:   false,
			sizeByte: info.Size(),
		}, nil
	} else if !os.IsNotExist(statErr) {
		return resolvedArchiveSegment{}, statErr
	}

	resolver := archivestorage.DefaultResolverSnapshot()
	if resolver == nil {
		return resolvedArchiveSegment{}, fmt.Errorf("storage resolver is not configured")
	}

	object, err := resolver.OpenSegmentWithHints(sc, archivestorage.OpenRequest{
		RelativePath: relPath,
		Hints:        seg.Hints,
	})
	if err != nil {
		return resolvedArchiveSegment{}, err
	}
	if object == nil || object.Reader == nil {
		return resolvedArchiveSegment{}, fmt.Errorf("resolver returned empty object for %s", relPath)
	}
	defer object.Reader.Close()

	stagePath, err := archivestorage.ResolvePathWithinOutput(stagingRoot, relPath)
	if err != nil {
		return resolvedArchiveSegment{}, err
	}
	if err := os.MkdirAll(filepath.Dir(stagePath), 0o755); err != nil {
		return resolvedArchiveSegment{}, err
	}
	tmpPath := stagePath + ".tmp"
	stageFile, err := os.Create(tmpPath)
	if err != nil {
		return resolvedArchiveSegment{}, err
	}
	written, copyErr := io.Copy(stageFile, object.Reader)
	closeErr := stageFile.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return resolvedArchiveSegment{}, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return resolvedArchiveSegment{}, closeErr
	}
	if err := os.Rename(tmpPath, stagePath); err != nil {
		_ = os.Remove(tmpPath)
		return resolvedArchiveSegment{}, err
	}
	return resolvedArchiveSegment{
		path:     stagePath,
		staged:   true,
		sizeByte: written,
	}, nil
}

func buildDescriptionFromSegment(host Host, path string) (*description.Session, error) {
	ifc := astiav.AllocFormatContext()
	defer ifc.Free()

	if err := ifc.OpenInput(path, nil, nil); err != nil {
		return nil, err
	}
	defer ifc.CloseInput()

	if err := ifc.FindStreamInfo(nil); err != nil {
		return nil, err
	}

	return host.BuildDescription(ifc, &config.StreamConfig{}, false), nil
}

func runArchiveStream(host Host, sc *config.StreamConfig, segments []archiveSegment, stream *gortsplib.ServerStream, mountPath string, stagingRoot string, firstResolved resolvedArchiveSegment) {
	var streams map[int]*StreamState
	var stagedFiles int64
	var stagedBytes int64
	if firstResolved.staged {
		stagedFiles = 1
		stagedBytes = firstResolved.sizeByte
	}
	activeSessions := atomic.AddInt64(&archiveActiveSessions, 1)
	if logging.Enabled(logging.LevelDebug) {
		logging.Debugf("archive.mem session_open mount=%s active_sessions=%d", mountPath, activeSessions)
	}

	defer func() {
		logArchiveMemStats("before_cleanup", mountPath)
		for _, s := range streams {
			if s != nil {
				s.Close()
			}
		}
		streams = nil
		segments = nil
		if host != nil {
			host.RemoveStream(mountPath)
		}
		stream.Close()
		if strings.TrimSpace(stagingRoot) != "" {
			if err := os.RemoveAll(stagingRoot); err != nil {
				logging.Warnf("ArchiveStream: cleanup staging dir failed mount=%s dir=%s err=%v", mountPath, stagingRoot, err)
			}
		}
		if stagedFiles > 0 {
			logging.Infof("ArchiveStream: cleaned staged remote payloads mount=%s files=%d bytes=%d", mountPath, stagedFiles, stagedBytes)
		}
		logging.Debugf("RTSP: removed stream for mount: /%s", mountPath)
		logArchiveMemStats("after_cleanup", mountPath)
		remaining := atomic.AddInt64(&archiveActiveSessions, -1)
		if logging.Enabled(logging.LevelDebug) {
			logging.Debugf("archive.mem session_close mount=%s active_sessions=%d", mountPath, remaining)
		}
		tryArchiveMemoryReclaim(host, mountPath, remaining)
	}()

	logging.Infof("ArchiveStream: starting %s", mountPath)
	logArchiveMemStats("start", mountPath)

	if len(segments) == 0 {
		return
	}

	var err error
	streams, err = initEncoders(firstResolved.path, stream)
	if err != nil {
		logging.Errorf("ArchiveStream: initEncoders error: %v", err)
		return
	}

	pkt := astiav.AllocPacket()
	if pkt == nil {
		logging.Errorf("ArchiveStream: failed to allocate packet")
		return
	}
	defer func() {
		pkt.Unref()
		pkt.Free()
	}()

	startTime := time.Now()
	var cumulativeDuration time.Duration

	for segIdx, seg := range segments {
		resolved := firstResolved
		if segIdx > 0 {
			resolved, err = resolveArchiveSegmentPath(sc, seg, stagingRoot)
			if err != nil {
				logging.Errorf("ArchiveStream: resolve segment path error %s: %v", seg.Path, err)
				return
			}
			if resolved.staged {
				stagedFiles++
				stagedBytes += resolved.sizeByte
			}
		}

		segDur, err := streamSegment(host, resolved.path, stream, streams, pkt, startTime, cumulativeDuration)
		if err != nil {
			logging.Errorf("ArchiveStream: error streaming segment %s: %v", seg.Path, err)
			return
		}
		if resolved.staged {
			if rmErr := os.Remove(resolved.path); rmErr != nil && !os.IsNotExist(rmErr) {
				logging.Warnf("ArchiveStream: cleanup staged segment failed path=%s err=%v", resolved.path, rmErr)
			}
		}
		cumulativeDuration += segDur

		if segIdx < len(segments)-1 {
			time.Sleep(10 * time.Millisecond)
		}
	}

	time.Sleep(1 * time.Second)
	logging.Infof("ArchiveStream: finished %s", mountPath)
}

func initEncoders(path string, gstream *gortsplib.ServerStream) (map[int]*StreamState, error) {
	ifc := astiav.AllocFormatContext()
	defer ifc.Free()

	if err := ifc.OpenInput(path, nil, nil); err != nil {
		return nil, err
	}
	defer ifc.CloseInput()

	if err := ifc.FindStreamInfo(nil); err != nil {
		return nil, err
	}

	streams := make(map[int]*StreamState)
	for _, is := range ifc.Streams() {
		mt := is.CodecParameters().MediaType()
		if mt != astiav.MediaTypeVideo && mt != astiav.MediaTypeAudio {
			continue
		}
		streams[is.Index()] = &StreamState{
			InputStream:     is,
			CachedMediaType: mt,
			CachedCodecID:   is.CodecParameters().CodecID(),
			CachedTimeBase:  is.TimeBase(),
			LastPts:         -1,
		}
	}

	if err := bindRTPEncodersForArchive(streams, gstream, ifc); err != nil {
		return nil, err
	}
	return streams, nil
}

func streamSegment(host Host, path string, stream *gortsplib.ServerStream, streams map[int]*StreamState, pkt *astiav.Packet, startTime time.Time, cumulativeDuration time.Duration) (time.Duration, error) {
	ifc := astiav.AllocFormatContext()
	defer ifc.Free()

	if err := ifc.OpenInput(path, nil, nil); err != nil {
		return 0, err
	}
	defer ifc.CloseInput()

	if err := ifc.FindStreamInfo(nil); err != nil {
		return 0, err
	}

	var firstPTS int64 = -1
	var segmentDuration time.Duration

	for {
		if err := ifc.ReadFrame(pkt); err != nil {
			pkt.Unref()
			break
		}

		ss := streams[pkt.StreamIndex()]
		if ss == nil {
			pkt.Unref()
			continue
		}

		tb := ss.CachedTimeBase
		pts := pkt.Pts()

		if firstPTS < 0 {
			firstPTS = pts
		}

		relPTS := pts - firstPTS
		if relPTS < 0 {
			relPTS = 0
		}

		ptsTimeNs := float64(relPTS) * float64(tb.Num()) / float64(tb.Den()) * 1e9
		ptsTime := time.Duration(ptsTimeNs)

		targetTime := startTime.Add(cumulativeDuration + ptsTime)
		if delay := time.Until(targetTime); delay > 0 {
			if delay > 5*time.Second {
				logging.Warnf("ArchiveStream: detected large delay (%v), capping to 100ms", delay)
				delay = 100 * time.Millisecond
			}
			time.Sleep(delay)
		}

		segmentDuration = ptsTime

		if err := handleArchivePacket(host, pkt, ss, stream); err != nil {
			pkt.Unref()
			return segmentDuration, err
		}
		pkt.Unref()
	}

	return segmentDuration, nil
}

func bindRTPEncodersForArchive(streams map[int]*StreamState, gstream *gortsplib.ServerStream, ifc *astiav.FormatContext) error {
	used := make([]bool, len(gstream.Desc.Medias))
	for _, is := range ifc.Streams() {
		ss, ok := streams[is.Index()]
		if !ok {
			continue
		}
		for mi, med := range gstream.Desc.Medias {
			if used[mi] {
				continue
			}
			if med.Type == description.MediaTypeVideo && is.CodecParameters().MediaType() == astiav.MediaTypeVideo {
				if len(med.Formats) > 0 {
					switch f := med.Formats[0].(type) {
					case *format.H264:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						ss.RTPEncoder = enc
						ss.ClockRate = 90000
						ss.DescMedia = med
						used[mi] = true
						goto next
					case *format.H265:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						ss.RTPEncoder = enc
						ss.ClockRate = 90000
						ss.DescMedia = med
						used[mi] = true
						goto next
					}
				}
			}
			if med.Type == description.MediaTypeAudio && is.CodecParameters().MediaType() == astiav.MediaTypeAudio {
				if len(med.Formats) > 0 {
					switch f := med.Formats[0].(type) {
					case *format.MPEG4Audio:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						clock := int64(is.CodecParameters().SampleRate())
						if clock == 0 {
							clock = 48000
						}
						ss.RTPEncoder = enc
						ss.ClockRate = clock
						ss.DescMedia = med
						used[mi] = true
						goto next
					case *format.Opus:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						clock := int64(is.CodecParameters().SampleRate())
						if clock == 0 {
							clock = 48000
						}
						ss.RTPEncoder = enc
						ss.ClockRate = clock
						ss.DescMedia = med
						used[mi] = true
						goto next
					case *format.G711:
						enc, err := f.CreateEncoder()
						if err != nil {
							return err
						}
						clock := int64(is.CodecParameters().SampleRate())
						if clock == 0 {
							clock = 8000
						}
						ss.RTPEncoder = enc
						ss.ClockRate = clock
						ss.DescMedia = med
						used[mi] = true
						goto next
					}
				}
			}
		next:
		}
	}
	return nil
}

func handleArchivePacket(host Host, pkt *astiav.Packet, s *StreamState, gstream *gortsplib.ServerStream) error {
	if gstream == nil || s.RTPEncoder == nil || s.DescMedia == nil {
		return nil
	}

	if pkt.Data() == nil || len(pkt.Data()) == 0 {
		return nil
	}

	pts := pkt.Pts()
	tb := s.CachedTimeBase
	rtpTs := uint32((pts * s.ClockRate * int64(tb.Num()) / int64(tb.Den())) & 0xffffffff)

	pkts, err := host.EncodeRTPPackets(pkt.Data(), rtpTs, s.RTPEncoder)
	if err != nil {
		return err
	}

	for _, p := range pkts {
		if p == nil {
			continue
		}
		p.Header.Timestamp = rtpTs
		if err := gstream.WritePacketRTP(s.DescMedia, p); err != nil {
			// For archive replay, keep stream alive for full requested interval even without active readers.
			if rtputil.IsNoReadersErr(err) || host.IsNetErrorTemporary(err) {
				continue
			}
			return err
		}
	}
	return nil
}
