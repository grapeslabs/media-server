package netutil

import (
	"context"
	"fmt"
	"net"
	"sort"
	"time"
)

func ScanOpenPorts(ctx context.Context, ip string, ports []int, timeout time.Duration) []int {
	if timeout <= 0 {
		timeout = 600 * time.Millisecond
	}
	if len(ports) == 0 {
		return nil
	}
	out := make([]int, 0, len(ports))
	for _, p := range ports {
		if ctx.Err() != nil {
			return out
		}
		addr := net.JoinHostPort(ip, IntToKey(p))
		conn, err := net.DialTimeout("tcp", addr, timeout)
		if err != nil {
			continue
		}
		_ = conn.Close()
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}

func HasPort(openPorts []int, target int) bool {
	for _, p := range openPorts {
		if p == target {
			return true
		}
	}
	return false
}

func PickPrimaryPort(openPorts []int) int {
	priority := []int{554, 8554, 80, 443, 8080, 8000}
	for _, p := range priority {
		if HasPort(openPorts, p) {
			return p
		}
	}
	if len(openPorts) == 0 {
		return 0
	}
	return openPorts[0]
}

func FormatAddr(ip string, port int) string {
	return fmt.Sprintf("%s:%d", ip, port)
}

func IntToKey(v int) string {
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
