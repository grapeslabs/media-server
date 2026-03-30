package cameradiscovery

import (
	"context"
	"fmt"
	"net"
	"sort"
	"time"
)

func scanOpenPorts(ctx context.Context, ip string, ports []int, timeout time.Duration) []int {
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
		addr := net.JoinHostPort(ip, intToKey(p))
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

func hasPort(openPorts []int, target int) bool {
	for _, p := range openPorts {
		if p == target {
			return true
		}
	}
	return false
}

func pickPrimaryPort(openPorts []int) int {
	priority := []int{554, 8554, 80, 443, 8080, 8000}
	for _, p := range priority {
		if hasPort(openPorts, p) {
			return p
		}
	}
	if len(openPorts) == 0 {
		return 0
	}
	return openPorts[0]
}

func formatAddr(ip string, port int) string {
	return fmt.Sprintf("%s:%d", ip, port)
}
