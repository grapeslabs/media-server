package streamrunner

import (
	"fmt"
	"videostream/internal/utils"

	"github.com/asticode/go-astiav"
)

func shouldUseMP4ToAnnexB(codecID astiav.CodecID, naluLengthSize int) bool {
	switch codecID {
	case astiav.CodecIDH264, astiav.CodecIDHevc:
		return naluLengthSize >= 1 && naluLengthSize <= 4
	default:
		return false
	}
}

// initBSF initializes the bitstream filter context for a stream.
func initBSF(ss *StreamState) error {
	cp := ss.InputStream.CodecParameters()
	if cp.MediaType() != astiav.MediaTypeVideo {
		return nil
	}

	var filterName string
	switch cp.CodecID() {
	case astiav.CodecIDH264:
		filterName = "h264_mp4toannexb"
	case astiav.CodecIDHevc:
		filterName = "hevc_mp4toannexb"
	default:
		return nil
	}
	if ss.NALULengthSize == 0 {
		extra := cp.ExtraData()
		switch cp.CodecID() {
		case astiav.CodecIDH264:
			ss.NALULengthSize = utils.H264LengthSize(extra)
		case astiav.CodecIDHevc:
			ss.NALULengthSize = utils.H265LengthSize(extra)
		}
	}
	if !shouldUseMP4ToAnnexB(cp.CodecID(), ss.NALULengthSize) {
		return nil
	}

	bsf := astiav.FindBitStreamFilterByName(filterName)
	if bsf == nil {
		return fmt.Errorf("bsf %s not found", filterName)
	}

	var err error
	ss.BSFCtx, err = astiav.AllocBitStreamFilterContext(bsf)
	if err != nil {
		return err
	}

	if err := ss.InputStream.CodecParameters().Copy(ss.BSFCtx.InputCodecParameters()); err != nil {
		ss.BSFCtx.Free()
		return err
	}

	ss.BSFCtx.SetInputTimeBase(ss.InputStream.TimeBase())
	if err := ss.BSFCtx.Initialize(); err != nil {
		ss.BSFCtx.Free()
		return err
	}

	ss.BSFPkt = astiav.AllocPacket()
	return nil
}
