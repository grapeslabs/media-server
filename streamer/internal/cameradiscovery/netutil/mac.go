package netutil

import (
	"bufio"
	"os"
	"regexp"
	"strings"
)

var macRe = regexp.MustCompile(`(?i)\b([0-9a-f]{2}[:-]){5}([0-9a-f]{2})\b`)

func NormalizeMAC(raw string) string {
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

func IsZeroMAC(mac string) bool {
	return strings.EqualFold(strings.TrimSpace(mac), "00:00:00:00:00:00")
}

func ReadProcARPTable() map[string]string {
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
		mac := NormalizeMAC(parts[3])
		if mac == "" {
			continue
		}
		out[ip] = mac
	}
	return out
}
