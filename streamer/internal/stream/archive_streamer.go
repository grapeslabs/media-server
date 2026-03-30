package stream

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"videostream/internal/logging"

	"videostream/internal/config"
	"videostream/internal/hls"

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

func tryArchiveMemoryReclaim(mountPath string, activeSessions int64) {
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
	trimProcessMemory()
	if logging.Enabled(logging.LevelDebug) {
		logging.Debugf("archive.mem reclaim done mount=%s", mountPath)
	}
}

// StartArchiveStream creates a new RTSP stream from archived segments and returns its URL.
func StartArchiveStream(sc *config.StreamConfig, startTs int64, duration int) (string, error) {
	if GlobalFactory == nil {
		return "", fmt.Errorf("global factory not initialized")
	}

	segments, err := collectSegments(sc, startTs, int64(duration))
	if err != nil {
		return "", fmt.Errorf("collect segments: %w", err)
	}
	if len(segments) == 0 {
		return "", fmt.Errorf("no segments found in the requested range")
	}

	desc, err := buildDescriptionFromSegment(filepath.Join(sc.OutputDir, segments[0].Path))
	if err != nil {
		return "", fmt.Errorf("build description: %w", err)
	}

	mountPath := fmt.Sprintf("archive/%s/%d/%d", sc.StreamUID, startTs, duration)
	stream := &gortsplib.ServerStream{
		Server: GlobalFactory.server,
		Desc:   desc,
	}
	if err := stream.Initialize(); err != nil {
		return "", fmt.Errorf("stream initialize: %w", err)
	}

	GlobalFactory.handler.AddStream(mountPath, stream, sc.StreamUID)
	logging.Infof("ArchiveStream: RTSP mount created /%s", mountPath)

	go runArchiveStream(sc, segments, stream, mountPath)

	return mountPath, nil
}

type archiveSegment struct {
	Ts   int64
	Dur  float64
	Path string
}

func collectSegments(sc *config.StreamConfig, startTs, duration int64) ([]archiveSegment, error) {
	endTs := startTs + duration
	startTimeLocal := time.Unix(startTs, 0).In(time.Local)
	endTimeLocal := time.Unix(endTs, 0).In(time.Local)

	var segments []archiveSegment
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
				segEndTs := ts + int64(math.Ceil(e.Duration))
				if ts < endTs && segEndTs > startTs {
					segments = append(segments, archiveSegment{
						Ts:   ts,
						Dur:  e.Duration,
						Path: filepath.ToSlash(filepath.Join(hourRel, e.Filename)),
					})
				}
			}
		}
		currentHour = currentHour.Add(time.Hour)
	}

	sort.Slice(segments, func(i, j int) bool { return segments[i].Ts < segments[j].Ts })
	return segments, nil
}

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

func buildDescriptionFromSegment(path string) (*description.Session, error) {
	ifc := astiav.AllocFormatContext()
	defer ifc.Free()

	if err := ifc.OpenInput(path, nil, nil); err != nil {
		return nil, err
	}
	defer ifc.CloseInput()

	if err := ifc.FindStreamInfo(nil); err != nil {
		return nil, err
	}

	return buildDescription(ifc, &config.StreamConfig{}, false), nil
}

func runArchiveStream(sc *config.StreamConfig, segments []archiveSegment, stream *gortsplib.ServerStream, mountPath string) {
	var streams map[int]*StreamState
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
		GlobalFactory.handler.RemoveStream(mountPath)
		stream.Close()
		logging.Debugf("RTSP: removed stream for mount: /%s", mountPath)
		logArchiveMemStats("after_cleanup", mountPath)
		remaining := atomic.AddInt64(&archiveActiveSessions, -1)
		if logging.Enabled(logging.LevelDebug) {
			logging.Debugf("archive.mem session_close mount=%s active_sessions=%d", mountPath, remaining)
		}
		tryArchiveMemoryReclaim(mountPath, remaining)
	}()

	logging.Infof("ArchiveStream: starting %s", mountPath)
	logArchiveMemStats("start", mountPath)

	if len(segments) == 0 {
		return
	}

	var err error
	streams, err = initEncoders(filepath.Join(sc.OutputDir, segments[0].Path), stream)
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
		segDur, err := streamSegment(filepath.Join(sc.OutputDir, seg.Path), stream, streams, pkt, startTime, cumulativeDuration)
		if err != nil {
			logging.Errorf("ArchiveStream: error streaming segment %s: %v", seg.Path, err)
			return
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

func streamSegment(path string, stream *gortsplib.ServerStream, streams map[int]*StreamState, pkt *astiav.Packet, startTime time.Time, cumulativeDuration time.Duration) (time.Duration, error) {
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

		if err := handleArchivePacket(pkt, ss, stream); err != nil {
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

func handleArchivePacket(pkt *astiav.Packet, s *StreamState, gstream *gortsplib.ServerStream) error {
	if gstream == nil || s.RTPEncoder == nil || s.DescMedia == nil {
		return nil
	}

	if pkt.Data() == nil || len(pkt.Data()) == 0 {
		return nil
	}

	pts := pkt.Pts()
	tb := s.CachedTimeBase
	rtpTs := uint32((pts * s.ClockRate * int64(tb.Num()) / int64(tb.Den())) & 0xffffffff)

	pkts, err := encodeRTPPackets(pkt.Data(), rtpTs, s.RTPEncoder)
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
			if isNoReadersErr(err) || isNetErrorTemporary(err) {
				continue
			}
			return err
		}
	}
	return nil
}

func isNoReadersErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no readers")
}
