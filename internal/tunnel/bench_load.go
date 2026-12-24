package tunnel

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// BenchHostLoad is what a server does beside the test: traffic on the interface that leads
// to the other server, and its processor. Both take away from whatever is measured then.
type BenchHostLoad struct {
	RxMbps float64 `json:"rxMbps" example:"12.4"`
	TxMbps float64 `json:"txMbps" example:"80.1"`
	CPU    float64 `json:"cpu" example:"35"`
}

func routeDevice(remote string) string {
	out, err := host.run("ip", "route", "get", remote)
	if err != nil {
		return ""
	}
	f := strings.Fields(out)
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "dev" {
			return f[i+1]
		}
	}
	return ""
}

// cpuTicks reads the processor's busy and total time since the host started.
func cpuTicks() (busy, total uint64) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0
	}
	line, _, _ := strings.Cut(string(raw), "\n")
	for i, field := range strings.Fields(line) {
		// cpu user nice system idle iowait irq softirq steal guest guest_nice
		if i == 0 || i > 8 {
			continue
		}
		v, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return 0, 0
		}
		total += v
		if i != 4 && i != 5 {
			busy += v
		}
	}
	return busy, total
}

// SampleHostLoad watches this server for a moment while the test itself is quiet.
func SampleHostLoad(ctx context.Context, remote string, window time.Duration) BenchHostLoad {
	if h, _, err := net.SplitHostPort(remote); err == nil {
		remote = h
	}
	dev := routeDevice(remote)
	var rx0, tx0 uint64
	if dev != "" {
		rx0, tx0 = interfaceBytes(dev)
	}
	busy0, total0 := cpuTicks()
	start := time.Now()
	select {
	case <-ctx.Done():
		return BenchHostLoad{}
	case <-time.After(min(max(window, 500*time.Millisecond), 5*time.Second)):
	}
	var l BenchHostLoad
	if dev != "" {
		rx, tx := interfaceBytes(dev)
		if rx >= rx0 && tx >= tx0 {
			took := time.Since(start)
			l.RxMbps, l.TxMbps = mbps(int64(rx-rx0), took), mbps(int64(tx-tx0), took)
		}
	}
	if busy, total := cpuTicks(); total > total0 && busy >= busy0 {
		l.CPU = round1(100 * float64(busy-busy0) / float64(total-total0))
	}
	return l
}
