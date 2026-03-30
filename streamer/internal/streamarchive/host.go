package streamarchive

import (
	"videostream/internal/config"

	"github.com/asticode/go-astiav"
	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/pion/rtp"
)

type Host interface {
	RTSPServer() *gortsplib.Server
	AddStream(mountPath string, stream *gortsplib.ServerStream, uid string)
	RemoveStream(mountPath string)
	BuildDescription(ifc *astiav.FormatContext, sc *config.StreamConfig, isTranscode bool) *description.Session
	EncodeRTPPackets(data []byte, rtpTs uint32, enc interface{}) ([]*rtp.Packet, error)
	IsNetErrorTemporary(err error) bool
	TrimProcessMemory()
}
