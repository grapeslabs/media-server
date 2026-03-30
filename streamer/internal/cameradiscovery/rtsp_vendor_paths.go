package cameradiscovery

import "strings"

func vendorRTSPPathHints(vendor string, model string) []string {
	v := strings.ToLower(strings.TrimSpace(vendor))
	m := strings.ToLower(strings.TrimSpace(model))

	switch {
	case strings.Contains(v, "hikvision") || strings.HasPrefix(m, "ds-"):
		return []string{
			"Streaming/Channels/101",
			"Streaming/Channels/102",
			"ISAPI/Streaming/Channels/101",
			"ISAPI/Streaming/Channels/102",
		}
	case strings.Contains(v, "dahua") || strings.Contains(v, "amcrest"):
		return []string{
			"cam/realmonitor?channel=1&subtype=0",
			"cam/realmonitor?channel=1&subtype=1",
		}
	case strings.Contains(v, "axis"):
		return []string{
			"axis-media/media.amp",
			"axis-media/media.amp?videocodec=h264",
		}
	case strings.Contains(v, "hanwha") || strings.Contains(v, "samsung"):
		return []string{
			"profile1/media.smp",
			"profile2/media.smp",
		}
	case strings.Contains(v, "uniview"):
		return []string{
			"unicast/c1/s0/live",
			"unicast/c1/s1/live",
		}
	case strings.Contains(v, "reolink"):
		return []string{
			"h264Preview_01_main",
			"h264Preview_01_sub",
			"h265Preview_01_main",
			"h265Preview_01_sub",
		}
	case strings.Contains(v, "vivotek"):
		return []string{
			"live.sdp",
			"live_h264.sdp",
		}
	case strings.Contains(v, "bosch"):
		return []string{
			"rtsp_tunnel",
		}
	case strings.Contains(v, "panasonic"):
		return []string{
			"MediaInput/h264",
			"MediaInput/mpeg4",
		}
	default:
		return nil
	}
}

func commonRTSPPathHints() []string {
	return []string{
		"stream1",
		"stream2",
		"live",
		"live.sdp",
		"h264",
		"h265",
		"ch1/main/av_stream",
		"ch1/sub/av_stream",
		"ch01/main/av_stream",
		"ch01/sub/av_stream",
		"cam/realmonitor?channel=1&subtype=0",
		"cam/realmonitor?channel=1&subtype=1",
		"Streaming/Channels/101",
		"Streaming/Channels/102",
	}
}

