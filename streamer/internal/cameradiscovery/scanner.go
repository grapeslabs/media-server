package cameradiscovery

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"videostream/internal/cameradiscovery/devdata"
	"videostream/internal/cameradiscovery/netutil"
	"videostream/internal/cameradiscovery/probe"
)

type scanUpdateFn func(progress int, cameras []CameraResult, summary Summary, warnings []string)

func runScan(
	ctx context.Context,
	cfg ManagerConfig,
	scanID string,
	hosts []netip.Addr,
	onUpdate scanUpdateFn,
) ([]CameraResult, Summary, []string, error) {
	if len(hosts) == 0 {
		return nil, Summary{}, nil, fmt.Errorf("%w: empty host list", ErrInvalidRange)
	}
	hosts = filterLocalHosts(hosts)
	if len(hosts) == 0 {
		return nil, Summary{}, nil, fmt.Errorf("%w: no scan hosts after local filter", ErrInvalidRange)
	}

	summary := Summary{HostsTotal: len(hosts)}
	if onUpdate != nil {
		onUpdate(0, nil, summary, nil)
	}

	allowedHosts := make(map[string]struct{}, len(hosts))
	for _, h := range hosts {
		allowedHosts[h.String()] = struct{}{}
	}

	arpDevices := netutil.ARPScanHosts(ctx, hosts, cfg.PortTimeout)

	onvifDevices := probe.DiscoverONVIF(ctx, cfg.ProbeTimeout)
	for ip, dev := range onvifDevices {
		if _, ok := allowedHosts[ip]; !ok {
			delete(onvifDevices, ip)
			continue
		}
		probe.EnrichONVIFDeviceInfo(ctx, dev, cfg.ProbeTimeout)
	}

	type hostOutput struct {
		camera   *CameraResult
		reach    bool
		warnings []string
	}

	workCh := make(chan netip.Addr, len(hosts))
	resCh := make(chan hostOutput, len(hosts))

	workers := cfg.HostWorkers
	if workers <= 0 {
		workers = 64
	}
	if workers > len(hosts) {
		workers = len(hosts)
	}
	if workers <= 0 {
		workers = 1
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for host := range workCh {
				select {
				case <-ctx.Done():
					return
				default:
				}
				ip := host.String()
				dev := onvifDevices[ip]
				arpMAC := arpDevices[ip]
				camera, reach, warns := scanSingleHost(ctx, cfg, ip, arpMAC, dev)
				resCh <- hostOutput{
					camera:   camera,
					reach:    reach,
					warnings: warns,
				}
			}
		}()
	}

	for _, h := range hosts {
		workCh <- h
	}
	close(workCh)

	go func() {
		wg.Wait()
		close(resCh)
	}()

	cameras := make([]CameraResult, 0, len(hosts))
	warnings := make([]string, 0)
	processed := 0
	for out := range resCh {
		processed++
		summary.HostsProcessed = processed
		if out.reach {
			summary.HostsReachable++
		}
		if len(out.warnings) > 0 {
			warnings = append(warnings, out.warnings...)
			summary.ErrorsCount = len(warnings)
		}
		if out.camera != nil {
			cameras = append(cameras, *out.camera)
			summary.CamerasFound = len(cameras)
		}
		progress := int(float64(processed) / float64(summary.HostsTotal) * 90)
		if progress < 1 {
			progress = 1
		}
		if onUpdate != nil {
			onUpdate(progress, cloneCameras(cameras), summary, cloneWarnings(warnings))
		}
	}

	if ctx.Err() != nil {
		return dedupeAndSortCameras(cameras), summary, warnings, ctx.Err()
	}

	cameras = dedupeAndSortCameras(cameras)
	summary.CamerasFound = len(cameras)

	screenCandidates := make([]int, 0, len(cameras))
	for i := range cameras {
		streamURL := strings.ToLower(strings.TrimSpace(cameras[i].StreamURL))
		if cameras[i].IsPasswordProtected || streamURL == "" {
			continue
		}
		if !strings.HasPrefix(streamURL, "rtsp://") {
			continue
		}
		screenCandidates = append(screenCandidates, i)
	}

	for idx, camIdx := range screenCandidates {
		select {
		case <-ctx.Done():
			return cameras, summary, warnings, ctx.Err()
		default:
		}
		c := &cameras[camIdx]
		dst := filepath.Join(cfg.ScreenshotDir, scanID, c.CameraID+".jpg")
		if err := captureScreenshot(ctx, c.StreamURL, dst, 5*time.Second); err != nil {
			msg := fmt.Sprintf("screenshot failed for %s: %v", c.IPAddress, err)
			warnings = append(warnings, msg)
			summary.ErrorsCount = len(warnings)
		} else {
			c.HasScreenshot = true
			c.ScreenshotURL = cfg.ScreenshotBase + "?scan_id=" + scanID + "&camera_id=" + c.CameraID
			summary.ScreenshotsDone++
		}
		progress := 90 + int(float64(idx+1)/float64(len(screenCandidates))*10)
		if progress > 99 {
			progress = 99
		}
		if onUpdate != nil {
			onUpdate(progress, cloneCameras(cameras), summary, cloneWarnings(warnings))
		}
	}

	if onUpdate != nil {
		onUpdate(100, cloneCameras(cameras), summary, cloneWarnings(warnings))
	}
	return cameras, summary, warnings, nil
}

func scanSingleHost(ctx context.Context, cfg ManagerConfig, ip string, arpMAC string, onvif *probe.ONVIFDevice) (*CameraResult, bool, []string) {
	arpMAC = netutil.NormalizeMAC(arpMAC)
	if netutil.IsZeroMAC(arpMAC) {
		arpMAC = ""
	}

	openPorts := netutil.ScanOpenPorts(ctx, ip, cfg.CommonPorts, cfg.PortTimeout)
	reachable := len(openPorts) > 0 || onvif != nil || arpMAC != ""
	if !reachable {
		return nil, false, nil
	}

	protocols := map[string]struct{}{}
	if onvif != nil {
		protocols["ONVIF"] = struct{}{}
	}

	mac := netutil.NormalizeMAC(arpMAC)
	if mac == "" {
		mac = devdata.LookupMACByIP(ctx, ip)
		if netutil.IsZeroMAC(mac) {
			mac = ""
		}
	}
	vendor := ""
	model := ""
	if onvif != nil {
		vendor = strings.TrimSpace(devdata.NormalizeVendorName(onvif.Vendor))
		model = strings.TrimSpace(devdata.NormalizeModelHint(onvif.Model))
	}
	if vendor == "" {
		vendor = strings.TrimSpace(devdata.VendorFromMAC(mac))
	}

	var rtsp probe.RTSPProbeResult
	rtspPort := 0
	rtspHints := make([]string, 0, 8)
	vendorHint := strings.TrimSpace(vendor)
	modelHint := strings.TrimSpace(model)
	if onvif != nil {
		rtspHints = append(rtspHints, probe.DiscoverONVIFRTSPURLs(ctx, onvif, cfg.ProbeTimeout)...)
		if strings.TrimSpace(onvif.Vendor) != "" {
			vendorHint = strings.TrimSpace(devdata.NormalizeVendorName(onvif.Vendor))
		}
		if strings.TrimSpace(onvif.Model) != "" {
			modelHint = strings.TrimSpace(devdata.NormalizeModelHint(onvif.Model))
		}
	}
	for _, p := range prioritizedPorts(openPorts, []int{554, 8554}) {
		rtspPort = p
		rtsp = probe.ProbeRTSP(ctx, ip, p, cfg.ProbeTimeout, rtspHints, vendorHint)
		if vendorHint == "" {
			vendorHint = strings.TrimSpace(devdata.NormalizeVendorName(rtsp.Vendor))
		}
		if modelHint == "" {
			modelHint = strings.TrimSpace(devdata.NormalizeModelHint(rtsp.Model))
		}
		if rtsp.Detected {
			protocols["RTSP"] = struct{}{}
			break
		}
	}

	var httpRes probe.HTTPProbeResult
	httpPort := 0
	for _, p := range prioritizedPorts(openPorts, []int{80, 443, 8080, 8000}) {
		httpPort = p
		httpRes = probe.ProbeHTTP(ctx, ip, p, cfg.ProbeTimeout, vendorHint)
		if httpRes.Detected {
			for _, proto := range httpRes.DetectedProto {
				protocols[proto] = struct{}{}
			}
			if len(httpRes.RTSPHints) > 0 {
				rtspHints = append(rtspHints, httpRes.RTSPHints...)
			}
			if vendorHint == "" {
				vendorHint = strings.TrimSpace(devdata.NormalizeVendorName(httpRes.Vendor))
			}
			if modelHint == "" {
				modelHint = strings.TrimSpace(devdata.NormalizeModelHint(httpRes.Model))
			}
			break
		}
	}

	// If RTSP port is open but stream was not resolved before HTTP/onvif hints,
	// retry once with auto hints + vendor/common fallback paths.
	if rtspPort != 0 && (rtsp.StreamURL == "") {
		rtspHints = append(rtspHints, devdata.VendorRTSPPathHints(vendorHint, modelHint)...)
		rtspHints = append(rtspHints, devdata.CommonRTSPPathHints()...)
		rtsp = probe.ProbeRTSP(ctx, ip, rtspPort, cfg.ProbeTimeout, rtspHints, vendorHint)
		if rtsp.Detected {
			protocols["RTSP"] = struct{}{}
		}
	}

	if vendor == "" && httpRes.Vendor != "" {
		vendor = devdata.NormalizeVendorName(httpRes.Vendor)
	}
	if vendor == "" && rtsp.Vendor != "" {
		vendor = devdata.NormalizeVendorName(rtsp.Vendor)
	}
	if model == "" && httpRes.Model != "" {
		model = devdata.NormalizeModelHint(httpRes.Model)
	}
	if model == "" && rtsp.Model != "" {
		model = devdata.NormalizeModelHint(rtsp.Model)
	}
	if vendor == "" {
		vendor = devdata.VendorFromMAC(mac)
	}
	if vendor == "" {
		vendor = devdata.VendorFromModel(model)
	}
	vendor = strings.TrimSpace(devdata.NormalizeVendorName(vendor))
	model = strings.TrimSpace(devdata.NormalizeModelHint(model))

	streamURL := ""
	passwordProtected := false
	port := netutil.PickPrimaryPort(openPorts)
	httpCameraEvidence := httpRes.Detected && (httpRes.PasswordReq || httpRes.Vendor != "" || httpRes.Model != "" || len(httpRes.RTSPHints) > 0)
	if rtsp.Detected {
		streamURL = rtsp.StreamURL
		passwordProtected = rtsp.PasswordProtected
		if rtspPort != 0 {
			port = rtspPort
		}
	} else if httpCameraEvidence {
		streamURL = httpRes.URL
		passwordProtected = httpRes.PasswordReq
		if httpPort != 0 {
			port = httpPort
		}
	} else if onvif != nil && len(onvif.XAddrs) > 0 {
		streamURL = onvif.XAddrs[0]
	}

	hasStrongEvidence := onvif != nil || rtsp.Detected || httpCameraEvidence || strings.TrimSpace(streamURL) != ""
	arpDetected := mac != ""
	if arpDetected && (hasStrongEvidence || isLikelyCameraVendor(vendor)) {
		protocols["ARP"] = struct{}{}
	}
	if !hasStrongEvidence {
		if !arpDetected || !isLikelyCameraVendor(vendor) {
			return nil, reachable, nil
		}
	}

	if len(protocols) == 0 && streamURL == "" {
		return nil, reachable, nil
	}

	detected := make([]string, 0, len(protocols))
	for p := range protocols {
		detected = append(detected, p)
	}
	sort.Strings(detected)

	camera := CameraResult{
		CameraID:            buildCameraID(ip, port, streamURL),
		IPAddress:           ip,
		Port:                port,
		MACAddress:          mac,
		Model:               strings.TrimSpace(model),
		Vendor:              strings.TrimSpace(vendor),
		StreamURL:           streamURL,
		IsPasswordProtected: passwordProtected,
		HasScreenshot:       false,
		ScreenshotURL:       "",
		DetectedProtocols:   detected,
	}
	return &camera, true, nil
}

func buildCameraID(ip string, port int, streamURL string) string {
	sum := sha1.Sum([]byte(strings.ToLower(strings.TrimSpace(ip)) + "|" + netutil.IntToKey(port) + "|" + strings.TrimSpace(streamURL)))
	return hex.EncodeToString(sum[:])[:16]
}

func cloneCameras(in []CameraResult) []CameraResult {
	out := make([]CameraResult, len(in))
	copy(out, in)
	return out
}

func cloneWarnings(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func prioritizedPorts(openPorts []int, preferred []int) []int {
	if len(openPorts) == 0 {
		return nil
	}
	out := make([]int, 0, len(openPorts))
	seen := make(map[int]struct{}, len(openPorts))
	for _, p := range preferred {
		if netutil.HasPort(openPorts, p) {
			out = append(out, p)
			seen[p] = struct{}{}
		}
	}
	for _, p := range openPorts {
		if _, ok := seen[p]; ok {
			continue
		}
		out = append(out, p)
	}
	return out
}

func isLikelyCameraVendor(vendor string) bool {
	v := strings.ToLower(strings.TrimSpace(vendor))
	switch v {
	case "hikvision", "dahua", "axis", "uniview", "hanwha",
		"reolink", "vivotek", "xm", "tiandy", "milesight",
		"bosch", "panasonic", "sony", "avigilon",
		"geovision", "mobotix", "pelco", "infinova", "arecont":
		return true
	default:
		return false
	}
}

func filterLocalHosts(hosts []netip.Addr) []netip.Addr {
	if len(hosts) == 0 {
		return hosts
	}
	local := localIPv4Set()
	if len(local) == 0 {
		return hosts
	}
	out := make([]netip.Addr, 0, len(hosts))
	for _, host := range hosts {
		if !host.IsValid() || !host.Is4() {
			out = append(out, host)
			continue
		}
		if _, ok := local[host.String()]; ok {
			continue
		}
		out = append(out, host)
	}
	return out
}

func localIPv4Set() map[string]struct{} {
	out := make(map[string]struct{})
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			v4 := ip.To4()
			if v4 == nil {
				continue
			}
			out[netip.AddrFrom4([4]byte{v4[0], v4[1], v4[2], v4[3]}).String()] = struct{}{}
		}
	}
	return out
}
