package probe

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testServerHostPort(t *testing.T, rawURL string) (string, int) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("Parse() failed: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("Atoi(port) failed: %v", err)
	}
	return u.Hostname(), port
}

func TestProbeHTTPDetectsVendorFromServerHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "Hikvision-Webs")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	defer srv.Close()

	host, port := testServerHostPort(t, srv.URL)
	res := ProbeHTTP(context.Background(), host, port, time.Second, "")
	if !res.Detected {
		t.Fatalf("expected HTTP detection")
	}
	if res.Vendor != "hikvision" {
		t.Fatalf("vendor=%q want %q", res.Vendor, "hikvision")
	}
}

func TestProbeHTTPDetectsPopularVendorsFromServerHeader(t *testing.T) {
	cases := []struct {
		name   string
		header string
		want   string
	}{
		{name: "Hikvision", header: "Hikvision-Webs", want: "hikvision"},
		{name: "EZVIZ", header: "EZVIZ Camera", want: "hikvision"},
		{name: "HiWatch", header: "HiWatch-Webs", want: "hikvision"},
		{name: "IFlow", header: "i-FLOW", want: "hikvision"},
		{name: "Dahua", header: "DahuaHttpd", want: "dahua"},
		{name: "IMOU", header: "Imou-Web", want: "dahua"},
		{name: "Lechange", header: "LeChange", want: "dahua"},
		{name: "EZIP", header: "EZ-IP", want: "dahua"},
		{name: "Axis", header: "AXIS/2.0", want: "axis"},
		{name: "Uniview", header: "UNV-Server", want: "uniview"},
		{name: "Hanwha", header: "Wisenet NVR", want: "hanwha"},
		{name: "Reolink", header: "Reolink-Webs", want: "reolink"},
		{name: "Vivotek", header: "VIVOTEK", want: "vivotek"},
		{name: "XM", header: "Xiongmai Technology", want: "xm"},
		{name: "Milesight", header: "Milesight", want: "milesight"},
		{name: "Tiandy", header: "Tiandy", want: "tiandy"},
		{name: "Xiaomi", header: "Xiaomi Camera", want: "xiaomi"},
		{name: "Aqara", header: "Aqara Hub", want: "aqara"},
		{name: "Botslab", header: "BOTSLAB", want: "botslab"},
		{name: "Tapo", header: "Tapo Camera", want: "tp-link"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Server", tc.header)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("<html>ok</html>"))
			}))
			defer srv.Close()

			host, port := testServerHostPort(t, srv.URL)
			res := ProbeHTTP(context.Background(), host, port, time.Second, "")
			if !res.Detected {
				t.Fatalf("expected HTTP detection")
			}
			if res.Vendor != tc.want {
				t.Fatalf("vendor=%q want=%q header=%q", res.Vendor, tc.want, tc.header)
			}
		})
	}
}

func TestProbeHTTPDetectsVendorFromKnownPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/doc/page/login.asp":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("login"))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>camera</html>"))
		}
	}))
	defer srv.Close()

	host, port := testServerHostPort(t, srv.URL)
	res := ProbeHTTP(context.Background(), host, port, time.Second, "")
	if !res.Detected {
		t.Fatalf("expected HTTP detection")
	}
	if res.Vendor != "hikvision" {
		t.Fatalf("vendor=%q want %q", res.Vendor, "hikvision")
	}
}

func TestProbeHTTPPathFingerprintSkips404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/doc/page/login.asp":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("not found"))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>camera</html>"))
		}
	}))
	defer srv.Close()

	host, port := testServerHostPort(t, srv.URL)
	res := ProbeHTTP(context.Background(), host, port, time.Second, "")
	if !res.Detected {
		t.Fatalf("expected HTTP detection")
	}
	if res.Vendor == "hikvision" {
		t.Fatalf("unexpected vendor from 404 path probe: %q", res.Vendor)
	}
}

func TestDoHTTPProbeUsesDefaultCredentialsOnUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:admin"))
		if strings.TrimSpace(r.Header.Get("Authorization")) != want {
			w.Header().Set("WWW-Authenticate", `Basic realm="Camera"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("auth required"))
			return
		}
		w.Header().Set("Server", "DahuaHttpd")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	defer srv.Close()

	res, ok := doHTTPProbe(context.Background(), srv.URL, time.Second, "dahua")
	if !ok {
		t.Fatalf("expected probe to succeed")
	}
	if !res.Detected {
		t.Fatalf("expected detection")
	}
	if !res.PasswordReq {
		t.Fatalf("expected PasswordReq=true for auth-protected endpoint")
	}
	if res.Vendor != "dahua" {
		t.Fatalf("vendor=%q want=%q", res.Vendor, "dahua")
	}
}
