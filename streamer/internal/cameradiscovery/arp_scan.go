package cameradiscovery

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"
)

func arpScanHosts(ctx context.Context, hosts []netip.Addr, timeout time.Duration) map[string]string {
	out := make(map[string]string)
	if len(hosts) == 0 {
		return out
	}
	if timeout <= 0 {
		timeout = 400 * time.Millisecond
	}

	workCh := make(chan string, len(hosts))
	workers := 64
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
			for ip := range workCh {
				if ip == "" {
					continue
				}
				triggerARP(ctx, ip, timeout)
			}
		}()
	}

	for _, host := range hosts {
		if !host.IsValid() || !host.Is4() {
			continue
		}
		workCh <- host.String()
	}
	close(workCh)
	wg.Wait()

	wait := timeout / 2
	if wait < 150*time.Millisecond {
		wait = 150 * time.Millisecond
	}
	if wait > 700*time.Millisecond {
		wait = 700 * time.Millisecond
	}
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}

	table := readProcARPTable()
	if len(table) == 0 {
		return out
	}
	for _, host := range hosts {
		if !host.IsValid() || !host.Is4() {
			continue
		}
		ip := host.String()
		if mac := table[ip]; mac != "" {
			out[ip] = mac
		}
	}
	return out
}

func triggerARP(ctx context.Context, ip string, timeout time.Duration) {
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "udp4", net.JoinHostPort(ip, "9"))
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(timeout))
	_, _ = conn.Write([]byte{0})
}
