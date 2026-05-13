package probe

import (
	"context"
	"crypto/tls"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"videostream/internal/cameradiscovery/devdata"
	"videostream/internal/logging"

	"github.com/google/uuid"
)

type ONVIFDevice struct {
	IP     string
	XAddrs []string
	Scopes []string
	Model  string
	Vendor string
}

const onvifProbeTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope"
 xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing"
 xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery"
 xmlns:dn="http://www.onvif.org/ver10/network/wsdl">
  <e:Header>
    <w:MessageID>uuid:%s</w:MessageID>
    <w:To>urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To>
    <w:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action>
  </e:Header>
  <e:Body>
    <d:Probe>
      <d:Types>dn:NetworkVideoTransmitter</d:Types>
    </d:Probe>
  </e:Body>
</e:Envelope>`

var (
	onvifXAddrRe         = regexp.MustCompile(`(?is)<[^>]*xaddr[^>]*>([^<]+)</[^>]*xaddr>`)
	onvifProfilesTokenRe = regexp.MustCompile(`(?is)<[^>]*profiles[^>]*\btoken=["']([^"']+)["']`)
	onvifURIRe           = regexp.MustCompile(`(?is)<[^>]*uri[^>]*>([^<]+)</[^>]*uri>`)
)

func DiscoverONVIF(ctx context.Context, timeout time.Duration) map[string]*ONVIFDevice {
	result := make(map[string]*ONVIFDevice)
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		logging.Debugf("camera_scan.onvif.listen_err: %v", err)
		return result
	}
	defer conn.Close()

	msg := []byte(fmt.Sprintf(onvifProbeTemplate, uuid.NewString()))
	dst := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 3702}
	if _, err := conn.WriteToUDP(msg, dst); err != nil {
		logging.Debugf("camera_scan.onvif.send_err: %v", err)
		return result
	}

	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 8192)
	for {
		if ctx.Err() != nil {
			return result
		}
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		dev := parseONVIFProbeResponse(buf[:n])
		if dev == nil || dev.IP == "" {
			continue
		}
		existing := result[dev.IP]
		if existing == nil {
			result[dev.IP] = dev
			continue
		}
		existing.XAddrs = appendUniqueStr(existing.XAddrs, dev.XAddrs...)
		existing.Scopes = appendUniqueStr(existing.Scopes, dev.Scopes...)
		if existing.Model == "" {
			existing.Model = dev.Model
		}
		if existing.Vendor == "" {
			existing.Vendor = dev.Vendor
		}
	}
	return result
}

func parseONVIFProbeResponse(payload []byte) *ONVIFDevice {
	type probeMatch struct {
		XAddrs string `xml:"Body>ProbeMatches>ProbeMatch>XAddrs"`
		Scopes string `xml:"Body>ProbeMatches>ProbeMatch>Scopes"`
	}
	var msg probeMatch
	if err := xml.Unmarshal(payload, &msg); err != nil {
		return nil
	}
	addrs := splitWSFields(msg.XAddrs)
	if len(addrs) == 0 {
		return nil
	}
	scopes := splitWSFields(msg.Scopes)
	ip := ipFromURLs(addrs)
	if ip == "" {
		return nil
	}
	dev := &ONVIFDevice{
		IP:     ip,
		XAddrs: addrs,
		Scopes: scopes,
	}
	dev.Vendor, dev.Model = inferFromScopes(scopes)
	return dev
}

func EnrichONVIFDeviceInfo(ctx context.Context, dev *ONVIFDevice, timeout time.Duration) {
	if dev == nil || len(dev.XAddrs) == 0 {
		return
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	for _, x := range dev.XAddrs {
		if ctx.Err() != nil {
			return
		}
		payload := strings.NewReader(`<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <s:Body><tds:GetDeviceInformation/></s:Body>
</s:Envelope>`)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, x, payload)
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
		client := &http.Client{Timeout: timeout}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			_ = resp.Body.Close()
			if tryONVIFGetDeviceInfoWithDefaults(ctx, dev, x, timeout) {
				return
			}
			return
		}
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
		_ = resp.Body.Close()
		if len(bodyBytes) == 0 {
			continue
		}
		raw := string(bodyBytes)
		if dev.Vendor == "" {
			dev.Vendor = extractXMLTagValue(raw, "Manufacturer")
		}
		if dev.Model == "" {
			dev.Model = extractXMLTagValue(raw, "Model")
		}
		if dev.Vendor != "" || dev.Model != "" {
			return
		}
	}
}

func tryONVIFGetDeviceInfoWithDefaults(ctx context.Context, dev *ONVIFDevice, endpoint string, timeout time.Duration) bool {
	if dev == nil {
		return false
	}
	creds := devdata.DefaultCredentialsForVendor(dev.Vendor)
	if len(creds) == 0 {
		return false
	}
	if len(creds) > 8 {
		creds = creds[:8]
	}
	for _, cred := range creds {
		payload := strings.NewReader(`<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <s:Body><tds:GetDeviceInformation/></s:Body>
</s:Envelope>`)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, payload)
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
		req.SetBasicAuth(cred.Username, cred.Password)
		client := &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
			},
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			_ = resp.Body.Close()
			continue
		}
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
		_ = resp.Body.Close()
		if len(bodyBytes) == 0 {
			continue
		}
		raw := string(bodyBytes)
		if dev.Vendor == "" {
			dev.Vendor = extractXMLTagValue(raw, "Manufacturer")
		}
		if dev.Model == "" {
			dev.Model = extractXMLTagValue(raw, "Model")
		}
		if dev.Vendor != "" || dev.Model != "" {
			return true
		}
	}
	return false
}

func DiscoverONVIFRTSPURLs(ctx context.Context, dev *ONVIFDevice, timeout time.Duration) []string {
	if dev == nil || len(dev.XAddrs) == 0 {
		return nil
	}
	if timeout <= 0 {
		timeout = 2500 * time.Millisecond
	}

	mediaSvc := make([]string, 0, 4)
	for _, x := range dev.XAddrs {
		if strings.TrimSpace(x) == "" {
			continue
		}
		if strings.Contains(strings.ToLower(x), "media") {
			mediaSvc = appendUniqueStr(mediaSvc, x)
		}
		for _, m := range onvifGetMediaXAddrs(ctx, x, timeout, dev.Vendor) {
			mediaSvc = appendUniqueStr(mediaSvc, m)
		}
	}
	if len(mediaSvc) == 0 {
		return nil
	}

	out := make([]string, 0, 4)
	for _, mediaURL := range mediaSvc {
		if ctx.Err() != nil {
			break
		}
		tokens := onvifGetProfileTokens(ctx, mediaURL, timeout, dev.Vendor)
		for i, tok := range tokens {
			if i >= 4 {
				break
			}
			uri := onvifGetStreamURI(ctx, mediaURL, tok, timeout, dev.Vendor)
			if uri == "" {
				continue
			}
			out = appendUniqueStr(out, uri)
		}
	}
	return out
}

func onvifGetMediaXAddrs(ctx context.Context, deviceServiceURL string, timeout time.Duration, vendorHint string) []string {
	reqBody := `<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:tds="http://www.onvif.org/ver10/device/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema">
  <s:Body>
    <tds:GetCapabilities>
      <tds:Category>All</tds:Category>
    </tds:GetCapabilities>
  </s:Body>
</s:Envelope>`

	raw, status, err := onvifSOAPRequest(ctx, deviceServiceURL, reqBody, timeout, vendorHint)
	if err != nil || status == http.StatusUnauthorized || status == http.StatusForbidden {
		return nil
	}
	matches := onvifXAddrRe.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		v := strings.TrimSpace(m[1])
		if v == "" {
			continue
		}
		lv := strings.ToLower(v)
		if !strings.Contains(lv, "media") {
			continue
		}
		out = appendUniqueStr(out, v)
	}
	return out
}

func onvifGetProfileTokens(ctx context.Context, mediaServiceURL string, timeout time.Duration, vendorHint string) []string {
	reqBody := `<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:trt="http://www.onvif.org/ver10/media/wsdl">
  <s:Body>
    <trt:GetProfiles/>
  </s:Body>
</s:Envelope>`

	raw, status, err := onvifSOAPRequest(ctx, mediaServiceURL, reqBody, timeout, vendorHint)
	if err != nil || status == http.StatusUnauthorized || status == http.StatusForbidden {
		return nil
	}
	matches := onvifProfilesTokenRe.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		tok := strings.TrimSpace(m[1])
		if tok == "" {
			continue
		}
		out = appendUniqueStr(out, tok)
	}
	return out
}

func onvifGetStreamURI(ctx context.Context, mediaServiceURL, profileToken string, timeout time.Duration, vendorHint string) string {
	if strings.TrimSpace(profileToken) == "" {
		return ""
	}
	reqBody := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"
            xmlns:trt="http://www.onvif.org/ver10/media/wsdl"
            xmlns:tt="http://www.onvif.org/ver10/schema">
  <s:Body>
    <trt:GetStreamUri>
      <trt:StreamSetup>
        <tt:Stream>RTP-Unicast</tt:Stream>
        <tt:Transport>
          <tt:Protocol>RTSP</tt:Protocol>
        </tt:Transport>
      </trt:StreamSetup>
      <trt:ProfileToken>%s</trt:ProfileToken>
    </trt:GetStreamUri>
  </s:Body>
</s:Envelope>`, xmlEscape(profileToken))

	raw, status, err := onvifSOAPRequest(ctx, mediaServiceURL, reqBody, timeout, vendorHint)
	if err != nil || status == http.StatusUnauthorized || status == http.StatusForbidden {
		return ""
	}
	matches := onvifURIRe.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return ""
	}
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		v := strings.TrimSpace(m[1])
		if strings.HasPrefix(strings.ToLower(v), "rtsp://") {
			return v
		}
	}
	return ""
}

func onvifSOAPRequest(ctx context.Context, endpoint string, xmlBody string, timeout time.Duration, vendorHint string) (string, int, error) {
	payload := strings.NewReader(xmlBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")

	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		creds := devdata.DefaultCredentialsForVendor(vendorHint)
		if len(creds) > 8 {
			creds = creds[:8]
		}
		for _, cred := range creds {
			authPayload := strings.NewReader(xmlBody)
			authReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, authPayload)
			if reqErr != nil {
				continue
			}
			authReq.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
			authReq.SetBasicAuth(cred.Username, cred.Password)
			authResp, authErr := client.Do(authReq)
			if authErr != nil {
				continue
			}
			authBody, _ := io.ReadAll(io.LimitReader(authResp.Body, 65536))
			_ = authResp.Body.Close()
			if authResp.StatusCode == http.StatusUnauthorized || authResp.StatusCode == http.StatusForbidden {
				continue
			}
			return string(authBody), authResp.StatusCode, nil
		}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 65536))
	return string(body), resp.StatusCode, nil
}

func xmlEscape(v string) string {
	s := strings.TrimSpace(v)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	s = strings.ReplaceAll(s, "'", "&apos;")
	return s
}

func splitWSFields(v string) []string {
	parts := strings.Fields(strings.TrimSpace(v))
	if len(parts) == 0 {
		return nil
	}
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, p := range parts {
		if p == "" {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func ipFromURLs(urls []string) string {
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		host := u.Hostname()
		if host == "" {
			continue
		}
		addr, err := netip.ParseAddr(host)
		if err == nil {
			return addr.String()
		}
	}
	return ""
}

func inferFromScopes(scopes []string) (vendor string, model string) {
	for _, s := range scopes {
		raw := strings.TrimSpace(s)
		if raw == "" {
			continue
		}
		ss := strings.ToLower(raw)
		if strings.Contains(ss, "/name/") && model == "" {
			model = devdata.NormalizeModelHint(pathTail(raw))
		}
		if strings.Contains(ss, "/hardware/") && model == "" {
			model = devdata.NormalizeModelHint(pathTail(raw))
		}
		if strings.Contains(ss, "/manufacturer/") && vendor == "" {
			vendor = devdata.NormalizeVendorName(decodeScopeValue(pathTail(raw)))
		}
	}
	if vendor == "" {
		vendor = devdata.VendorFromModel(model)
	}
	return strings.TrimSpace(vendor), strings.TrimSpace(model)
}

func pathTail(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	i := strings.LastIndex(v, "/")
	if i == -1 || i+1 >= len(v) {
		return ""
	}
	return v[i+1:]
}

func decodeScopeValue(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if decoded, err := url.QueryUnescape(s); err == nil && strings.TrimSpace(decoded) != "" {
		s = decoded
	}
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func extractXMLTagValue(raw string, tag string) string {
	if tag == "" || raw == "" {
		return ""
	}
	open := "<" + tag + ">"
	close := "</" + tag + ">"
	start := strings.Index(raw, open)
	if start == -1 {
		return ""
	}
	start += len(open)
	end := strings.Index(raw[start:], close)
	if end == -1 {
		return ""
	}
	return strings.TrimSpace(raw[start : start+end])
}

func appendUniqueStr(base []string, add ...string) []string {
	if len(add) == 0 {
		return base
	}
	seen := make(map[string]struct{}, len(base)+len(add))
	for _, v := range base {
		seen[v] = struct{}{}
	}
	for _, v := range add {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		base = append(base, v)
	}
	return base
}
