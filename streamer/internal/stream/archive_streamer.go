package stream

import (
	"fmt"

	"videostream/internal/config"
	"videostream/internal/rtputil"
	"videostream/internal/streamarchive"
	"videostream/internal/streamio"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/pion/rtp"
)

type archiveHost struct {
	factory *StreamFactory
}

func (h archiveHost) RTSPServer() *gortsplib.Server {
	if h.factory == nil {
		return nil
	}
	return h.factory.server
}

func (h archiveHost) AddStream(mountPath string, stream *gortsplib.ServerStream, uid string) {
	if h.factory == nil || h.factory.handler == nil {
		return
	}
	h.factory.handler.AddStream(mountPath, stream, uid)
}

func (h archiveHost) RemoveStream(mountPath string) {
	if h.factory == nil || h.factory.handler == nil {
		return
	}
	h.factory.handler.RemoveStream(mountPath)
}

func (h archiveHost) BuildDescription(ifc *astiav.FormatContext, sc *config.StreamConfig, isTranscode bool) *description.Session {
	return streamio.BuildDescription(ifc, sc, isTranscode)
}

func (h archiveHost) EncodeRTPPackets(data []byte, rtpTs uint32, enc interface{}) ([]*rtp.Packet, error) {
	return rtputil.EncodeRTPPackets(data, rtpTs, enc)
}

func (h archiveHost) IsNetErrorTemporary(err error) bool {
	return rtputil.IsNetErrorTemporary(err)
}

func (h archiveHost) TrimProcessMemory() {
	trimProcessMemory()
}

// StartArchiveStream creates a new RTSP stream from archived segments and returns its URL.
func StartArchiveStream(sc *config.StreamConfig, startTs int64, duration int) (string, error) {
	if GlobalFactory == nil {
		return "", fmt.Errorf("global factory not initialized")
	}
	host := archiveHost{factory: GlobalFactory}
	return streamarchive.StartArchiveStream(host, sc, startTs, duration)
}
