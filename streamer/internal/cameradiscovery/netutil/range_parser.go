package netutil

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

var ErrInvalidRange = errors.New("invalid network range")

func ExpandNetworkRange(raw string, maxHosts int, privateOnly bool) ([]netip.Addr, error) {
	r := strings.TrimSpace(raw)
	if r == "" {
		return nil, fmt.Errorf("%w: empty range", ErrInvalidRange)
	}
	if maxHosts <= 0 {
		maxHosts = 4096
	}

	switch {
	case strings.Contains(r, "/"):
		return expandCIDR(r, maxHosts, privateOnly)
	case strings.Contains(r, "-"):
		return expandRange(r, maxHosts, privateOnly)
	default:
		addr, err := netip.ParseAddr(r)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid ip %q", ErrInvalidRange, r)
		}
		if !isAllowedAddr(addr, privateOnly) {
			return nil, fmt.Errorf("%w: ip %s is not allowed by policy", ErrInvalidRange, addr)
		}
		return []netip.Addr{addr}, nil
	}
}

func expandCIDR(raw string, maxHosts int, privateOnly bool) ([]netip.Addr, error) {
	prefix, err := netip.ParsePrefix(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid cidr %q", ErrInvalidRange, raw)
	}
	if !prefix.Addr().Is4() {
		return nil, fmt.Errorf("%w: only IPv4 cidr is supported", ErrInvalidRange)
	}

	base := prefix.Masked().Addr()
	limit := hostCountForPrefix(prefix)
	if limit > maxHosts {
		return nil, fmt.Errorf("%w: host count %d exceeds max_hosts=%d", ErrInvalidRange, limit, maxHosts)
	}

	addrs := make([]netip.Addr, 0, limit)
	cur := base
	for i := 0; i < limit; i++ {
		if !isAllowedAddr(cur, privateOnly) {
			return nil, fmt.Errorf("%w: cidr contains non-private ip %s", ErrInvalidRange, cur)
		}
		addrs = append(addrs, cur)
		next := cur.Next()
		if !next.IsValid() {
			break
		}
		cur = next
	}
	return addrs, nil
}

func expandRange(raw string, maxHosts int, privateOnly bool) ([]netip.Addr, error) {
	parts := strings.Split(raw, "-")
	if len(parts) != 2 {
		return nil, fmt.Errorf("%w: invalid range syntax", ErrInvalidRange)
	}
	start, err := netip.ParseAddr(strings.TrimSpace(parts[0]))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid start ip", ErrInvalidRange)
	}
	end, err := netip.ParseAddr(strings.TrimSpace(parts[1]))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid end ip", ErrInvalidRange)
	}
	if !start.Is4() || !end.Is4() {
		return nil, fmt.Errorf("%w: only IPv4 ranges are supported", ErrInvalidRange)
	}
	startU := IPv4ToUint32(start)
	endU := IPv4ToUint32(end)
	if endU < startU {
		return nil, fmt.Errorf("%w: end ip must be >= start ip", ErrInvalidRange)
	}
	count := int(endU-startU) + 1
	if count > maxHosts {
		return nil, fmt.Errorf("%w: host count %d exceeds max_hosts=%d", ErrInvalidRange, count, maxHosts)
	}

	out := make([]netip.Addr, 0, count)
	for v := startU; v <= endU; v++ {
		addr := Uint32ToIPv4(v)
		if !isAllowedAddr(addr, privateOnly) {
			return nil, fmt.Errorf("%w: range contains non-private ip %s", ErrInvalidRange, addr)
		}
		out = append(out, addr)
		if v == endU {
			break
		}
	}
	return out, nil
}

func hostCountForPrefix(p netip.Prefix) int {
	if !p.Addr().Is4() {
		return 0
	}
	bits := 32 - p.Bits()
	if bits <= 0 {
		return 1
	}
	maxInt := int(^uint(0) >> 1)
	if bits >= 63 {
		return maxInt
	}
	count := uint64(1) << uint(bits)
	if count > uint64(maxInt) {
		return maxInt
	}
	return int(count)
}

func isAllowedAddr(a netip.Addr, privateOnly bool) bool {
	if !privateOnly {
		return true
	}
	return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast()
}

func IPv4ToUint32(a netip.Addr) uint32 {
	b := a.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func Uint32ToIPv4(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{
		byte(v >> 24),
		byte(v >> 16),
		byte(v >> 8),
		byte(v),
	})
}
