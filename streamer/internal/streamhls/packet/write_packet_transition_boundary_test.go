package packet

import (
	"testing"
	"time"
	"videostream/internal/hlswriter"

	"github.com/asticode/go-astiav"
)

func TestIsVideoBoundaryStartPacketRequiresCodecConfigForH264(t *testing.T) {
	s := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDH264,
		NALULengthSize:  4,
	}

	keyNoParam := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	defer func() {
		keyNoParam.Unref()
		keyNoParam.Free()
	}()
	if isVideoBoundaryStartPacket(keyNoParam, s) {
		t.Fatalf("h264 key packet without in-band/cached param sets must not be boundary start")
	}

	s.LastVideoParamSetPrefix = []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
	}
	s.LastVideoParamSetCodecID = astiav.CodecIDH264
	if !isVideoBoundaryStartPacket(keyNoParam, s) {
		t.Fatalf("h264 key packet with usable cached param sets must be boundary start")
	}

	keyWithParam := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	defer func() {
		keyWithParam.Unref()
		keyWithParam.Free()
	}()
	if !isVideoBoundaryStartPacket(keyWithParam, s) {
		t.Fatalf("h264 key packet with in-band SPS/PPS must be boundary start")
	}
}

func TestDropLeadingPendingVideoUntilBoundaryPrefersCleanBoundary(t *testing.T) {
	s := &StreamState{
		CachedMediaType: astiav.MediaTypeVideo,
		CachedCodecID:   astiav.CodecIDH264,
		NALULengthSize:  4,
	}
	segState := &hlswriter.SegmentState{
		PendingVideoAt: map[int][]time.Time{
			0: []time.Time{time.Unix(1, 0), time.Unix(2, 0), time.Unix(3, 0)},
		},
	}

	nonKey := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x41, 0x9A, 0x22,
	})
	keyNoParam := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	keyWithParam := newPacketWithPayload(t, []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x1F,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,
	})
	list := []*astiav.Packet{nonKey, keyNoParam, keyWithParam}

	kept := dropLeadingPendingVideoUntilBoundary(segState, 0, s, list)
	if len(kept) != 1 {
		t.Fatalf("expected only clean boundary packet to remain, got %d packets", len(kept))
	}
	if kept[0] != keyWithParam {
		t.Fatalf("expected to keep first key packet with codec config")
	}
	if got := len(segState.PendingVideoAt[0]); got != 1 {
		t.Fatalf("pending video timestamps must be trimmed together with packets, got %d", got)
	}

	for _, pkt := range kept {
		if pkt != nil {
			pkt.Unref()
			pkt.Free()
		}
	}
}
