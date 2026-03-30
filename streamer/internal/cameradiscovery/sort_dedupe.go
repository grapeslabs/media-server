package cameradiscovery

import (
	"net/netip"
	"sort"
	"strings"
)

func dedupeAndSortCameras(in []CameraResult) []CameraResult {
	seen := make(map[string]struct{}, len(in))
	out := make([]CameraResult, 0, len(in))
	for _, c := range in {
		key := strings.ToLower(strings.TrimSpace(c.IPAddress)) + "|" + intToKey(c.Port) + "|" + strings.ToLower(strings.TrimSpace(c.StreamURL))
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, c)
	}

	sort.Slice(out, func(i, j int) bool {
		ia, iok := netip.ParseAddr(out[i].IPAddress)
		ja, jok := netip.ParseAddr(out[j].IPAddress)
		if iok == nil && jok == nil {
			iv := addrSortValue(ia)
			jv := addrSortValue(ja)
			if iv != jv {
				return iv < jv
			}
		} else if iok == nil {
			return true
		} else if jok == nil {
			return false
		}
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		return out[i].StreamURL < out[j].StreamURL
	})
	return out
}

func addrSortValue(a netip.Addr) uint64 {
	if a.Is4() {
		v := ipv4ToUint32(a)
		return uint64(v)
	}
	b := a.As16()
	var v uint64
	for i := 0; i < 8; i++ {
		v = (v << 8) | uint64(b[i])
	}
	return v
}

func intToKey(v int) string {
	if v == 0 {
		return "0"
	}
	sign := ""
	if v < 0 {
		sign = "-"
		v = -v
	}
	buf := [20]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + (v % 10))
		v /= 10
	}
	return sign + string(buf[i:])
}

