package cameradiscovery

import (
	"net/netip"
	"sort"
	"strings"

	"videostream/internal/cameradiscovery/netutil"
)

func dedupeAndSortCameras(in []CameraResult) []CameraResult {
	seen := make(map[string]struct{}, len(in))
	out := make([]CameraResult, 0, len(in))
	for _, c := range in {
		key := strings.ToLower(strings.TrimSpace(c.IPAddress)) + "|" + netutil.IntToKey(c.Port) + "|" + strings.ToLower(strings.TrimSpace(c.StreamURL))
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
		v := netutil.IPv4ToUint32(a)
		return uint64(v)
	}
	b := a.As16()
	var v uint64
	for i := 0; i < 8; i++ {
		v = (v << 8) | uint64(b[i])
	}
	return v
}
