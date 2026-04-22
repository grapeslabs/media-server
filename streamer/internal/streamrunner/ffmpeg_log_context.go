package streamrunner

import (
	"fmt"
	"strings"
	"sync"

	"github.com/asticode/go-astiav"
)

var (
	ffmpegCtxMu            sync.RWMutex
	ffmpegCodecCtxLabels   = map[*astiav.CodecContext]string{}
	ffmpegFormatCtxLabels  = map[*astiav.FormatContext]string{}
	ffmpegFormatCtxRunner  = map[*astiav.FormatContext]*StreamRunner{}
	ffmpegClassKeyToLabels = map[string]string{}
	ffmpegCodecNameByCtx   = map[*astiav.CodecContext]string{}
	ffmpegCodecNameLabels  = map[string]map[string]int{}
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
	if key := classerKey(cc); key != "" {
		ffmpegClassKeyToLabels[key] = label
	}
	if codecName := codecNameFromCodecID(cc.CodecID()); codecName != "" {
		ffmpegCodecNameByCtx[cc] = codecName
		if ffmpegCodecNameLabels[codecName] == nil {
			ffmpegCodecNameLabels[codecName] = map[string]int{}
		}
		ffmpegCodecNameLabels[codecName][label]++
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
	label := ffmpegCodecCtxLabels[cc]
	delete(ffmpegCodecCtxLabels, cc)
	if key := classerKey(cc); key != "" {
		delete(ffmpegClassKeyToLabels, key)
	}
	if codecName := ffmpegCodecNameByCtx[cc]; codecName != "" {
		delete(ffmpegCodecNameByCtx, cc)
		if labels := ffmpegCodecNameLabels[codecName]; labels != nil {
			if cnt, ok := labels[label]; ok {
				if cnt <= 1 {
					delete(labels, label)
				} else {
					labels[label] = cnt - 1
				}
			}
			if len(labels) == 0 {
				delete(ffmpegCodecNameLabels, codecName)
			}
		}
	}
	ffmpegCtxMu.Unlock()
}

func unregisterFFmpegFormatContext(fc *astiav.FormatContext) {
	if fc == nil {
		return
	}
	ffmpegCtxMu.Lock()
	delete(ffmpegFormatCtxLabels, fc)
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
	if key := classerKey(c); key != "" {
		ffmpegCtxMu.RLock()
		label := ffmpegClassKeyToLabels[key]
		ffmpegCtxMu.RUnlock()
		if label != "" {
			return label
		}
	}

	cl := c.Class()
	if cl == nil {
		return ""
	}

	item := strings.TrimSpace(cl.ItemName())
	name := strings.TrimSpace(cl.Name())
	if item != "" {
		if label := uniqueLabelForCodecName(strings.ToLower(item)); label != "" {
			return label
		}
	}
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

func uniqueLabelForCodecName(codecName string) string {
	if codecName == "" {
		return ""
	}
	ffmpegCtxMu.RLock()
	defer ffmpegCtxMu.RUnlock()
	labels := ffmpegCodecNameLabels[codecName]
	if len(labels) != 1 {
		return ""
	}
	for label := range labels {
		return label
	}
	return ""
}

func classerKey(c astiav.Classer) string {
	if c == nil {
		return ""
	}
	cl := c.Class()
	if cl == nil {
		return ""
	}
	return strings.TrimSpace(cl.String())
}

func codecNameFromCodecID(codecID astiav.CodecID) string {
	switch codecID {
	case astiav.CodecIDH264:
		return "h264"
	case astiav.CodecIDHevc:
		return "hevc"
	case astiav.CodecIDAac:
		return "aac"
	case astiav.CodecIDMp2:
		return "mp2"
	case astiav.CodecIDMp3:
		return "mp3"
	case astiav.CodecIDAc3:
		return "ac3"
	case astiav.CodecIDEac3:
		return "eac3"
	case astiav.CodecIDOpus:
		return "opus"
	case astiav.CodecIDPcmAlaw:
		return "pcm_alaw"
	case astiav.CodecIDPcmMulaw:
		return "pcm_mulaw"
	case astiav.CodecIDMpeg2Video:
		return "mpeg2video"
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
			delete(ffmpegCodecNameByCtx, cc)
			if key := classerKey(cc); key != "" {
				delete(ffmpegClassKeyToLabels, key)
			}
		}
	}
	for classKey, label := range ffmpegClassKeyToLabels {
		if strings.HasPrefix(label, prefix) {
			delete(ffmpegClassKeyToLabels, classKey)
		}
	}
	for codecName, labels := range ffmpegCodecNameLabels {
		for label := range labels {
			if strings.HasPrefix(label, prefix) {
				delete(labels, label)
			}
		}
		if len(labels) == 0 {
			delete(ffmpegCodecNameLabels, codecName)
		}
	}
	ffmpegCtxMu.Unlock()

	clearFFmpegThrottleByUID(uid)
	clearFFmpegBadCseqByUID(uid)
}
