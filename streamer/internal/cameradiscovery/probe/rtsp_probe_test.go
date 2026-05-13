package probe

import "testing"

func TestInferVendorModelFromRTSP(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		vendor  string
		model   string
	}{
		{
			name: "HikvisionRealm",
			headers: map[string]string{
				"www-authenticate": `Digest realm="DS-2CD2143G0-I", nonce="abc"`,
				"server":           "Hikvision RTSP Server",
			},
			vendor: "hikvision",
			model:  "ds-2cd2143g0-i",
		},
		{
			name: "DahuaServer",
			headers: map[string]string{
				"server": "DahuaRtspServer",
			},
			vendor: "dahua",
			model:  "",
		},
		{
			name: "ImouServer",
			headers: map[string]string{
				"server": "Imou RTSP",
			},
			vendor: "dahua",
			model:  "",
		},
		{
			name: "EZVIZServer",
			headers: map[string]string{
				"server": "EZVIZ RTSP",
			},
			vendor: "hikvision",
			model:  "",
		},
		{
			name: "UniviewServer",
			headers: map[string]string{
				"server": "UNV RTSP",
			},
			vendor: "uniview",
			model:  "",
		},
		{
			name: "HiWatchServer",
			headers: map[string]string{
				"server": "HiWatch RTSP",
			},
			vendor: "hikvision",
			model:  "",
		},
		{
			name: "IFlowServer",
			headers: map[string]string{
				"server": "i-FLOW RTSP",
			},
			vendor: "hikvision",
			model:  "",
		},
		{
			name: "EZIPServer",
			headers: map[string]string{
				"server": "EZ-IP RTSP",
			},
			vendor: "dahua",
			model:  "",
		},
		{
			name: "XiaomiServer",
			headers: map[string]string{
				"server": "Xiaomi RTSP",
			},
			vendor: "xiaomi",
			model:  "",
		},
		{
			name: "AqaraServer",
			headers: map[string]string{
				"server": "Aqara RTSP",
			},
			vendor: "aqara",
			model:  "",
		},
		{
			name: "BotslabServer",
			headers: map[string]string{
				"server": "BOTSLAB RTSP",
			},
			vendor: "botslab",
			model:  "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotVendor, gotModel := inferVendorModelFromRTSP(tc.headers)
			if gotVendor != tc.vendor {
				t.Fatalf("vendor=%q want=%q", gotVendor, tc.vendor)
			}
			if gotModel != tc.model {
				t.Fatalf("model=%q want=%q", gotModel, tc.model)
			}
		})
	}
}
