package streamrunner

import (
	"videostream/internal/logging"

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
			InputStream:     is,
			CachedMediaType: mt,
			CachedCodecID:   is.CodecParameters().CodecID(),
			CachedTimeBase:  is.TimeBase(),
			SeenKeyFrame:    false,
			LastPts:         -1,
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
		r.Streams[idx] = ss
		r.StreamsMu.Unlock()

		logging.Warnf("discovered new input stream idx:%d media:%v codec:%v uid:%s",
			idx, ss.CachedMediaType, ss.CachedCodecID, r.SC.StreamUID)
		return ss
	}
	return nil
}
