package cameradiscovery

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

var macRe = regexp.MustCompile(`(?i)\b([0-9a-f]{2}[:-]){5}([0-9a-f]{2})\b`)

var ouiVendors = map[string]string{
	"001B2A": "hikvision",
	"44A42D": "hikvision",
	"BC51FE": "hikvision",
	"3C2C30": "dahua",
	"4C11BF": "dahua",
	"6073E2": "dahua",
	"ACCC8E": "axis",
	"B8A44F": "axis",
	"0CB4F4": "axis",
	"D4E0B0": "uniview",
	"14144B": "hanwha",
	"EC71DB": "reolink",
}

var vendorAliases = []vendorAlias{
	{Needles: []string{"hikvision", "hikvision digital"}, Vendor: "hikvision"},
	{Needles: []string{"dahua", "zhejiang dahua"}, Vendor: "dahua"},
	{Needles: []string{"axis communications", "axis"}, Vendor: "axis"},
	{Needles: []string{"uniview", "uniview technologies", "unv"}, Vendor: "uniview"},
	{Needles: []string{"hanwha", "wisenet", "samsung techwin"}, Vendor: "hanwha"},
	{Needles: []string{"reolink"}, Vendor: "reolink"},
	{Needles: []string{"vivotek"}, Vendor: "vivotek"},
	{Needles: []string{"xiongmai", "xmeye", "juan vision", "hichip"}, Vendor: "xm"},
	{Needles: []string{"tiandy"}, Vendor: "tiandy"},
	{Needles: []string{"milesight"}, Vendor: "milesight"},
	{Needles: []string{"bosch"}, Vendor: "bosch"},
	{Needles: []string{"panasonic"}, Vendor: "panasonic"},
	{Needles: []string{"sony"}, Vendor: "sony"},
	{Needles: []string{"avigilon"}, Vendor: "avigilon"},
	{Needles: []string{"ubiquiti"}, Vendor: "ubiquiti"},
	{Needles: []string{"tp-link", "tplink"}, Vendor: "tp-link"},
}

type vendorAlias struct {
	Needles []string
	Vendor  string
}

var (
	ouiFileOnce sync.Once
	ouiFromFile map[string]string
)

func lookupMACByIP(ctx context.Context, ip string) string {
	if ip == "" {
		return ""
	}
	if mac := macFromProcArp(ip); mac != "" {
		return mac
	}
	if mac := macFromIPNeigh(ctx, ip); mac != "" {
		return mac
	}
	return ""
}

func macFromProcArp(ip string) string {
	if ip == "" {
		return ""
	}
	return readProcARPTable()[ip]
}

func readProcARPTable() map[string]string {
	out := make(map[string]string)
	f, err := os.Open("/proc/net/arp")
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(strings.ToLower(line), "ip address") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 4 {
			continue
		}
		ip := strings.TrimSpace(parts[0])
		if ip == "" {
			continue
		}
		mac := normalizeMAC(parts[3])
		if mac == "" {
			continue
		}
		out[ip] = mac
	}
	return out
}

func macFromIPNeigh(ctx context.Context, ip string) string {
	cctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(cctx, "ip", "neigh", "show", ip)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	m := macRe.FindString(string(out))
	return normalizeMAC(m)
}

func vendorFromMAC(mac string) string {
	m := normalizeMAC(mac)
	if m == "" {
		return ""
	}
	hex := strings.ReplaceAll(m, ":", "")
	if len(hex) < 6 {
		return ""
	}
	prefix := strings.ToUpper(hex[:6])
	if v := ouiVendors[prefix]; v != "" {
		return v
	}
	if v := loadOUIVendor(prefix); v != "" {
		return v
	}
	return ""
}

func normalizeMAC(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "-", ":")
	if !macRe.MatchString(s) {
		return ""
	}
	parts := strings.Split(s, ":")
	if len(parts) != 6 {
		return ""
	}
	for i := range parts {
		if len(parts[i]) == 1 {
			parts[i] = "0" + parts[i]
		}
	}
	return strings.Join(parts, ":")
}

func loadOUIVendor(prefix string) string {
	ouiFileOnce.Do(func() {
		ouiFromFile = readSystemOUI()
	})
	if len(ouiFromFile) == 0 {
		return ""
	}
	return normalizeVendorName(ouiFromFile[prefix])
}

func readSystemOUI() map[string]string {
	out := make(map[string]string)
	paths := []string{
		"/usr/share/ieee-data/oui.txt",
		"/usr/share/misc/oui.txt",
		"/usr/share/arp-scan/ieee-oui.txt",
	}
	for _, p := range paths {
		parseOUIFile(p, out)
	}
	return out
}

func parseOUIFile(path string, out map[string]string) {
	if path == "" || out == nil {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		vendorLine := line
		vendorLine = strings.ReplaceAll(vendorLine, "(base 16)", "\t")
		vendorLine = strings.ReplaceAll(vendorLine, "(hex)", "\t")
		fields := strings.Fields(vendorLine)
		if len(fields) < 2 {
			continue
		}
		prefix := parseOUIPrefix(fields[0])
		if prefix == "" {
			continue
		}
		if _, exists := out[prefix]; exists {
			continue
		}
		vendor := strings.TrimSpace(strings.Join(fields[1:], " "))
		if vendor == "" {
			continue
		}
		out[prefix] = strings.ToLower(vendor)
	}
}

func normalizeVendorName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	for _, alias := range vendorAliases {
		for _, needle := range alias.Needles {
			n := strings.ToLower(strings.TrimSpace(needle))
			if n == "" {
				continue
			}
			if strings.Contains(s, n) {
				return alias.Vendor
			}
		}
	}
	return s
}

func parseOUIPrefix(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, ":", "")
	s = strings.ReplaceAll(s, ".", "")
	if len(s) < 6 {
		return ""
	}
	s = s[:6]
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'F') {
			continue
		}
		return ""
	}
	return s
}
