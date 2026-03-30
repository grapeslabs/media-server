package cameradiscovery

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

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
		if got := normalizeVendorName(tc.input); got != tc.want {
			t.Fatalf("normalizeVendorName(%q)=%q want=%q", tc.input, got, tc.want)
		}
	}
}

func TestVendorFromMACPrefersCameraOverrides(t *testing.T) {
	ouiFileOnce = sync.Once{}
	ouiFromFile = map[string]string{
		"001B2A": "cisco systems, inc",
	}

	got := vendorFromMAC("00:1B:2A:AA:BB:CC")
	if got != "hikvision" {
		t.Fatalf("vendorFromMAC override failed: got=%q want=%q", got, "hikvision")
	}
}
