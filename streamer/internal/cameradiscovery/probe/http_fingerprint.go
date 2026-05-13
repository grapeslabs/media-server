package probe

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"videostream/internal/cameradiscovery/devdata"
	"videostream/internal/cameradiscovery/netutil"
)

type HTTPProbeResult struct {
	Detected      bool
	Protocol      string
	PasswordReq   bool
	Vendor        string
	Model         string
	URL           string
	RTSPHints     []string
	DetectedProto []string
}

var (
	titleRe   = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	rtspURLRe = regexp.MustCompile(`(?i)rtsp://[^\s"'<>]+`)

	vendorPatterns = []fingerprintPattern{
		{Needle: "hikvision-webs", Vendor: "hikvision"},
		{Needle: "hikvision", Vendor: "hikvision"},
		{Needle: "haikang", Vendor: "hikvision"},
		{Needle: "hiwatch", Vendor: "hikvision"},
		{Needle: "iflow", Vendor: "hikvision"},
		{Needle: "i-flow", Vendor: "hikvision"},
		{Needle: "ezviz", Vendor: "hikvision"},
		{Needle: "dahua", Vendor: "dahua"},
		{Needle: "dhip", Vendor: "dahua"},
		{Needle: "ez-ip", Vendor: "dahua"},
		{Needle: "imou", Vendor: "dahua"},
		{Needle: "lechange", Vendor: "dahua"},
		{Needle: "amcrest", Vendor: "dahua"},
		{Needle: "gsoap/2.", Vendor: "onvif"},
		{Needle: "axis", Vendor: "axis"},
		{Needle: "uniview", Vendor: "uniview"},
		{Needle: "unv", Vendor: "uniview"},
		{Needle: "hanwha", Vendor: "hanwha"},
		{Needle: "wisenet", Vendor: "hanwha"},
		{Needle: "reolink", Vendor: "reolink"},
		{Needle: "vivotek", Vendor: "vivotek"},
		{Needle: "xmeye", Vendor: "xm"},
		{Needle: "xiongmai", Vendor: "xm"},
		{Needle: "hichip", Vendor: "xm"},
		{Needle: "tiandy", Vendor: "tiandy"},
		{Needle: "milesight", Vendor: "milesight"},
		{Needle: "xiaomi", Vendor: "xiaomi"},
		{Needle: "mijia", Vendor: "xiaomi"},
		{Needle: "chuangmi", Vendor: "xiaomi"},
		{Needle: "imilab", Vendor: "xiaomi"},
		{Needle: "imi lab", Vendor: "xiaomi"},
		{Needle: "aqara", Vendor: "aqara"},
		{Needle: "lumi united", Vendor: "aqara"},
		{Needle: "botslab", Vendor: "botslab"},
		{Needle: "bosch", Vendor: "bosch"},
		{Needle: "panasonic", Vendor: "panasonic"},
		{Needle: "sony network camera", Vendor: "sony"},
		{Needle: "avigilon", Vendor: "avigilon"},
		{Needle: "ubiquiti", Vendor: "ubiquiti"},
		{Needle: "tp-link", Vendor: "tp-link"},
		{Needle: "tplink", Vendor: "tp-link"},
		{Needle: "tapo", Vendor: "tp-link"},
	}

	pathFingerprintPatterns = []pathFingerprintPattern{
		{Path: "/doc/page/login.asp", Vendor: "hikvision"},
		{Path: "/UI/login.php", Vendor: "xm"},
		{Path: "/RPC2_Login", Vendor: "dahua"},
		{Path: "/rpc2_login", Vendor: "dahua"},
	}
)

type fingerprintPattern struct {
	Needle string
	Vendor string
}

type pathFingerprintPattern struct {
	Path   string
	Vendor string
}

func ProbeHTTP(ctx context.Context, ip string, port int, timeout time.Duration, vendorHint string) HTTPProbeResult {
	if port <= 0 {
		return HTTPProbeResult{}
	}
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	schemes := []string{"http"}
	if port == 443 {
		schemes = []string{"https", "http"}
	}

	for _, scheme := range schemes {
		select {
		case <-ctx.Done():
			return HTTPProbeResult{}
		default:
		}
		rawURL := scheme + "://" + netutil.FormatAddr(ip, port) + "/"
		res, ok := doHTTPProbe(ctx, rawURL, timeout, vendorHint)
		if !ok {
			continue
		}
		res.URL = rawURL
		return res
	}
	return HTTPProbeResult{}
}

func doHTTPProbe(ctx context.Context, rawURL string, timeout time.Duration, vendorHint string) (HTTPProbeResult, bool) {
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return HTTPProbeResult{}, false
	}
	req.Header.Set("User-Agent", "MediaServerCameraScan/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return HTTPProbeResult{}, false
	}
	defer resp.Body.Close()

	buf, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	body := strings.ToLower(string(buf))
	bodyRaw := string(buf)
	serverHeader := strings.ToLower(strings.TrimSpace(resp.Header.Get("Server")))
	authHeader := strings.ToLower(strings.TrimSpace(resp.Header.Get("WWW-Authenticate")))
	title := strings.ToLower(strings.TrimSpace(extractTitle(string(buf))))

	vendor, model := inferVendorModelFromHTTP(body, serverHeader, authHeader, title)
	if vendor == "" && strings.TrimSpace(vendorHint) != "" {
		vendor = strings.ToLower(strings.TrimSpace(vendorHint))
	}
	pathVendor := probeHTTPFingerprintPaths(ctx, client, rawURL)
	if vendor == "" && pathVendor != "" {
		vendor = pathVendor
	}
	rtspHints := extractRTSPHintsFromHTTP(bodyRaw)
	passwordReq := resp.StatusCode == http.StatusUnauthorized || strings.Contains(authHeader, "basic") || strings.Contains(authHeader, "digest")
	if passwordReq {
		authVendor, authModel, authHints, ok := tryHTTPDefaultCredentials(ctx, client, req, rawURL, timeout, vendor, authHeader)
		if ok {
			if vendor == "" {
				vendor = authVendor
			}
			if model == "" {
				model = authModel
			}
			if len(authHints) > 0 {
				rtspHints = append(rtspHints, authHints...)
			}
		}
	}
	proto := "HTTP"
	if strings.HasPrefix(strings.ToLower(rawURL), "https://") {
		proto = "HTTPS"
	}
	return HTTPProbeResult{
		Detected:      true,
		Protocol:      proto,
		PasswordReq:   passwordReq,
		Vendor:        vendor,
		Model:         model,
		RTSPHints:     rtspHints,
		DetectedProto: []string{proto},
	}, true
}

func tryHTTPDefaultCredentials(
	ctx context.Context,
	client *http.Client,
	baseReq *http.Request,
	rawURL string,
	timeout time.Duration,
	vendor string,
	authHeader string,
) (authVendor string, authModel string, rtspHints []string, ok bool) {
	if client == nil || baseReq == nil {
		return "", "", nil, false
	}
	vendor = strings.ToLower(strings.TrimSpace(vendor))
	creds := devdata.DefaultCredentialsForVendor(vendor)
	if len(creds) == 0 {
		return "", "", nil, false
	}
	if len(creds) > 8 {
		creds = creds[:8]
	}

	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return "", "", nil, false
	}
	uri := parsedURL.RequestURI()
	if uri == "" {
		uri = "/"
	}

	digestChallenge, hasDigest := devdata.ParseDigestChallenge(authHeader)
	for _, cred := range creds {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "MediaServerCameraScan/1.0")
		req.SetBasicAuth(cred.Username, cred.Password)
		if hasDigest {
			req.Header.Set("Authorization", devdata.BuildDigestAuthHeader(http.MethodGet, uri, cred, digestChallenge))
		}

		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		buf, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			continue
		}
		serverHeader := strings.ToLower(strings.TrimSpace(resp.Header.Get("Server")))
		authRespHeader := strings.ToLower(strings.TrimSpace(resp.Header.Get("WWW-Authenticate")))
		title := strings.ToLower(strings.TrimSpace(extractTitle(string(buf))))
		body := strings.ToLower(string(buf))
		authVendor, authModel = inferVendorModelFromHTTP(body, serverHeader, authRespHeader, title)
		rtspHints = extractRTSPHintsFromHTTP(string(buf))
		return strings.TrimSpace(authVendor), strings.TrimSpace(authModel), rtspHints, true
	}
	return "", "", nil, false
}

func probeHTTPFingerprintPaths(ctx context.Context, client *http.Client, rawURL string) string {
	if client == nil {
		return ""
	}
	baseURL, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	baseURL.Path = ""
	baseURL.RawQuery = ""
	baseURL.Fragment = ""

	for _, fp := range pathFingerprintPatterns {
		if strings.TrimSpace(fp.Path) == "" {
			continue
		}
		pathURL := *baseURL
		pathURL.Path = fp.Path
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, pathURL.String(), nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "MediaServerCameraScan/1.0")
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			continue
		}
		if resp.StatusCode >= 500 {
			continue
		}
		if resp.StatusCode >= 400 && resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
			continue
		}
		if fp.Vendor != "" {
			return fp.Vendor
		}
	}
	return ""
}

func extractRTSPHintsFromHTTP(body string) []string {
	raw := strings.TrimSpace(body)
	if raw == "" {
		return nil
	}
	matches := rtspURLRe.FindAllString(raw, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	for _, m := range matches {
		v := strings.TrimSpace(m)
		v = strings.TrimRight(v, ".,;\"')")
		if v == "" {
			continue
		}
		key := strings.ToLower(v)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, v)
	}
	return out
}

func inferVendorModelFromHTTP(body string, serverHeader string, authHeader string, title string) (vendor string, model string) {
	stack := strings.Join([]string{body, serverHeader, authHeader, title}, " ")
	for _, p := range vendorPatterns {
		if strings.Contains(stack, p.Needle) {
			vendor = p.Vendor
			break
		}
	}

	switch {
	case strings.Contains(stack, "ds-2"):
		model = firstTokenByPrefix(stack, "ds-2")
	case strings.Contains(stack, "ipc-h"):
		model = firstTokenByPrefix(stack, "ipc-h")
	case strings.Contains(stack, "axis"):
		model = "axis-camera"
	}
	return strings.TrimSpace(vendor), strings.TrimSpace(model)
}

func extractTitle(body string) string {
	m := titleRe.FindStringSubmatch(body)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func firstTokenByPrefix(s string, prefix string) string {
	parts := strings.Fields(strings.ToLower(s))
	for _, p := range parts {
		if strings.HasPrefix(p, strings.ToLower(prefix)) {
			return strings.Trim(p, " \t\r\n\"'<>")
		}
	}
	return ""
}
