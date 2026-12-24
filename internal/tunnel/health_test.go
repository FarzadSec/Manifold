package tunnel

import (
	"context"
	"math"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// A tunnel whose TCP fails while UDP crosses was judged by ICMP or the control channel alone;
// now each protocol is reported, and the end is up on the one that works.
func TestEachProtocolIsJudgedOnItsOwn(t *testing.T) {
	icmp := probed(PathICMP, true, 30*time.Millisecond)
	tcp := probed(PathTCP, false, 0)
	udp := probed(PathUDP, true, 42*time.Millisecond)
	paths, best, silent := judgePaths([]*pathProbe{icmp, tcp, udp})
	got := map[string]string{}
	for _, p := range paths {
		got[p.Proto] = p.State
	}
	if got[PathICMP] != StateUp || got[PathTCP] != StateDown || got[PathUDP] != StateUp {
		t.Fatalf("path states %v", got)
	}
	if best.Proto != PathICMP || best.State != StateUp || best.LatencyMs != 30 {
		t.Fatalf("best path %+v, want ICMP at 30 ms", best)
	}
	if len(silent) != 1 || silent[0] != "TCP" {
		t.Fatalf("TCP never answered while the others did, silent = %v", silent)
	}
	if paths[1].Samples[0] != -1 || paths[2].Samples[0] != 42 {
		t.Fatalf("samples %v %v", paths[1].Samples, paths[2].Samples)
	}

	_, best, _ = judgePaths([]*pathProbe{probed(PathTCP, false, 0), probed(PathUDP, true, 900*time.Millisecond)})
	if best.Proto != PathUDP || best.State != StateDegraded {
		t.Fatalf("a slow UDP beside a dead TCP: %+v, want UDP degraded", best)
	}
}

// A reverse relay end said up as long as BackPack's control channel was; what crosses the health
// forward decides now, and an end that never got an answer is not called up.
func TestReverseRelayEndIsJudgedByWhatCrossesIt(t *testing.T) {
	st := reverseHealth(TunnelStatus{}, fakeProber(probeTarget{}, probed(PathTCP, false, 0), probed(PathUDP, true, 50*time.Millisecond)))
	if st.State != StateUp || st.LatencyMs != 50 || len(st.Paths) != 2 || !strings.Contains(st.Error, "TCP probes get no answer") {
		t.Fatalf("UDP crosses, TCP does not: %+v", st)
	}
	st = reverseHealth(TunnelStatus{}, fakeProber(probeTarget{}, probed(PathTCP, false, 0)))
	if st.State != StateDegraded || !strings.Contains(st.Error, "older panel") {
		t.Fatalf("nothing ever crossed: %+v", st)
	}
	down := probed(PathTCP, true, 10*time.Millisecond)
	for range probeWindow {
		down.window.add(result{lost: true})
	}
	if st = reverseHealth(TunnelStatus{}, fakeProber(probeTarget{}, down)); st.State != StateDown {
		t.Fatalf("a path that answered and stopped: %+v", st)
	}
	if st = reverseHealth(TunnelStatus{}, nil); st.State != StateUp || st.Paths != nil {
		t.Fatalf("a client end goes by its control channel: %+v", st)
	}
}

// The relay end's BackPack carries the health check to the client end's echo on loopback, and its
// listener is bound to a loopback address of its own, never to a public one.
func TestReverseRelayConfigCarriesTheHealthForward(t *testing.T) {
	relay := normalized(t, Tunnel{ID: 5, Name: "r", Kind: KindReverse, Role: RoleServer, Settings: TunnelSettings{
		Transport: "tcpmux", Port: 8443, Token: "0123456789abcdef0123", Forwards: []PortForward{{Listen: "443"}},
	}})
	m := newManager(t.TempDir(), func() string { return "" })
	text := m.configFor(&entry{t: relay, grouped: extraPorts{mappings: []string{"169.254.64.5:8443=127.0.0.1:2096"}, udp: true}})
	for _, want := range []string{
		`ports = ["443=127.0.0.1:443", "127.77.0.5:61990=127.0.0.1:61990", "169.254.64.5:8443=127.0.0.1:2096"]`,
		"accept_udp = true",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("config lacks %q:\n%s", want, text)
		}
	}
	client := Mirror(relay, "203.0.113.10")
	client.ID = 9
	if text := m.configFor(&entry{t: client}); strings.Contains(text, "61990") {
		t.Fatalf("the client end has no forward of its own:\n%s", text)
	}
	if tcp, udp := reverseCarries(relay, extraPorts{}); !tcp || udp {
		t.Fatalf("a TCP-only relay end carries tcp=%v udp=%v", tcp, udp)
	}
	relay.Settings.Transport = "udp"
	if tcp, udp := reverseCarries(relay, extraPorts{}); tcp || !udp {
		t.Fatalf("BackPack's udp transport forwards UDP only, got tcp=%v udp=%v", tcp, udp)
	}
}

func hostAddr(t *testing.T) netip.Addr {
	t.Helper()
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && !p.Addr().IsLoopback() {
			return p.Addr()
		}
	}
	t.Skip("this host has no IPv4 address but loopback")
	return netip.Addr{}
}

func freeHealthPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// The echo must never reflect for the internet: it answers loopback and the tunnel subnets it
// is given, and a source outside them gets no TCP or UDP answer, even on an address it binds.
func TestEchoAnswersOnlyLoopbackAndTunnelSources(t *testing.T) {
	addr := hostAddr(t)
	port := freeHealthPort(t)
	r := newEchoResponder(port)
	t.Cleanup(r.close)
	loopback := netip.MustParseAddr("127.0.0.1")
	r.serve([]netip.Addr{loopback, addr}, []netip.Prefix{netip.MustParsePrefix("10.80.0.0/30")})
	ctx := context.Background()

	if res := tcpEcho(ctx, netip.AddrPortFrom(loopback, uint16(port)), 1); res.lost {
		t.Fatal("no TCP answer on loopback")
	}
	u := &udpEcho{dst: netip.AddrPortFrom(loopback, uint16(port))}
	if res := u.probe(1); res.lost {
		t.Fatal("no UDP answer on loopback")
	}
	u.close()
	outside := netip.AddrPortFrom(addr, uint16(port))
	if res := tcpEcho(ctx, outside, 2); !res.lost {
		t.Fatalf("answered TCP from %s, which is neither loopback nor a tunnel", addr)
	}
	u = &udpEcho{dst: outside}
	if res := u.probe(2); !res.lost {
		t.Fatalf("answered UDP from %s, which is neither loopback nor a tunnel", addr)
	}
	u.close()

	r.serve([]netip.Addr{addr}, []netip.Prefix{netip.PrefixFrom(addr, 32)})
	if res := tcpEcho(ctx, outside, 3); res.lost {
		t.Fatal("no answer to a source inside a tunnel subnet")
	}
	if res := tcpEcho(ctx, netip.AddrPortFrom(loopback, uint16(port)), 4); !res.lost {
		t.Fatal("still answering on an address it was told to leave")
	}
}

// A probe starts before BackPack has made the interface, so its socket took the default route's address
// and every answer to it was lost: a new layer 3 tunnel said UDP was dead for as long as the panel ran.
func TestUDPEchoFollowsTheRouteOnceTheTunnelIsThere(t *testing.T) {
	loopback := netip.MustParseAddr("127.0.0.1")
	port := freeHealthPort(t)
	r := newEchoResponder(port)
	t.Cleanup(r.close)
	r.serve([]netip.Addr{loopback}, nil)
	dst := netip.AddrPortFrom(loopback, uint16(port))
	before, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2)})
	if err != nil {
		t.Fatal(err)
	}
	silent := *net.UDPAddrFromAddrPort(dst)
	silent.Port = before.LocalAddr().(*net.UDPAddr).Port
	stale, err := net.DialUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 3)}, &silent)
	if err != nil {
		t.Fatal(err)
	}
	_ = before.Close()
	_ = stale
	u := &udpEcho{dst: dst, conn: stale}
	defer u.close()
	if res := u.probe(1); !res.lost {
		t.Fatal("the socket that answers nowhere was answered; the test proves nothing")
	}
	if res := u.probe(2); res.lost {
		t.Fatal("the probe kept the socket it opened before the tunnel was there")
	}
}

// BackPack puts a PROXY protocol header before what it carries when the tunnel asks for one;
// the echo sends it back too, and the probe still finds its own question in the answer.
func TestTCPEchoSeesItsQuestionBehindAProxyHeader(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 64)
		n, _ := c.Read(buf)
		_, _ = c.Write(append([]byte("\r\n\r\n\x00\r\nQUIT\n\x21\x11\x00\x0c0123456789ab"), buf[:n]...))
	}()
	dst, _ := netip.ParseAddrPort(l.Addr().String())
	if res := tcpEcho(context.Background(), dst, 7); res.lost {
		t.Fatal("the answer behind a PROXY header was not recognised")
	}
}

func TestEchoRateIsCapped(t *testing.T) {
	var b tokenBucket
	now := time.Now()
	taken := 0
	for range 3 * echoRate {
		if b.take(now) {
			taken++
		}
	}
	if taken != echoRate {
		t.Fatalf("%d answers in one instant, want %d", taken, echoRate)
	}
	if !b.take(now.Add(time.Second / echoRate)) {
		t.Fatal("the bucket did not refill")
	}
}

// A tunnel back from an outage of seconds counted as degraded until the lost echoes left the window, most of a minute
// later; one echo lost of the first four made a new one degraded.
func TestAnOutageThatEndedIsNotLoss(t *testing.T) {
	window := func(echoes string) *window {
		w := &window{}
		for _, c := range echoes {
			w.add(result{rtt: 40 * time.Millisecond, lost: c == 'x'})
		}
		return w
	}
	for _, tc := range []struct {
		name, echoes, state string
		loss                float64
	}{
		{"back after an outage", "........xxxxxx.", StateUp, 0},
		{"back twice", "...xxx..xxxx...", StateUp, 0},
		{"down now", ".........xxx", StateDown, 25},
		{"down again after it came back", "...xxx..xxx", StateDown, 54.5},
		{"one lost of the first four", "...x", StateUp, 25},
		{"two lost before any answered", "xx", StateConnecting, 100},
		{"three lost before any answered", "xxx", StateDown, 100},
		{"lossy without an outage", "..x.xx.x..xx", StateDegraded, 50},
		{"lossy since it came back", "xxxx.x.xx.xx.", StateDegraded, 55.6},
	} {
		loss, _, state := judge(window(tc.echoes))
		if state != tc.state || math.Abs(loss-tc.loss) > 0.05 {
			t.Errorf("%s: %s with %.1f %% lost, want %s with %.1f %%", tc.name, state, loss, tc.state, tc.loss)
		}
	}
}

func TestPatienceFollowsThePath(t *testing.T) {
	for rtt, want := range map[time.Duration]time.Duration{0: 2 * time.Second, 40 * time.Millisecond: time.Second, 400 * time.Millisecond: 1600 * time.Millisecond, 900 * time.Millisecond: 2 * time.Second} {
		if got := patience(rtt); got != want {
			t.Errorf("a path of %s is given %s, want %s", rtt, got, want)
		}
	}
}
