package streamrunner

import (
	"fmt"

	"github.com/asticode/go-astiav"
)

// initBSF initializes the bitstream filter context for a stream.
func initBSF(ss *StreamState) error {
	if ss.InputStream.CodecParameters().MediaType() != astiav.MediaTypeVideo {
		return nil
	}

	var filterName string
	switch ss.InputStream.CodecParameters().CodecID() {
	case astiav.CodecIDH264:
		filterName = "h264_mp4toannexb"
	case astiav.CodecIDHevc:
		filterName = "hevc_mp4toannexb"
	default:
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
