package devdata

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestDefaultCredentialsForVendorIncludesVendorAndGeneric(t *testing.T) {
	list := DefaultCredentialsForVendor("hikvision")
	if len(list) == 0 {
		t.Fatalf("expected non-empty credentials list")
	}

	if !hasCredential(list, "admin", "12345") {
		t.Fatalf("expected hikvision vendor credential admin/12345")
	}
	if !hasCredential(list, "admin", "admin") {
		t.Fatalf("expected generic credential admin/admin")
	}
}

func TestParseDigestChallenge(t *testing.T) {
	header := `Digest realm="IP Camera", nonce="abc123", qop="auth", opaque="xyz", algorithm=MD5`
	ch, ok := ParseDigestChallenge(header)
	if !ok {
		t.Fatalf("expected digest challenge to parse")
	}
	if ch.Realm != "IP Camera" || ch.Nonce != "abc123" || ch.Qop != "auth" {
		t.Fatalf("unexpected parsed challenge: %#v", ch)
	}
}

func TestBuildDigestAuthHeader(t *testing.T) {
	ch := DigestChallenge{
		Realm:     "IP Camera",
		Nonce:     "abc123",
		Qop:       "auth",
		Algorithm: "MD5",
	}
	auth := BuildDigestAuthHeader("GET", "/snapshot.jpg", CameraCredential{
		Username: "admin",
		Password: "admin",
	}, ch)
	if !strings.Contains(auth, `Digest username="admin"`) {
		t.Fatalf("unexpected digest auth header: %q", auth)
	}
	if !strings.Contains(auth, `uri="/snapshot.jpg"`) {
		t.Fatalf("expected uri in digest auth header: %q", auth)
	}
	if !strings.Contains(auth, `response="`) {
		t.Fatalf("expected response in digest auth header: %q", auth)
	}
}

func TestParseOUIPrefix(t *testing.T) {
	cases := map[string]string{
		"00-1B-2A": "001B2A",
		"00:1b:2a": "001B2A",
		"001B2A":   "001B2A",
		"bad":      "",
		"":         "",
	}
	for in, want := range cases {
		if got := parseOUIPrefix(in); got != want {
			t.Fatalf("parseOUIPrefix(%q)=%q want=%q", in, got, want)
		}
	}
}

func TestParseOUIFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "oui.txt")
	content := "" +
		"00-1B-2A   (hex)   Hikvision Digital Technology\n" +
		"3C2C30     (base 16)   DAHUA TECHNOLOGY\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() failed: %v", err)
	}

	out := make(map[string]string)
	parseOUIFile(path, out)

	if out["001B2A"] != "hikvision digital technology" {
		t.Fatalf("unexpected vendor for 001B2A: %q", out["001B2A"])
	}
	if out["3C2C30"] != "dahua technology" {
		t.Fatalf("unexpected vendor for 3C2C30: %q", out["3C2C30"])
	}
}

func TestNormalizeVendorNamePopularVendors(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{input: "Hikvision Digital Technology Co.,Ltd.", want: "hikvision"},
		{input: "EZVIZ Inc.", want: "hikvision"},
		{input: "HiWatch by Hikvision", want: "hikvision"},
		{input: "i-FLOW Security", want: "hikvision"},
		{input: "Zhejiang Dahua Technology", want: "dahua"},
		{input: "IMOU Technology", want: "dahua"},
		{input: "EZ-IP Camera", want: "dahua"},
		{input: "AXIS Communications AB", want: "axis"},
		{input: "UNIVIEW TECHNOLOGIES CO.,LTD", want: "uniview"},
		{input: "Hanwha Vision Co.,Ltd", want: "hanwha"},
		{input: "Reolink Innovation Limited", want: "reolink"},
		{input: "VIVOTEK INC.", want: "vivotek"},
		{input: "Xiongmai Technology", want: "xm"},
		{input: "Milesight Technology", want: "milesight"},
		{input: "TIANDY Technologies", want: "tiandy"},
		{input: "Xiaomi Communications Co., Ltd.", want: "xiaomi"},
		{input: "Lumi United Technology Co.,Ltd.", want: "aqara"},
		{input: "BOTSLAB INC.", want: "botslab"},
		{input: "Tapo by TP-Link", want: "tp-link"},
		{input: "TP-Link Corporation", want: "tp-link"},
	}
	for _, tc := range cases {
		if got := NormalizeVendorName(tc.input); got != tc.want {
			t.Fatalf("NormalizeVendorName(%q)=%q want=%q", tc.input, got, tc.want)
		}
	}
}

func TestVendorFromMACTiandyPrefix(t *testing.T) {
	got := VendorFromMAC("e4:e6:6c:32:b6:ca")
	if got != "tiandy" {
		t.Fatalf("VendorFromMAC()=%q want=%q", got, "tiandy")
	}
}

func TestVendorFromMACPrefersCameraOverrides(t *testing.T) {
	ouiFileOnce = sync.Once{}
	ouiFromFile = map[string]string{
		"001B2A": "cisco systems, inc",
	}

	got := VendorFromMAC("00:1B:2A:AA:BB:CC")
	if got != "hikvision" {
		t.Fatalf("VendorFromMAC override failed: got=%q want=%q", got, "hikvision")
	}
}

func TestNormalizeModelHintDecodesEncodedValue(t *testing.T) {
	in := "tc-c35ms%20spec%3Ai3%2Fa%2FE%2FY%2FM%2F2.8-12mm%2Fv4.0"
	got := NormalizeModelHint(in)
	want := "tc-c35ms spec:i3/a/e/y/m/2.8-12mm/v4.0"
	if got != want {
		t.Fatalf("NormalizeModelHint(%q)=%q want=%q", in, got, want)
	}
}

func TestVendorFromModelByStrongSignatures(t *testing.T) {
	cases := []struct {
		model string
		want  string
	}{
		{model: "tc-c34hs%20spec%3ai3%2fe%2fy%2fc%2fsd%2f2.8mm%2fv4.2", want: "tiandy"},
		{model: "ds-2cd2043g2", want: "hikvision"},
		{model: "HiWatch DS-I252W", want: "hikvision"},
		{model: "i-flow ds-2cd2t47", want: "hikvision"},
		{model: "ipc-hfw2231", want: "dahua"},
		{model: "EZ-IP IPC-B1B20P", want: "dahua"},
		{model: "RLC-810A", want: "reolink"},
		{model: "MJSXJ10CM", want: "xiaomi"},
		{model: "Aqara Camera Hub G2H", want: "aqara"},
		{model: "BOTSLAB C211", want: "botslab"},
	}
	for _, tc := range cases {
		if got := VendorFromModel(tc.model); got != tc.want {
			t.Fatalf("VendorFromModel(%q)=%q want=%q", tc.model, got, tc.want)
		}
	}
}

func hasCredential(list []CameraCredential, username string, password string) bool {
	for _, cred := range list {
		if cred.Username == username && cred.Password == password {
			return true
		}
	}
	return false
}
