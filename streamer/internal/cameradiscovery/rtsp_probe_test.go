package cameradiscovery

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
			name: "UniviewServer",
			headers: map[string]string{
				"server": "UNV RTSP",
			},
			vendor: "uniview",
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
