package probe

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"videostream/internal/cameradiscovery/devdata"
	"videostream/internal/cameradiscovery/netutil"
)

type RTSPProbeResult struct {
	Detected          bool
	PasswordProtected bool
	StreamURL         string
	Vendor            string
	Model             string
}

const rtspProbeMaxCandidates = 32

func ProbeRTSP(ctx context.Context, ip string, port int, timeout time.Duration, hints []string, initialVendorHint string) RTSPProbeResult {
	if port <= 0 {
		return RTSPProbeResult{}
	}
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}
	candidates := buildRTSPCandidates(ip, port, hints)

	var seenRTSPEvidence bool
	vendorHint := strings.ToLower(strings.TrimSpace(initialVendorHint))
	var modelHint string
	for i := 0; i < len(candidates); i++ {
		u := candidates[i]
		select {
		case <-ctx.Done():
			return RTSPProbeResult{
				Detected:          seenRTSPEvidence,
				PasswordProtected: false,
				StreamURL:         "",
				Vendor:            vendorHint,
				Model:             modelHint,
			}
		default:
		}
		code, headers, ok := rtspDescribe(u, timeout)
		if !ok {
			continue
		}
		hdrVendor, hdrModel := inferVendorModelFromRTSP(headers)
		if vendorHint == "" && hdrVendor != "" {
			vendorHint = hdrVendor
		}
		if modelHint == "" && hdrModel != "" {
			modelHint = hdrModel
		}
		if hdrVendor != "" || hdrModel != "" {
			seenRTSPEvidence = true
		}
		if code == 200 {
			seenRTSPEvidence = true
			return RTSPProbeResult{
				Detected:          true,
				PasswordProtected: false,
				StreamURL:         u,
				Vendor:            vendorHint,
				Model:             modelHint,
			}
		}
		if code == 401 || code == 403 {
			seenRTSPEvidence = true
			rtspVendor := vendorHint
			if rtspVendor == "" {
				rtspVendor = hdrVendor
			}
			authVendor, authModel, authOK := tryRTSPDefaultCredentials(u, timeout, rtspVendor, headers["www-authenticate"])
			if authOK {
				if vendorHint == "" {
					vendorHint = authVendor
				}
				if modelHint == "" {
					modelHint = authModel
				}
				seenRTSPEvidence = true
				return RTSPProbeResult{
					Detected:          true,
					PasswordProtected: true,
					StreamURL:         u,
					Vendor:            vendorHint,
					Model:             modelHint,
				}
			}
			return RTSPProbeResult{
				Detected:          true,
				PasswordProtected: true,
				StreamURL:         u,
				Vendor:            vendorHint,
				Model:             modelHint,
			}
		}
		if code == 454 {
			seenRTSPEvidence = true
		}
		if redir := redirectRTSPURL(u, headers); redir != "" {
			candidates = appendUniqueRTSPCandidates(candidates, redir)
		}
	}

	return RTSPProbeResult{
		Detected:          seenRTSPEvidence,
		PasswordProtected: false,
		StreamURL:         "",
		Vendor:            vendorHint,
		Model:             modelHint,
	}
}

func tryRTSPDefaultCredentials(rtspURL string, timeout time.Duration, vendorHint string, authHeader string) (vendor string, model string, ok bool) {
	creds := devdata.DefaultCredentialsForVendor(vendorHint)
	if len(creds) == 0 {
		return "", "", false
	}
	if len(creds) > 8 {
		creds = creds[:8]
	}
	for _, cred := range creds {
		code, headers, reqOK := rtspDescribeWithAuth(rtspURL, timeout, cred, authHeader)
		if !reqOK {
			continue
		}
		if code == 200 || code == 401 || code == 403 {
			v, m := inferVendorModelFromRTSP(headers)
			if v == "" {
				v = strings.ToLower(strings.TrimSpace(vendorHint))
			}
			return strings.TrimSpace(v), strings.TrimSpace(m), code == 200
		}
	}
	return "", "", false
}

func buildRTSPCandidates(ip string, port int, hints []string) []string {
	if strings.TrimSpace(ip) == "" || port <= 0 {
		return nil
	}
	out := make([]string, 0, 1+len(hints))
	seen := make(map[string]struct{}, 1+len(hints))

	root := fmt.Sprintf("rtsp://%s/", netutil.FormatAddr(ip, port))
	seen[root] = struct{}{}
	out = append(out, root)

	for _, raw := range hints {
		if len(out) >= rtspProbeMaxCandidates {
			break
		}
		u := normalizeRTSPCandidate(raw, ip, port)
		if u == "" {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func appendUniqueRTSPCandidates(base []string, add string) []string {
	for _, v := range base {
		if v == add {
			return base
		}
	}
	return append(base, add)
}

func normalizeRTSPCandidate(raw string, ip string, port int) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	lv := strings.ToLower(v)
	if strings.HasPrefix(lv, "rtsp://") {
		u, err := url.Parse(v)
		if err != nil {
			return ""
		}
		if !strings.EqualFold(u.Scheme, "rtsp") {
			return ""
		}
		if u.Hostname() == "" {
			return ""
		}
		if u.Port() == "" {
			u.Host = net.JoinHostPort(u.Hostname(), netutil.IntToKey(port))
		}
		return u.String()
	}
	v = strings.TrimPrefix(v, "/")
	if v == "" {
		return fmt.Sprintf("rtsp://%s/", netutil.FormatAddr(ip, port))
	}
	return fmt.Sprintf("rtsp://%s/%s", netutil.FormatAddr(ip, port), v)
}

func rtspDescribe(rtspURL string, timeout time.Duration) (int, map[string]string, bool) {
	return rtspDescribeRaw(rtspURL, timeout, "")
}

func rtspDescribeWithAuth(rtspURL string, timeout time.Duration, cred devdata.CameraCredential, authHeader string) (int, map[string]string, bool) {
	authValue := strings.TrimSpace(devdata.BuildBasicAuthHeader(cred))
	if ch, ok := devdata.ParseDigestChallenge(authHeader); ok {
		authValue = devdata.BuildDigestAuthHeader("DESCRIBE", rtspURL, cred, ch)
	}
	return rtspDescribeRaw(rtspURL, timeout, authValue)
}

func rtspDescribeRaw(rtspURL string, timeout time.Duration, authValue string) (int, map[string]string, bool) {
	hostPort := extractHostPortFromRTSPURL(rtspURL)
	if hostPort == "" {
		return 0, nil, false
	}
	conn, err := net.DialTimeout("tcp", hostPort, timeout)
	if err != nil {
		return 0, nil, false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	req := "DESCRIBE " + rtspURL + " RTSP/1.0\r\n" +
		"CSeq: 1\r\n" +
		"Accept: application/sdp\r\n" +
		"User-Agent: MediaServerCameraScan/1.0\r\n"
	if strings.TrimSpace(authValue) != "" {
		req += "Authorization: " + strings.TrimSpace(authValue) + "\r\n"
	}
	req += "\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return 0, nil, false
	}

	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		return 0, nil, false
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "RTSP/1.0 ") {
		return 0, nil, false
	}
	parts := strings.Split(line, " ")
	if len(parts) < 2 {
		return 0, nil, false
	}

	headers := make(map[string]string)
	for {
		hline, err := reader.ReadString('\n')
		if err != nil {
			break
		}
		hline = strings.TrimSpace(hline)
		if hline == "" {
			break
		}
		i := strings.Index(hline, ":")
		if i <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(hline[:i]))
		val := strings.TrimSpace(hline[i+1:])
		if key == "" || val == "" {
			continue
		}
		headers[key] = val
	}

	code := strings.TrimSpace(parts[1])
	switch code {
	case "200":
		return 200, headers, true
	case "401":
		return 401, headers, true
	case "403":
		return 403, headers, true
	case "301":
		return 301, headers, true
	case "302":
		return 302, headers, true
	case "404":
		return 404, headers, true
	case "454":
		return 454, headers, true
	default:
		return 0, headers, true
	}
}

func redirectRTSPURL(requestURL string, headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	if v := strings.TrimSpace(headers["location"]); v != "" && strings.HasPrefix(strings.ToLower(v), "rtsp://") {
		return v
	}
	if v := strings.TrimSpace(headers["content-base"]); v != "" && strings.HasPrefix(strings.ToLower(v), "rtsp://") {
		return v
	}
	return ""
}

func extractHostPortFromRTSPURL(raw string) string {
	v := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(v), "rtsp://") {
		return ""
	}
	v = strings.TrimPrefix(v, "rtsp://")
	i := strings.Index(v, "/")
	if i >= 0 {
		v = v[:i]
	}
	return v
}

func inferVendorModelFromRTSP(headers map[string]string) (vendor string, model string) {
	if len(headers) == 0 {
		return "", ""
	}
	stack := make([]string, 0, len(headers))
	for _, v := range headers {
		if strings.TrimSpace(v) == "" {
			continue
		}
		stack = append(stack, strings.ToLower(strings.TrimSpace(v)))
	}
	joined := strings.Join(stack, " ")
	if joined == "" {
		return "", ""
	}

	switch {
	case strings.Contains(joined, "hikvision"),
		strings.Contains(joined, "haikang"),
		strings.Contains(joined, "hiwatch"),
		strings.Contains(joined, "iflow"),
		strings.Contains(joined, "i-flow"):
		vendor = "hikvision"
	case strings.Contains(joined, "ezviz"):
		vendor = "hikvision"
	case strings.Contains(joined, "dahua"),
		strings.Contains(joined, "dhip"),
		strings.Contains(joined, "ez-ip"):
		vendor = "dahua"
	case strings.Contains(joined, "imou"), strings.Contains(joined, "lechange"), strings.Contains(joined, "amcrest"):
		vendor = "dahua"
	case strings.Contains(joined, "axis"):
		vendor = "axis"
	case strings.Contains(joined, "uniview"), strings.Contains(joined, "unv"):
		vendor = "uniview"
	case strings.Contains(joined, "hanwha"), strings.Contains(joined, "wisenet"):
		vendor = "hanwha"
	case strings.Contains(joined, "reolink"):
		vendor = "reolink"
	case strings.Contains(joined, "vivotek"):
		vendor = "vivotek"
	case strings.Contains(joined, "xiongmai"), strings.Contains(joined, "xmeye"), strings.Contains(joined, "hichip"):
		vendor = "xm"
	case strings.Contains(joined, "milesight"):
		vendor = "milesight"
	case strings.Contains(joined, "tiandy"):
		vendor = "tiandy"
	case strings.Contains(joined, "xiaomi"),
		strings.Contains(joined, "mijia"),
		strings.Contains(joined, "chuangmi"),
		strings.Contains(joined, "imilab"),
		strings.Contains(joined, "imi lab"):
		vendor = "xiaomi"
	case strings.Contains(joined, "aqara"), strings.Contains(joined, "lumi united"):
		vendor = "aqara"
	case strings.Contains(joined, "botslab"):
		vendor = "botslab"
	}

	switch {
	case strings.Contains(joined, "ds-2"):
		model = extractModelByMarker(joined, "ds-2")
	case strings.Contains(joined, "ipc-h"):
		model = extractModelByMarker(joined, "ipc-h")
	case strings.Contains(joined, "tioc"):
		model = extractModelByMarker(joined, "tioc")
	}
	return strings.TrimSpace(vendor), strings.TrimSpace(model)
}

func extractModelByMarker(s string, marker string) string {
	source := strings.ToLower(strings.TrimSpace(s))
	m := strings.ToLower(strings.TrimSpace(marker))
	if source == "" || m == "" {
		return ""
	}
	idx := strings.Index(source, m)
	if idx < 0 {
		return ""
	}
	tail := source[idx:]
	end := 0
	for end < len(tail) {
		ch := tail[end]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' {
			end++
			continue
		}
		break
	}
	if end == 0 {
		return ""
	}
	return strings.TrimSpace(tail[:end])
}
