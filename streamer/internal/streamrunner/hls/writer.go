package hls

import (
	"strings"
	"time"

	"videostream/internal/hlswriter"
	"videostream/internal/streamhls"
	"videostream/internal/streamstate"
)

// WriterHost exposes the StreamRunner surface required by the HLS writer loop.
type WriterHost interface {
	RuntimeHost
	HLSStopChan() <-chan struct{}
	HLSQueue() <-chan streamstate.PacketWithGen
	GenerationValue() int64
	LookupStreamState(idx int) *streamstate.StreamState
	EnsureSegmentState() *hlswriter.SegmentState
	UpdateWriterProgressNs(ns int64)
}

// RunWriter handles asynchronous HLS packet writing.
func RunWriter(host WriterHost) {
	if host == nil {
		return
	}

	queue := host.HLSQueue()
	if queue == nil {
		return
	}

	defer func() {
		for {
			select {
			case pg := <-queue:
				if pg.Pkt != nil {
					pg.Pkt.Unref()
					pg.Pkt.Free()
				}
			default:
				return
			}
		}
	}()

	for {
		select {
		case <-host.HLSStopChan():
			return
		case pg, ok := <-queue:
			if !ok {
				return
			}
			if pg.Pkt == nil {
				continue
			}
			host.UpdateWriterProgressNs(time.Now().UnixNano())

			if pg.Gen != host.GenerationValue() {
				pg.Pkt.Unref()
				pg.Pkt.Free()
				continue
			}

			s := pg.S
			if s == nil {
				s = host.LookupStreamState(pg.Pkt.StreamIndex())
			}
			if s == nil {
				pg.Pkt.Unref()
				pg.Pkt.Free()
				continue
			}

			reconnectReason := ""
			hardReconnectReason := ""
			host.LockHLSWrite()
			if pg.Gen != host.GenerationValue() {
				host.UnlockHLSWrite()
				pg.Pkt.Unref()
				pg.Pkt.Free()
				continue
			}
			segState := host.EnsureSegmentState()
			if segState == nil {
				host.UnlockHLSWrite()
				pg.Pkt.Unref()
				pg.Pkt.Free()
				continue
			}
			_ = streamhls.WritePacketLocked(pg.Pkt, s, NewRuntime(host))
			host.UpdateWriterProgressNs(time.Now().UnixNano())
			if segState.NeedInputHardReconnect {
				hardReconnectReason = strings.TrimSpace(segState.NeedInputHardReconnectInfo)
				if hardReconnectReason == "" {
					hardReconnectReason = "unrecoverable HLS segment transition"
				}
				segState.NeedInputHardReconnect = false
				segState.NeedInputHardReconnectInfo = ""
				segState.NeedInputReconnect = false
				segState.NeedInputReconnectInfo = ""
				segState.InvalidAVDropStreak = 0
				segState.LastInvalidAVDrop = time.Time{}
				segState.LastInvalidAVDropLog = time.Time{}
				segState.CorruptInputStreak = 0
				segState.LastCorruptInputAt = time.Time{}
				segState.LastCorruptInputLog = time.Time{}
				segState.LastCorruptInputMedia = 0
				segState.LastCorruptInputStream = 0
			} else if segState.NeedInputReconnect {
				reconnectReason = strings.TrimSpace(segState.NeedInputReconnectInfo)
				if reconnectReason == "" {
					reconnectReason = "repeated invalid A/V segments"
				}
				segState.NeedInputReconnect = false
				segState.NeedInputReconnectInfo = ""
				segState.InvalidAVDropStreak = 0
				segState.LastInvalidAVDrop = time.Time{}
				segState.LastInvalidAVDropLog = time.Time{}
				segState.CorruptInputStreak = 0
				segState.LastCorruptInputAt = time.Time{}
				segState.LastCorruptInputLog = time.Time{}
				segState.LastCorruptInputMedia = 0
				segState.LastCorruptInputStream = 0
			}
			host.UnlockHLSWrite()

			if hardReconnectReason != "" {
				host.RequestInputReconnectHard(hardReconnectReason)
			} else if reconnectReason != "" {
				host.RequestInputReconnect(reconnectReason)
			}

			pg.Pkt.Unref()
			pg.Pkt.Free()
		}
	}
}
