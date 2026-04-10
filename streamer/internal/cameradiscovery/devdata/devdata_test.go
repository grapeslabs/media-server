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
		{input: "Zhejiang Dahua Technology", want: "dahua"},
		{input: "AXIS Communications AB", want: "axis"},
		{input: "UNIVIEW TECHNOLOGIES CO.,LTD", want: "uniview"},
		{input: "Hanwha Vision Co.,Ltd", want: "hanwha"},
		{input: "Reolink Innovation Limited", want: "reolink"},
		{input: "VIVOTEK INC.", want: "vivotek"},
		{input: "Xiongmai Technology", want: "xm"},
		{input: "Milesight Technology", want: "milesight"},
		{input: "TIANDY Technologies", want: "tiandy"},
		{input: "TP-Link Corporation", want: "tp-link"},
	}
	for _, tc := range cases {
		if got := NormalizeVendorName(tc.input); got != tc.want {
			t.Fatalf("NormalizeVendorName(%q)=%q want=%q", tc.input, got, tc.want)
		}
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

func hasCredential(list []CameraCredential, username string, password string) bool {
	for _, cred := range list {
		if cred.Username == username && cred.Password == password {
			return true
		}
	}
	return false
}
