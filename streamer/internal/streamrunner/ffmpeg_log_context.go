package streamrunner

import (
	"fmt"
	"strings"
	"sync"

	"github.com/asticode/go-astiav"
)

var (
	ffmpegCtxMu           sync.RWMutex
	ffmpegCodecCtxLabels  = map[*astiav.CodecContext]string{}
	ffmpegFormatCtxLabels = map[*astiav.FormatContext]string{}
	ffmpegFormatCtxRunner = map[*astiav.FormatContext]*StreamRunner{}
	ffmpegClassLabels     = map[string]string{}
)

func mediaTypeLabel(mt astiav.MediaType) string {
	switch mt {
	case astiav.MediaTypeVideo:
		return "video"
	case astiav.MediaTypeAudio:
		return "audio"
	default:
		return "other"
	}
}

func registerFFmpegCodecContext(cc *astiav.CodecContext, streamUID string, streamIdx int, mediaType astiav.MediaType, role string) {
	if cc == nil {
		return
	}
	streamUID = strings.TrimSpace(streamUID)
	role = strings.TrimSpace(role)
	if streamUID == "" {
		streamUID = "unknown"
	}
	if role == "" {
		role = "codec"
	}
	label := fmt.Sprintf("uid:%s idx:%d media:%s role:%s", streamUID, streamIdx, mediaTypeLabel(mediaType), role)

	ffmpegCtxMu.Lock()
	ffmpegCodecCtxLabels[cc] = label
	if key := ffmpegClasserKey(cc); key != "" {
		ffmpegClassLabels[key] = label
	}
	ffmpegCtxMu.Unlock()
}

func registerFFmpegFormatContext(fc *astiav.FormatContext, streamUID string) {
	if fc == nil {
		return
	}
	streamUID = strings.TrimSpace(streamUID)
	if streamUID == "" {
		streamUID = "unknown"
	}
	label := fmt.Sprintf("uid:%s", streamUID)

	ffmpegCtxMu.Lock()
	ffmpegFormatCtxLabels[fc] = label
	if key := ffmpegClasserKey(fc); key != "" {
		ffmpegClassLabels[key] = label
	}
	ffmpegCtxMu.Unlock()
}

func registerFFmpegFormatContextRunner(fc *astiav.FormatContext, r *StreamRunner) {
	if fc == nil || r == nil {
		return
	}
	ffmpegCtxMu.Lock()
	ffmpegFormatCtxRunner[fc] = r
	ffmpegCtxMu.Unlock()
}

func unregisterFFmpegCodecContext(cc *astiav.CodecContext) {
	if cc == nil {
		return
	}
	ffmpegCtxMu.Lock()
	delete(ffmpegCodecCtxLabels, cc)
	if key := ffmpegClasserKey(cc); key != "" {
		delete(ffmpegClassLabels, key)
	}
	ffmpegCtxMu.Unlock()
}

func unregisterFFmpegFormatContext(fc *astiav.FormatContext) {
	if fc == nil {
		return
	}
	ffmpegCtxMu.Lock()
	delete(ffmpegFormatCtxLabels, fc)
	if key := ffmpegClasserKey(fc); key != "" {
		delete(ffmpegClassLabels, key)
	}
	ffmpegCtxMu.Unlock()
}

func unregisterFFmpegFormatContextRunner(fc *astiav.FormatContext) {
	if fc == nil {
		return
	}
	ffmpegCtxMu.Lock()
	delete(ffmpegFormatCtxRunner, fc)
	ffmpegCtxMu.Unlock()
}

func closeFFmpegInput(ifc *astiav.FormatContext) {
	if ifc == nil {
		return
	}
	unregisterFFmpegFormatContextRunner(ifc)
	unregisterFFmpegFormatContext(ifc)
	ifc.CloseInput()
	ifc.Free()
}

func ffmpegRunnerForClasser(c astiav.Classer) *StreamRunner {
	if c == nil {
		return nil
	}
	if fc, ok := c.(*astiav.FormatContext); ok {
		ffmpegCtxMu.RLock()
		r := ffmpegFormatCtxRunner[fc]
		ffmpegCtxMu.RUnlock()
		return r
	}
	return nil
}

func ffmpegClasserKey(c astiav.Classer) string {
	if c == nil {
		return ""
	}
	return ffmpegClassKey(c.Class())
}

func ffmpegClassKey(cl *astiav.Class) string {
	if cl == nil {
		return ""
	}
	return cl.String()
}

func ffmpegSourceLabel(c astiav.Classer) string {
	if c == nil {
		return ""
	}

	if fc, ok := c.(*astiav.FormatContext); ok {
		ffmpegCtxMu.RLock()
		label := ffmpegFormatCtxLabels[fc]
		ffmpegCtxMu.RUnlock()
		if label != "" {
			return label
		}
	}

	if cc, ok := c.(*astiav.CodecContext); ok {
		ffmpegCtxMu.RLock()
		label := ffmpegCodecCtxLabels[cc]
		ffmpegCtxMu.RUnlock()
		if label != "" {
			return label
		}
	}

	cl := c.Class()
	if cl == nil {
		return ""
	}

	ffmpegCtxMu.RLock()
	for parent, depth := cl, 0; parent != nil && depth < 6; parent, depth = parent.Parent(), depth+1 {
		if label := ffmpegClassLabels[ffmpegClassKey(parent)]; label != "" {
			ffmpegCtxMu.RUnlock()
			leaf := classLabel(cl)
			if leaf != "" && !strings.Contains(label, leaf) {
				return label + " " + leaf
			}
			return label
		}
	}
	ffmpegCtxMu.RUnlock()

	return classLabel(cl)
}

func classLabel(cl *astiav.Class) string {
	if cl == nil {
		return ""
	}
	item := strings.TrimSpace(cl.ItemName())
	name := strings.TrimSpace(cl.Name())
	switch {
	case item != "" && name != "" && item != name:
		return item + "/" + name
	case item != "":
		return item
	case name != "":
		return name
	default:
		return ""
	}
}

func cleanupFFmpegRuntimeForUID(streamUID string, runner *StreamRunner) {
	uid := strings.TrimSpace(streamUID)
	if uid == "" {
		return
	}
	prefix := "uid:" + uid

	ffmpegCtxMu.Lock()
	for fc, label := range ffmpegFormatCtxLabels {
		if strings.HasPrefix(label, prefix) {
			delete(ffmpegFormatCtxLabels, fc)
			delete(ffmpegFormatCtxRunner, fc)
		}
	}
	if runner != nil {
		for fc, current := range ffmpegFormatCtxRunner {
			if current == runner {
				delete(ffmpegFormatCtxRunner, fc)
			}
		}
	}
	for cc, label := range ffmpegCodecCtxLabels {
		if strings.HasPrefix(label, prefix) {
			delete(ffmpegCodecCtxLabels, cc)
			if key := ffmpegClasserKey(cc); key != "" {
				delete(ffmpegClassLabels, key)
			}
		}
	}
	for key, label := range ffmpegClassLabels {
		if strings.HasPrefix(label, prefix) {
			delete(ffmpegClassLabels, key)
		}
	}
	ffmpegCtxMu.Unlock()

	clearFFmpegThrottleByUID(uid)
	clearFFmpegBadCseqByUID(uid)
}
