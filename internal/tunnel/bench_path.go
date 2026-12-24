package tunnel

import (
	"cmp"
	"context"
	"math"
	"net"
	"net/netip"
	"strconv"
	"time"
)

// BenchPath is the path between the two servers without any tunnel, as a plain TCP and a
// plain UDP conversation from the relay to the origin see it.
type BenchPath struct {
	TCP bool `json:"tcp" example:"true"`
	UDP bool `json:"udp" example:"true"`
	// Loss is of paced UDP datagrams, in percent; of ICMP echoes when UDP does not cross.
	Loss      float64 `json:"loss" example:"0.4"`
	LatencyMs float64 `json:"latencyMs" example:"78.2"`
	JitterMs  float64 `json:"jitterMs" example:"1.1"`
	// MTU is the largest packet that crosses whole both ways; 0 when it could not be found.
	MTU int `json:"mtu" example:"1500"`
	// One stream alone each way, then several downloads at once.
	DownMbps    float64   `json:"downMbps" example:"48.5"`
	UpMbps      float64   `json:"upMbps" example:"51.2"`
	SumDownMbps float64   `json:"sumDownMbps" example:"190.3"`
	Streams     int       `json:"streams" example:"4"`
	Hold        BenchHold `json:"hold"`
	Bytes       int64     `json:"bytes" example:"52428800"`
	Error       string    `json:"error,omitempty" example:""`
}

// benchPathGap spaces the packets the path's loss is read from: enough of them that a path
// losing one in a hundred is not taken for a clean one.
const benchPathGap = 10 * time.Millisecond

// ProbeBenchPath looks at the path itself from the relay: what crosses it, the largest
// packet, one stream against several, and whether a flow lasts.
func ProbeBenchPath(ctx context.Context, p BenchPlan, phase func(string)) BenchPath {
	phase = orSilent(phase)
	p = p.withDefaults()
	out := BenchPath{Streams: max(p.Streams, 4)}
	phase(BenchPhaseSetup)
	_, tcpErr, udpErr := waitEither(ctx, p)
	out.TCP, out.UDP = tcpErr == nil, udpErr == nil
	if !out.TCP && !out.UDP {
		out.Error = tcpErr.Error()
		return out
	}
	phase(BenchPhaseLatency)
	if out.UDP {
		rtts, lost := udpPings(ctx, p, p.UDPPings, benchPathGap)
		out.Loss = math.Round(float64(lost)*1000/float64(p.UDPPings)) / 10
		if len(rtts) > 0 {
			out.LatencyMs, out.JitterMs = rttStats(rtts)
		}
		phase(BenchPhaseMTU)
		out.MTU = probePacketMTU(ctx, p.Dial, p.Key, benchFullMTU)
	} else {
		if rtts, _ := benchPingSeries(ctx, p, p.Pings, 40*time.Millisecond); len(rtts) > 0 {
			out.LatencyMs, out.JitterMs = rttStats(rtts)
		}
		if host, _, err := net.SplitHostPort(p.Dial); err == nil {
			if target, err := netip.ParseAddr(host); err == nil {
				// A host that answers no ping at all says nothing about the path's loss.
				if loss := icmpBurstLoss(target, p.UDPPings, benchPathGap, time.Second); loss >= 0 && loss < 100 {
					out.Loss = loss
				}
			}
		}
	}
	if !out.TCP {
		return out
	}
	phase(BenchPhaseDownload)
	down, _ := oneDownload(ctx, p)
	out.DownMbps = down.settled(p.Phase)
	phase(BenchPhaseUpload)
	n, up, _ := oneUpload(ctx, p)
	out.UpMbps = up
	phase(BenchPhaseLoad)
	var sum rateMeter
	benchDownloads(ctx, p, out.Streams, &sum)
	out.SumDownMbps = sum.settled(p.Phase)
	out.Bytes = down.total + n + sum.total
	if early, late, fell := down.fell(p.Phase); fell {
		// Held at the pace it was slowed to, the flow would last and look healthy.
		out.Hold = BenchHold{State: BenchHoldSlowed, Seconds: round1(p.Phase.Seconds()), Bytes: down.total, StartMbps: round2(early), EndMbps: late}
		return out
	}
	if carried := cmp.Or(out.DownMbps, out.SumDownMbps/float64(out.Streams)); p.Hold > 0 && carried > 0 {
		p.Rate = HoldRate(carried, p.Hold, p.HoldCap)
		out.Hold = Sustain(ctx, p, phase)
		out.Bytes += out.Hold.Bytes
	}
	return out
}

// probePacketMTU is the largest IP packet, up to most, that crosses to the origin's test
// port and back without being cut up; 0 when none does.
func probePacketMTU(ctx context.Context, addr string, key []byte, most int) int {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	head := 28
	if a, err := netip.ParseAddr(host); err == nil && a.Is6() {
		head = 48
	}
	wait := 400 * time.Millisecond
	fits := func(size int) bool {
		for range 3 {
			if ctx.Err() != nil {
				return false
			}
			c, err := dialUDP(ctx, addr)
			if err != nil {
				return false
			}
			dontFragment(c)
			body := make([]byte, max(size-head-udpHead-udpMACLen, 0))
			start := time.Now()
			ok := udpEchoOnce(c, udpRequest(key, udpOpEcho, randomFlow(), 0, body), wait)
			_ = c.Close()
			if ok {
				wait = min(max(wait, 4*time.Since(start)), 1500*time.Millisecond)
				return true
			}
		}
		return false
	}
	least := 1200
	if most <= least || !fits(least) {
		return 0
	}
	if fits(most) {
		return most
	}
	low, high := least, most
	for high-low > 2 {
		if mid := (low + high) / 2; fits(mid) {
			low = mid
		} else {
			high = mid
		}
	}
	return low
}

// udpEchoOnce sends one request and waits for the very same bytes back.
func udpEchoOnce(c *net.UDPConn, req []byte, wait time.Duration) bool {
	if _, err := c.Write(req); err != nil {
		return false
	}
	_, flow, _, _ := udpFields(req)
	_ = c.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, 2048)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return false
		}
		if op, f, _, ok := udpFields(buf[:n]); ok && op == udpOpEcho && f == flow && n == len(req) {
			return true
		}
	}
}

// deviceMTU is what an interface of this host carries now, 1500 when it cannot be read.
func deviceMTU(dev string) int {
	raw, err := host.read(sysNet(dev, "mtu"))
	if mtu, convErr := strconv.Atoi(raw); err == nil && convErr == nil && mtu >= benchMinMTU {
		return min(mtu, 1500)
	}
	return 1500
}
