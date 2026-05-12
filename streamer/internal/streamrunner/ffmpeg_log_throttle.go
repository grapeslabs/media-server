package streamrunner

import (
	"strings"
	"sync"
	"time"
)

var (
	ffmpegLogMu   sync.Mutex
	ffmpegLogLast = map[string]time.Time{}
)

func clearFFmpegThrottleByUID(streamUID string) {
	uid := strings.TrimSpace(streamUID)
	if uid == "" {
		return
	}
	prefix := uid + "|"
	ffmpegLogMu.Lock()
	for key := range ffmpegLogLast {
		if strings.HasPrefix(key, prefix) {
			delete(ffmpegLogLast, key)
		}
	}
	ffmpegLogMu.Unlock()
}

func shouldLogFFmpegMessage(streamUID string, sourceLabel string, msg string) bool {
	return ffmpegLogDecision(streamUID, sourceLabel, msg)
}

func ffmpegLogDecision(streamUID string, sourceLabel string, msg string) bool {
	m := strings.TrimSpace(msg)
	if m == "" {
		return false
	}
	ml := strings.ToLower(m)
	key := ""
	if strings.Contains(ml, "could not find ref with poc") {
		key = "hevc_ref_poc_missing"
	} else if strings.Contains(ml, "error constructing the frame rps") {
		key = "hevc_rps_construct_error"
	} else if strings.Contains(ml, "non-existing pps") {
		key = "h264_pps_missing"
	} else if strings.Contains(ml, "sps_id") {
		key = "h264_sps_missing"
	} else if strings.Contains(ml, "no frame!") {
		key = "no_frame"
	} else if strings.Contains(ml, "illegal reordering_of_pic_nums_idc") {
		key = "h264_illegal_reordering_pic_nums"
	} else if strings.Contains(ml, "reference count") && strings.Contains(ml, "overflow") {
		key = "h264_reference_count_overflow"
	} else if strings.Contains(ml, "connection timed out") {
		key = "transport_connection_timed_out"
	} else if strings.Contains(ml, "connection refused") {
		key = "transport_connection_refused"
	}
	if key != "" {
		scopeKey := strings.TrimSpace(streamUID)
		if scopeKey == "" {
			scopeKey = "unknown"
		}
		if src := strings.TrimSpace(sourceLabel); src != "" {
			scopeKey += "|" + src
		}
		throttleKey := scopeKey + "|" + key

		ffmpegLogMu.Lock()
		defer ffmpegLogMu.Unlock()
		now := time.Now()
		last := ffmpegLogLast[throttleKey]
		limit := 5 * time.Second
		if strings.HasPrefix(key, "h264") || key == "no_frame" {
			limit = time.Minute
		} else if strings.HasPrefix(key, "transport_") {
			limit = 5 * time.Minute
		}
		if !last.IsZero() && now.Sub(last) < limit {
			return false
		}
		ffmpegLogLast[throttleKey] = now
		if len(ffmpegLogLast) > 4096 {
			cutoff := now.Add(-15 * time.Minute)
			for k, ts := range ffmpegLogLast {
				if ts.Before(cutoff) {
					delete(ffmpegLogLast, k)
				}
			}
		}
		return true
	}
	return true
}
