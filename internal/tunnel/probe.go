package tunnel

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

const (
	probeInterval = 2 * time.Second
	probeTimeout  = 2 * time.Second
	probeWindow   = 30
	// After a lost echo the next one goes out this soon, so a dead tunnel is known in three to
	// five seconds, not eight, while one that only paused for a moment is still given its chance.
	probeAgain = time.Second
)

// patience is how long to wait for an echo: four times what the path usually takes, a second at
// least, and the full timeout for a path that has not answered lately.
func patience(rtt time.Duration) time.Duration {
	if rtt <= 0 {
		return probeTimeout
	}
	return min(max(4*rtt, probeAgain), probeTimeout)
}

// result is one echo: its round trip, or lost.
type result struct {
	rtt  time.Duration
	lost bool
}

// window holds the last echoes of one tunnel; replies past the timeout count as lost.
type window struct {
	mu      sync.Mutex
	results []result
	// answered stays set once any echo came back, so a path that never answered can be told apart.
	answered bool
}

func (w *window) add(r result) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.results = append(w.results, r)
	w.answered = w.answered || !r.lost
	if len(w.results) > probeWindow {
		w.results = w.results[len(w.results)-probeWindow:]
	}
}

// samples are the round trips of the window in milliseconds, oldest first, -1 for a lost echo.
func (w *window) samples() []float64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]float64, len(w.results))
	for i, r := range w.results {
		out[i] = -1
		if !r.lost {
			out[i] = float64(r.rtt.Microseconds()) / 1000
		}
	}
	return out
}

func (w *window) everAnswered() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.answered
}

// lostInARow is how many echoes lost one after another make a path down.
const lostInARow = 3

// sinceOutage are the echoes after the last time the path was down, or all of them while it is down
// or never was: an outage that ended is not loss of the path that came back.
func (w *window) sinceOutage() []result {
	run := 0
	for i := len(w.results) - 1; i >= 0; i-- {
		if !w.results[i].lost {
			run = 0
			continue
		}
		if run++; run == lostInARow {
			back := i + run
			if back == len(w.results) {
				return w.results
			}
			return w.results[back:]
		}
	}
	return w.results
}

// summary returns the loss in percent and the mean round trip of the answered echoes since the last
// outage, and how many of the most recent echoes in a row were lost.
func (w *window) summary() (loss float64, rtt time.Duration, recentLost, total int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var lost int
	var sum time.Duration
	seen := w.sinceOutage()
	for _, r := range seen {
		if r.lost {
			lost++
			continue
		}
		sum += r.rtt
	}
	for i := len(w.results) - 1; i >= 0 && w.results[i].lost; i-- {
		recentLost++
	}
	total = len(seen)
	if total == 0 {
		return 0, 0, 0, 0
	}
	if answered := total - lost; answered > 0 {
		rtt = sum / time.Duration(answered)
	}
	return float64(lost) * 100 / float64(total), rtt, recentLost, total
}

// Protocols a tunnel's paths are probed with.
const (
	PathICMP = "icmp"
	PathTCP  = "tcp"
	PathUDP  = "udp"
)

// probeTarget is what one end measures: ICMP to the far tunnel address when there is an
// interface, and TCP and UDP echoes to the far end's health check for each protocol it carries.
type probeTarget struct {
	icmp     netip.Addr
	echo     netip.AddrPort
	tcp, udp bool
}

// pathProbe is the window of one protocol across a tunnel.
type pathProbe struct {
	proto  string
	window window
}

// prober measures every path of one tunnel until stopped, each on its own two-second beat.
type prober struct {
	target probeTarget
	paths  []*pathProbe
	cancel context.CancelFunc
	// moved is told when a path's state changes.
	moved func()
	wg    sync.WaitGroup
}

func startProber(target probeTarget, moved func()) *prober {
	ctx, cancel := context.WithCancel(context.Background())
	p := &prober{target: target, cancel: cancel, moved: moved}
	if target.icmp.IsValid() {
		p.run(ctx, PathICMP, func(seq int, wait time.Duration) result { return icmpEchoWithin(target.icmp, seq, wait) }, nil)
	}
	if target.tcp {
		p.run(ctx, PathTCP, func(seq int, wait time.Duration) result {
			ctx, cancel := context.WithTimeout(ctx, wait)
			defer cancel()
			return tcpEcho(ctx, target.echo, seq)
		}, nil)
	}
	if target.udp {
		u := &udpEcho{dst: target.echo}
		p.run(ctx, PathUDP, func(seq int, wait time.Duration) result {
			u.wait = wait
			return u.probe(seq)
		}, u.close)
	}
	return p
}

func (p *prober) run(ctx context.Context, proto string, probe func(seq int, wait time.Duration) result, done func()) {
	path := &pathProbe{proto: proto}
	p.paths = append(p.paths, path)
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		if done != nil {
			defer done()
		}
		next := time.NewTimer(0)
		defer next.Stop()
		for seq := 1; ; seq++ {
			select {
			case <-ctx.Done():
				return
			case <-next.C:
			}
			_, rtt, _, _ := path.window.summary()
			_, _, before := judge(&path.window)
			sent := time.Now()
			r := probe(seq, patience(rtt))
			if ctx.Err() != nil {
				return
			}
			path.window.add(r)
			if _, _, after := judge(&path.window); after != before {
				p.moved()
			}
			pause := probeInterval
			if r.lost {
				pause = probeAgain
			}
			next.Reset(max(0, time.Until(sent.Add(pause))))
		}
	}()
}

func (p *prober) stop() {
	p.cancel()
	p.wg.Wait()
}

// probePayload is one echo's question; the answer must carry it back unchanged.
func probePayload(seq int) []byte { return []byte("manifold-health " + strconv.Itoa(seq) + "\n") }

// tcpEcho opens a connection for each echo, as a user's connection is opened through the
// tunnel, and times the answer from the moment the question is sent.
func tcpEcho(ctx context.Context, dst netip.AddrPort, seq int) result {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", dst.String())
	if err != nil {
		return result{lost: true}
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	question := probePayload(seq)
	sent := time.Now()
	if _, err := conn.Write(question); err != nil {
		return result{lost: true}
	}
	var got []byte
	buf := make([]byte, echoMaxBytes)
	for len(got) < echoMaxBytes {
		n, err := conn.Read(buf)
		got = append(got, buf[:n]...)
		if bytes.Contains(got, question) {
			return result{rtt: time.Since(sent)}
		}
		if err != nil {
			break
		}
	}
	return result{lost: true}
}

// udpEcho keeps one socket, so a reverse tunnel carries the echoes as one flow rather than a
// new flow, holding a pooled connection for a minute, every two seconds.
type udpEcho struct {
	dst  netip.AddrPort
	conn *net.UDPConn
	// wait is how long an answer may take, probeTimeout when zero.
	wait time.Duration
}

func (u *udpEcho) probe(seq int) result {
	if u.conn == nil {
		c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(u.dst))
		if err != nil {
			return result{lost: true}
		}
		u.conn = c
	}
	question := probePayload(seq)
	sent := time.Now()
	if _, err := u.conn.Write(question); err != nil {
		u.close()
		return result{lost: true}
	}
	wait := u.wait
	if wait == 0 {
		wait = probeTimeout
	}
	_ = u.conn.SetReadDeadline(sent.Add(wait))
	buf := make([]byte, echoMaxBytes)
	for {
		n, err := u.conn.Read(buf)
		var timeout net.Error
		switch {
		case errors.As(err, &timeout) && timeout.Timeout():
			u.reroute()
			return result{lost: true}
		case err != nil:
			u.close()
			return result{lost: true}
		case bytes.Equal(buf[:n], question):
			return result{rtt: time.Since(sent)}
		}
	}
}

// reroute replaces a socket opened before the tunnel's interface was there: it keeps the source
// address of the default route, to which no answer comes back through the tunnel.
func (u *udpEcho) reroute() {
	c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(u.dst))
	if err != nil {
		return
	}
	if c.LocalAddr().(*net.UDPAddr).IP.Equal(u.conn.LocalAddr().(*net.UDPAddr).IP) {
		_ = c.Close()
		return
	}
	u.close()
	u.conn = c
}

func (u *udpEcho) close() {
	if u.conn != nil {
		_ = u.conn.Close()
		u.conn = nil
	}
}

// listen prefers the unprivileged ICMP socket and falls back to a raw one.
func listen(target netip.Addr) (*icmp.PacketConn, bool, error) {
	network, raw, wildcard := "udp4", "ip4:icmp", "0.0.0.0"
	if target.Is6() {
		network, raw, wildcard = "udp6", "ip6:ipv6-icmp", "::"
	}
	if c, err := icmp.ListenPacket(network, wildcard); err == nil {
		return c, true, nil
	}
	c, err := icmp.ListenPacket(raw, wildcard)
	return c, false, err
}

// icmpEcho sends one ICMP echo to target and waits for its reply.
func icmpEcho(target netip.Addr, seq int) result {
	return icmpEchoWithin(target, seq, probeTimeout)
}

func icmpEchoWithin(target netip.Addr, seq int, wait time.Duration) result {
	conn, datagram, err := listen(target)
	if err != nil {
		return result{lost: true}
	}
	defer conn.Close()
	id := os.Getpid() & 0xffff
	var kind icmp.Type = ipv4.ICMPTypeEcho
	reply, proto := icmp.Type(ipv4.ICMPTypeEchoReply), 1
	if target.Is6() {
		kind, reply, proto = ipv6.ICMPTypeEchoRequest, ipv6.ICMPTypeEchoReply, 58
	}
	msg := icmp.Message{Type: kind, Body: &icmp.Echo{ID: id, Seq: seq & 0xffff, Data: []byte("manifold-tunnel")}}
	wire, err := msg.Marshal(nil)
	if err != nil {
		return result{lost: true}
	}
	var dst net.Addr = &net.IPAddr{IP: target.AsSlice()}
	if datagram {
		dst = &net.UDPAddr{IP: target.AsSlice()}
	}
	sent := time.Now()
	if _, err := conn.WriteTo(wire, dst); err != nil {
		return result{lost: true}
	}
	buf := make([]byte, 1500)
	_ = conn.SetReadDeadline(sent.Add(wait))
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return result{lost: true}
		}
		parsed, err := icmp.ParseMessage(proto, buf[:n])
		if err != nil || parsed.Type != reply {
			continue
		}
		echo, ok := parsed.Body.(*icmp.Echo)
		if !ok || echo.Seq != seq&0xffff || (!datagram && echo.ID != id) || !sameHost(from, target) {
			continue
		}
		return result{rtt: time.Since(sent)}
	}
}

func sameHost(from net.Addr, target netip.Addr) bool {
	var ip net.IP
	switch a := from.(type) {
	case *net.UDPAddr:
		ip = a.IP
	case *net.IPAddr:
		ip = a.IP
	}
	got, ok := netip.AddrFromSlice(ip)
	return ok && got.Unmap() == target.Unmap()
}
