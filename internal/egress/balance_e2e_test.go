//go:build linux

package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// balanceNet is a client with many addresses, a relay and two origins in a line of namespaces; the veth pairs
// mfb1 and mfb2 stand in for the tunnels' devices.
const (
	balUser  = "fbeuser"
	balRelay = "fberelay"
)

func balOrigin(n int) string { return fmt.Sprintf("fbeorigin%d", n) }

func balTarget(n int) Target {
	return Target{Device: fmt.Sprintf("mfb%d", n), Addr: netip.MustParseAddr(fmt.Sprintf("10.80.%d.2", n))}
}

func needEgressE2E(t *testing.T) {
	t.Helper()
	if os.Getenv("XUI_EGRESS_E2E") == "" {
		t.Skip("set XUI_EGRESS_E2E=1 and run as root to forward through real namespaces")
	}
	if os.Geteuid() != 0 {
		t.Fatal("XUI_EGRESS_E2E is set but the test is not running as root")
	}
}

func balanceNet(t *testing.T, clients int) *arrivals {
	t.Helper()
	names := []string{balUser, balRelay, balOrigin(1), balOrigin(2)}
	drop := func() {
		for _, ns := range names {
			_ = exec.CommandContext(context.Background(), "ip", "netns", "del", ns).Run()
		}
	}
	drop()
	t.Cleanup(drop)
	for _, ns := range names {
		sh(t, "ip", "netns", "add", ns)
		sh(t, "ip", "-n", ns, "link", "set", "lo", "up")
	}
	pair := func(b, devA, addrA, addrB string) {
		sh(t, "ip", "link", "add", "fbetmpa", "netns", balRelay, "type", "veth", "peer", "name", "fbetmpb", "netns", b)
		sh(t, "ip", "-n", balRelay, "link", "set", "fbetmpa", "name", devA, "up")
		sh(t, "ip", "-n", b, "link", "set", "fbetmpb", "name", "eth0", "up")
		sh(t, "ip", "-n", balRelay, "addr", "add", addrA, "dev", devA)
		sh(t, "ip", "-n", b, "addr", "add", addrB, "dev", "eth0")
	}
	pair(balUser, "wan0", "10.92.0.1/16", "10.92.0.2/16")
	pair(balOrigin(1), "mfb1", "10.80.1.1/30", "10.80.1.2/30")
	pair(balOrigin(2), "mfb2", "10.80.2.1/30", "10.80.2.2/30")
	sh(t, "ip", "-n", balUser, "route", "add", "default", "via", "10.92.0.1")
	var batch strings.Builder
	for i := range clients {
		fmt.Fprintf(&batch, "addr add %s/16 dev eth0\n", balClient(i))
	}
	cmd := exec.CommandContext(context.Background(), "ip", "-n", balUser, "-batch", "-")
	cmd.Stdin = strings.NewReader(batch.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("client addresses: %v\n%s", err, out)
	}
	prev := host
	host = nsSystem{ns: balRelay}
	t.Cleanup(func() { host = prev })
	return &arrivals{at: map[string]int{}}
}

func balClient(i int) string { return fmt.Sprintf("10.92.%d.%d", 1+i/250, 1+i%250) }

// arrivals remembers which origin each question reached, by the text of the question.
type arrivals struct {
	mu sync.Mutex
	at map[string]int
	// asked is how many questions were sent: each has a source port of its own, below the kernel's range.
	asked int
}

func (a *arrivals) put(q string, origin int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.at[q] = origin
}

func (a *arrivals) of(q string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.at[q]
}

// answerUDP has origin n take questions on the ports and send back its own number.
func (a *arrivals) answerUDP(t *testing.T, n int, ports ...int) {
	t.Helper()
	for _, port := range ports {
		var c *net.UDPConn
		inNamespace(t, balOrigin(n), func() {
			var err error
			if c, err = net.ListenUDP("udp4", &net.UDPAddr{Port: port}); err != nil {
				t.Error(err)
			}
		})
		if c == nil {
			t.FailNow()
		}
		t.Cleanup(func() { _ = c.Close() })
		go func() {
			buf := make([]byte, 256)
			for {
				k, from, err := c.ReadFromUDP(buf)
				if errors.Is(err, net.ErrClosed) {
					return
				}
				if err != nil {
					continue
				}
				a.put(string(buf[:k]), n)
				_, _ = c.WriteToUDP([]byte{byte('0' + n)}, from)
			}
		}()
	}
}

// askUDP sends one datagram from each client address to the relay's port and returns the origin each reached.
func (a *arrivals) askUDP(t *testing.T, tag string, clients, port int) []int {
	t.Helper()
	key := func(i int) string { return fmt.Sprintf("%s %s %d", tag, balClient(i), port) }
	inNamespace(t, balUser, func() {
		for i := range clients {
			// A port a client had before is, to conntrack, the old connection, which stays where it is.
			from := &net.UDPAddr{IP: net.ParseIP(balClient(i)), Port: 10000 + a.asked}
			a.asked++
			c, err := net.DialUDP("udp4", from, &net.UDPAddr{IP: net.IPv4(10, 92, 0, 1), Port: port})
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = c.Write([]byte(key(i)))
			_ = c.Close()
			if i%50 == 49 {
				// One origin may get every question: more at once than its socket holds would be lost there.
				time.Sleep(2 * time.Millisecond)
			}
		}
	})
	got := make([]int, clients)
	deadline := time.Now().Add(3 * time.Second)
	for i := range got {
		for {
			if got[i] = a.of(key(i)); got[i] != 0 || time.Now().After(deadline) {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	return got
}

func differ(a, b []int) (n int) {
	for i := range a {
		if a[i] != b[i] {
			n++
		}
	}
	return n
}

// balanced is a set over the two origins that gives each protocol of the rules the same shares.
func balanced(rules []PortForward, sticky bool, shares ...Share) Balance {
	picks := map[string][]Share{}
	for _, r := range rules {
		picks[r.Proto] = shares
	}
	return Balance{
		Owner: "tg1", Members: []Member{{1, balTarget(1)}, {2, balTarget(2)}},
		Rules: rules, Picks: picks, Masquerade: true, Sticky: sticky,
	}
}

func mustApply(t *testing.T, b Balance) {
	t.Helper()
	if err := ApplyBalance(b); err != nil {
		t.Fatal(err)
	}
}

func udpPorts(ports ...int) (rules []PortForward) {
	for _, p := range ports {
		rules = append(rules, PortForward{Proto: "udp", Low: p, High: p, TargetLow: p})
	}
	return rules
}

func count(at []int, origin int) (n int) {
	for _, o := range at {
		if o == origin {
			n++
		}
	}
	return n
}

// The kernel seeds jhash at random for each rule that names no seed: 90 of 200 clients reached one origin with IKE
// on UDP 500 and the other with UDP 4500, and 84 of them moved when the same table was written again.
func TestRealStickyClientKeepsItsOriginAcrossPortsAndRewrites(t *testing.T) {
	needEgressE2E(t)
	const clients = 1000
	a := balanceNet(t, clients)
	for n := 1; n <= 2; n++ {
		a.answerUDP(t, n, 500, 4500)
	}
	rules := udpPorts(500, 4500)
	mustApply(t, balanced(rules, true, Share{1, 50}, Share{2, 50}))
	before := a.askUDP(t, "a", clients, 500)
	if n := count(before, 0); n > 0 {
		t.Fatalf("%d of %d clients reached no origin", n, clients)
	}
	if n := differ(before, a.askUDP(t, "a", clients, 4500)); n > 0 {
		t.Errorf("%d of %d clients reached another origin on 4500 than on 500", n, clients)
	}
	mustApply(t, balanced(rules, true, Share{1, 50}, Share{2, 50}))
	if n := differ(before, a.askUDP(t, "b", clients, 500)); n > 0 {
		t.Errorf("%d of %d clients moved when nothing changed", n, clients)
	}
	if n := count(before, 1); n < 440 || n > 560 {
		t.Errorf("origin 1 got %d of %d clients at equal weights", n, clients)
	}

	// Origin 1 goes from half to a quarter: only the quarter it gives up may move.
	mustApply(t, balanced(rules, true, Share{1, 25}, Share{2, 75}))
	quarter := a.askUDP(t, "c", clients, 500)
	if n := count(quarter, 1); n < 200 || n > 300 {
		t.Errorf("origin 1 got %d of %d clients at a weight of 25 %%", n, clients)
	}
	for i := range quarter {
		if quarter[i] == 1 && before[i] == 2 {
			t.Fatalf("client %d moved to the origin whose weight fell", i)
		}
	}
	mustApply(t, balanced(rules, true, Share{2, 100}))
	if n := count(a.askUDP(t, "d", clients, 500), 2); n != clients {
		t.Errorf("%d of %d clients are on the only origin left", n, clients)
	}
	mustApply(t, balanced(rules, true, Share{1, 50}, Share{2, 50}))
	if n := differ(before, a.askUDP(t, "e", clients, 500)); n > 0 {
		t.Errorf("%d of %d clients did not come back to their origin with it", n, clients)
	}
	t.Logf("at 50/50 origin 1 had %d of %d clients, at 25/75 %d", count(before, 1), clients, count(quarter, 1))
}

func TestRealConnectionsAreSharedByWeight(t *testing.T) {
	needEgressE2E(t)
	const clients = 400
	a := balanceNet(t, clients)
	for n := 1; n <= 2; n++ {
		a.answerUDP(t, n, 53)
	}
	mustApply(t, balanced(udpPorts(53), false, Share{1, 90}, Share{2, 30}))
	got := a.askUDP(t, "a", clients, 53)
	if one, two := count(got, 1), count(got, 2); one != 300 || two != 100 {
		t.Fatalf("90 to 30 gave %d and %d of %d connections, want 300 and 100", one, two, clients)
	}
	use, ok := ReadUse("tg1", "ip")
	if !ok || use.Members[1].Opened["udp"] != 300 || use.Members[2].Opened["udp"] != 100 {
		t.Fatalf("the counters say %+v, want 300 and 100 connections", use.Members)
	}
	f := use.Forwards[PortForward{Proto: "udp", Low: 53, High: 53}]
	if f.Up == 0 || f.Down == 0 || f.Up != use.Members[1].Up+use.Members[2].Up {
		t.Fatalf("port 53 carried %+v, its members %+v", f, use.Members)
	}
	// Another write of the rules must not start the counters again.
	mustApply(t, balanced(udpPorts(53, 54), false, Share{1, 1}, Share{2, 1}))
	if again, _ := ReadUse("tg1", "ip"); again.Members[1].Opened["udp"] != 300 || again.Forwards[PortForward{Proto: "udp", Low: 53, High: 53}] != f {
		t.Fatalf("after another write the counters say %+v %+v", again.Members, again.Forwards)
	}
}

// steady is a client that asks every 5 ms on one socket, and remembers the longest silence and who answers.
type steady struct {
	mu      sync.Mutex
	last    time.Time
	longest time.Duration
	origin  byte
}

func (s *steady) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last, s.longest = time.Now(), 0
}

func (s *steady) state() (silence time.Duration, origin int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return max(s.longest, time.Since(s.last)), int(s.origin - '0')
}

func startSteady(t *testing.T, client, port int) *steady {
	t.Helper()
	var c *net.UDPConn
	inNamespace(t, balUser, func() {
		var err error
		if c, err = net.DialUDP("udp4", &net.UDPAddr{IP: net.ParseIP(balClient(client))}, &net.UDPAddr{IP: net.IPv4(10, 92, 0, 1), Port: port}); err != nil {
			t.Error(err)
		}
	})
	if c == nil {
		t.FailNow()
	}
	t.Cleanup(func() { _ = c.Close() })
	s := &steady{last: time.Now()}
	go func() {
		for {
			if _, err := c.Write([]byte("steady")); errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	go func() {
		buf := make([]byte, 16)
		for {
			n, err := c.Read(buf)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil || n == 0 {
				continue
			}
			s.mu.Lock()
			s.longest, s.last, s.origin = max(s.longest, time.Since(s.last)), time.Now(), buf[0]
			s.mu.Unlock()
		}
	}()
	return s
}

// closedFirewall has the relay drop what no rule lets through, as ufw does.
func closedFirewall(t *testing.T) {
	t.Helper()
	if out, err := host.run("", "iptables", "-P", "FORWARD", "DROP"); err != nil {
		t.Fatalf("FORWARD policy: %v (%s)", err, out)
	}
}

// Adding a port took the accepts of the tunnel out of the firewall and put them in again, and left the connections of a
// port that was removed or moved where they were.
func TestRealChangedPortListLeavesTheOtherPortsAlone(t *testing.T) {
	needEgressE2E(t)
	a := balanceNet(t, 4)
	a.answerUDP(t, 1, 1001, 1002, 1003, 2003)
	closedFirewall(t)
	to := balTarget(1)
	apply := func(rules []PortForward) {
		t.Helper()
		if err := ApplyForwards("tf1", to.Device, to.Addr, rules, true); err != nil {
			t.Fatal(err)
		}
	}
	apply(udpPorts(1001, 1002, 1003))
	stays, removed := startSteady(t, 0, 1001), startSteady(t, 1, 1002)
	time.Sleep(300 * time.Millisecond)
	stays.reset()
	for i := range 20 {
		rules := udpPorts(1001, 1002, 1003)
		if i%2 == 0 {
			rules = append(rules, udpPorts(1100+i)...)
		}
		apply(rules)
	}
	gap, origin := stays.state()
	if origin != 1 || gap > 100*time.Millisecond {
		t.Fatalf("the port that did not change was silent for %s while others were changed 20 times", gap)
	}
	t.Logf("longest silence of an untouched port over 20 changes: %s", gap)

	apply(udpPorts(1001, 1003))
	removed.reset()
	time.Sleep(300 * time.Millisecond)
	if gap, _ := removed.state(); gap < 250*time.Millisecond {
		t.Fatal("a port that was taken off the list still carries its connection")
	}
	if gap, _ := stays.state(); gap > 100*time.Millisecond {
		t.Fatalf("removing another port silenced this one for %s", gap)
	}
}

// A server that is a relay and serves VPN users itself sent their traffic to port 443 of any site into the tunnel.
func TestRealForwardTakesOnlyWhatIsSentToThisHost(t *testing.T) {
	needEgressE2E(t)
	a := balanceNet(t, 2)
	a.answerUDP(t, 1, 7000)
	a.answerUDP(t, 2, 7000)
	to := balTarget(1)
	if err := ApplyForwards("tf1", to.Device, to.Addr, udpPorts(7000), true); err != nil {
		t.Fatal(err)
	}
	sh(t, "ip", "-n", balOrigin(2), "route", "add", "default", "via", "10.80.2.1")
	ask := func(q, dst string) int {
		inNamespace(t, balUser, func() {
			c, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.ParseIP(dst), Port: 7000})
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = c.Write([]byte(q))
			_ = c.Close()
		})
		for range 100 {
			if n := a.of(q); n != 0 {
				return n
			}
			time.Sleep(10 * time.Millisecond)
		}
		return 0
	}
	if got := ask("to the relay", "10.92.0.1"); got != 1 {
		t.Fatalf("the relay's own port reached origin %d, want 1", got)
	}
	if got := ask("through the relay", "10.80.2.2"); got != 2 {
		t.Fatalf("a user's traffic to another host's port 7000 reached origin %d, want the host it was sent to", got)
	}
}

// A client that never stops sending keeps its conntrack entry for ever, and with it a tunnel that is gone.
func TestRealDeadMembersFlowsMoveAndTheOthersStay(t *testing.T) {
	needEgressE2E(t)
	a := balanceNet(t, 40)
	a.answerUDP(t, 1, 51820)
	a.answerUDP(t, 2, 51820)
	rules := udpPorts(51820)
	mustApply(t, balanced(rules, false, Share{1, 1}, Share{2, 1}))
	flows := make([]*steady, 10)
	for i := range flows {
		flows[i] = startSteady(t, i, 51820)
	}
	time.Sleep(300 * time.Millisecond)
	where := func() (one, two []*steady) {
		for _, f := range flows {
			if _, o := f.state(); o == 1 {
				one = append(one, f)
			} else {
				two = append(two, f)
			}
			f.reset()
		}
		return one, two
	}
	one, two := where()
	if len(one) != 5 || len(two) != 5 {
		t.Fatalf("%d and %d of 10 flows on the two origins", len(one), len(two))
	}
	mustApply(t, balanced(rules, false, Share{2, 1}))
	time.Sleep(200 * time.Millisecond)
	if one, _ := where(); len(one) != 5 {
		t.Fatalf("%d flows are left on a member that only stopped taking new ones, want its 5", len(one))
	}
	if n := ForgetFlows(rules, []netip.Addr{balTarget(1).Addr}); n != 5 {
		t.Fatalf("%d flows were cut, want the dead member's 5", n)
	}
	time.Sleep(200 * time.Millisecond)
	if one, two := where(); len(one) != 0 || len(two) != 10 {
		t.Fatalf("%d flows are still on the dead member", len(one))
	}
	for _, f := range two {
		if gap, _ := f.state(); gap > 100*time.Millisecond {
			t.Errorf("a flow of the healthy member was silent for %s", gap)
		}
	}
}

func TestRealRangeMovesToOtherPorts(t *testing.T) {
	needEgressE2E(t)
	a := balanceNet(t, 3)
	a.answerUDP(t, 1, 20000, 20007, 20099)
	to := balTarget(1)
	rules := []PortForward{{Proto: "udp", Low: 10000, High: 10099, TargetLow: 20000}, {Proto: "tcp", Low: 10000, High: 10099, TargetLow: 20000}}
	if err := ApplyForwards("tf1", to.Device, to.Addr, rules, true); err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{10000, 10007, 10099} {
		if got := a.askUDP(t, "r", 1, port); got[0] != 1 {
			t.Errorf("port %d of a range moved to 20000-20099 reached nobody", port)
		}
	}
}

// A port for a machine behind the far end crosses the tunnel and is sent on there; its answers find their way back, also
// when the relay keeps the user's address and only a routing rule at the far end knows the way.
func TestRealPortReachesAMachineBehindTheFarEnd(t *testing.T) {
	needEgressE2E(t)
	for _, masquerade := range []bool{true, false} {
		t.Run(fmt.Sprintf("masquerade %v", masquerade), func(t *testing.T) {
			balanceNet(t, 1)
			const lan = "fbelan"
			_ = exec.CommandContext(context.Background(), "ip", "netns", "del", lan).Run()
			sh(t, "ip", "netns", "add", lan)
			t.Cleanup(func() { _ = exec.CommandContext(context.Background(), "ip", "netns", "del", lan).Run() })
			far := balOrigin(1)
			sh(t, "ip", "link", "add", "lan0", "netns", far, "type", "veth", "peer", "name", "eth0", "netns", lan)
			sh(t, "ip", "-n", far, "addr", "add", "192.168.10.1/24", "dev", "lan0")
			sh(t, "ip", "-n", far, "link", "set", "lan0", "up")
			// The far end's own way out does not lead back to the user, as on any two servers.
			sh(t, "ip", "-n", far, "route", "add", "default", "via", "192.168.10.254")
			sh(t, "ip", "-n", lan, "addr", "add", "192.168.10.5/24", "dev", "eth0")
			sh(t, "ip", "-n", lan, "link", "set", "eth0", "up")

			to := balTarget(1)
			if err := ApplyForwards("tf1", to.Device, to.Addr, []PortForward{{Proto: "tcp", Low: 443, High: 443}}, masquerade); err != nil {
				t.Fatal(err)
			}
			host = nsSystem{ns: far}
			closedFirewall(t)
			onward := []Onward{{Host: netip.MustParseAddr("192.168.10.5"), PortForward: PortForward{Proto: "tcp", Low: 443, High: 443, TargetLow: 8080}}}
			if err := ApplyOnward("th1", "eth0", onward); err != nil {
				t.Fatal(err)
			}
			if !masquerade {
				if err := ApplyReplyMark("tr1", "eth0", 0x4d460001); err != nil {
					t.Fatal(err)
				}
				sh(t, "ip", "-n", far, "route", "add", "default", "via", "10.80.1.1", "dev", "eth0", "table", "20001")
				sh(t, "ip", "-n", far, "rule", "add", "pref", "10001", "fwmark", "0x4d460001", "table", "20001")
				sh(t, "ip", "netns", "exec", far, "sysctl", "-qw", "net.ipv4.conf.eth0.rp_filter=2")
			}
			var ln net.Listener
			inNamespace(t, lan, func() {
				var err error
				if ln, err = net.Listen("tcp4", "192.168.10.5:8080"); err != nil {
					t.Error(err)
				}
			})
			if ln == nil {
				t.FailNow()
			}
			defer ln.Close()
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					_, _ = c.Write([]byte("from the machine behind"))
					_ = c.Close()
				}
			}()
			var got string
			inNamespace(t, balUser, func() {
				c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(context.Background(), "tcp4", "10.92.0.1:443")
				if err != nil {
					t.Error(err)
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(3 * time.Second))
				buf := make([]byte, 64)
				n, _ := c.Read(buf)
				got = string(buf[:n])
			})
			if got != "from the machine behind" {
				t.Fatalf("the user read %q", got)
			}
		})
	}
}

// Counting the ports a program listens on changes nothing for its users and sees both directions.
func TestRealPortsOfAProgramAreCounted(t *testing.T) {
	needEgressE2E(t)
	balanceNet(t, 1)
	if err := CountPorts("tc1", []PortForward{{Proto: "tcp", Low: 9000, High: 9010}, {Proto: "udp", Low: 9000, High: 9010}}); err != nil {
		t.Fatal(err)
	}
	var ln net.Listener
	inNamespace(t, balRelay, func() {
		var err error
		if ln, err = net.Listen("tcp4", ":9003"); err != nil {
			t.Error(err)
		}
	})
	if ln == nil {
		t.FailNow()
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_, _ = c.Write(make([]byte, 50_000))
			_ = c.Close()
		}
	}()
	read := 0
	inNamespace(t, balUser, func() {
		c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(context.Background(), "tcp4", "10.92.0.1:9003")
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		raw, _ := io.ReadAll(c)
		read = len(raw)
	})
	use, ok := ReadUse("tc1", "inet")
	seen := use.Forwards[PortForward{Proto: "tcp", Low: 9000, High: 9010}]
	if !ok || read != 50_000 || seen.Down < 50_000 || seen.Up == 0 || seen.Up > seen.Down {
		t.Fatalf("read %d bytes; counted %+v", read, seen)
	}
}

// rulesOf027 are the tables a panel before 0.28 wrote, for a tunnel's own port and for a group's.
const rulesOf027 = `table ip manifold_tf1 {
	chain prerouting {
		type nat hook prerouting priority dstnat; policy accept;
		iifname != "mfb1" udp dport 1001 dnat to 10.80.1.2:1001
	}
	chain postrouting {
		type nat hook postrouting priority srcnat; policy accept;
		oifname "mfb1" masquerade
	}
	chain clamp_mss {
		type filter hook forward priority mangle; policy accept;
		oifname "mfb1" tcp flags & (syn | rst) == syn tcp option maxseg size set rt mtu
	}
}
table ip manifold_tg1 {
	chain prerouting {
		type nat hook prerouting priority dstnat; policy accept;
		iifname != { "mfb1", "mfb2" } udp dport 1002 dnat to numgen inc mod 2 map { 0 : 10.80.1.2, 1 : 10.80.2.2 }
	}
	chain postrouting {
		type nat hook postrouting priority srcnat; policy accept;
		oifname { "mfb1", "mfb2" } masquerade
	}
	chain clamp_mss {
		type filter hook forward priority mangle; policy accept;
		oifname { "mfb1", "mfb2" } tcp flags & (syn | rst) == syn tcp option maxseg size set rt mtu
	}
}
`

// An update replaces the rules of the panel before it while users are on them.
func TestRealUpdateTakesOverAnOlderPanelsRulesWithoutCuttingAnyone(t *testing.T) {
	needEgressE2E(t)
	a := balanceNet(t, 4)
	for n := 1; n <= 2; n++ {
		a.answerUDP(t, n, 1001, 1002)
	}
	closedFirewall(t)
	if out, err := host.run(rulesOf027, "nft", "-f", "-"); err != nil {
		t.Fatalf("%v (%s)", err, out)
	}
	if err := host.enableIPv4Forwarding(); err != nil {
		t.Fatal(err)
	}
	for _, dev := range []string{"mfb1", "mfb2"} {
		for _, match := range acceptThrough(dev) {
			args := append(append([]string{"-I", "FORWARD", "1"}, match...), "-m", "comment", "--comment", "manifold:tg1", "-j", "ACCEPT")
			if out, err := host.run("", "iptables", args...); err != nil {
				t.Fatalf("%v (%s)", err, out)
			}
		}
	}
	users := []*steady{startSteady(t, 0, 1001), startSteady(t, 1, 1002), startSteady(t, 2, 1002)}
	time.Sleep(300 * time.Millisecond)
	var before []int
	for _, u := range users {
		_, origin := u.state()
		before = append(before, origin)
		u.reset()
	}
	if before[0] != 1 || before[1]+before[2] != 3 {
		t.Fatalf("over the older rules the users are on origins %v", before)
	}
	to := balTarget(1)
	if err := ApplyForwards("tf1", to.Device, to.Addr, udpPorts(1001), true); err != nil {
		t.Fatal(err)
	}
	mustApply(t, balanced(udpPorts(1002), false, Share{1, 1}, Share{2, 1}))
	time.Sleep(300 * time.Millisecond)
	for i, u := range users {
		if gap, origin := u.state(); gap > 100*time.Millisecond || origin != before[i] {
			t.Errorf("user %d was silent for %s and went from origin %d to %d", i, gap, before[i], origin)
		}
	}
	if use, ok := ReadUse("tg1", "ip"); !ok || use.Members[1].Down == 0 || use.Members[2].Down == 0 {
		t.Errorf("the connections that were there are not counted: %+v", use.Members)
	}
}

// A tunnel that goes away for a moment, as when BackPack starts anew, left its clients' packets to the default route:
// they went out in the clear, past the masquerade, and conntrack held each client to that after the tunnel was back.
func TestRealPacketsStayInsideATunnelThatIsGone(t *testing.T) {
	needEgressE2E(t)
	rules := udpPorts(1001)
	for name, apply := range map[string]func(t *testing.T){
		"one tunnel": func(t *testing.T) {
			if err := ApplyForwards("tf1", balTarget(1).Device, balTarget(1).Addr, rules, true); err != nil {
				t.Fatal(err)
			}
		},
		"a group": func(t *testing.T) { mustApply(t, balanced(rules, false, Share{1, 1})) },
	} {
		t.Run(name, func(t *testing.T) {
			a := balanceNet(t, 2)
			a.answerUDP(t, 1, 1001)
			sh(t, "ip", "-n", balRelay, "route", "add", "default", "via", "10.92.0.2")
			sh(t, "ip", "netns", "exec", balUser, "nft", "add table ip out; add counter ip out leaked; add chain ip out in { type filter hook prerouting priority raw; }; add rule ip out in ip daddr 10.80.0.0/16 counter name leaked drop")
			apply(t)
			s := startSteady(t, 0, 1001)
			time.Sleep(300 * time.Millisecond)
			if silence, origin := s.state(); origin != 1 || silence > 200*time.Millisecond {
				t.Fatalf("before the tunnel goes, origin %d answers, silent for %s", origin, silence)
			}
			sh(t, "ip", "-n", balRelay, "link", "set", "mfb1", "down")
			time.Sleep(500 * time.Millisecond)
			sh(t, "ip", "-n", balRelay, "link", "set", "mfb1", "up")
			time.Sleep(2 * time.Second)
			s.reset()
			time.Sleep(500 * time.Millisecond)
			if silence, _ := s.state(); silence > 200*time.Millisecond {
				t.Errorf("the tunnel is back for 2.5 s and its client hears nothing for %s", silence)
			}
			out, err := exec.CommandContext(context.Background(), "ip", "netns", "exec", balUser, "nft", "list", "counter", "ip", "out", "leaked").CombinedOutput()
			if err != nil || !strings.Contains(string(out), "packets 0 ") {
				t.Errorf("packets for the tunnel went out beside it: %s %v", out, err)
			}
		})
	}
}

// A firewall that is reloaded forgets what the panel let in, and only its tables were looked for.
func TestRealLookSeesWhatTheFirewallForgot(t *testing.T) {
	needEgressE2E(t)
	balanceNet(t, 1)
	o := InputOpening{From: []netip.Addr{netip.MustParseAddr("10.80.1.2"), netip.MustParseAddr("fd00::2")}, FirstPort: 61990, LastPort: 61990}
	if err := OpenInput("tunnelhealth", o); err != nil {
		t.Fatal(err)
	}
	mustApply(t, Balance{Owner: "tg1", Members: []Member{{3, Target{Local: true, Addr: netip.MustParseAddr("169.254.64.3")}}}, Rules: udpPorts(500), Picks: map[string][]Share{"udp": {{3, 1}}}})
	look := func() (opened, accepted bool) {
		p, ok := Look()
		if !ok {
			t.Fatal("nft does not say what is there")
		}
		return p.Opened("tunnelhealth", o), p.Accepting("tg1", 1)
	}
	if opened, accepted := look(); !opened || !accepted {
		t.Fatalf("what was just let in is seen as open %t, accepted %t", opened, accepted)
	}
	sh(t, "ip", "netns", "exec", balRelay, "ip6tables", "-F", "INPUT")
	if opened, accepted := look(); opened || !accepted {
		t.Fatalf("with the IPv6 rules gone: open %t, accepted %t", opened, accepted)
	}
	sh(t, "ip", "netns", "exec", balRelay, "iptables", "-F", "INPUT")
	if _, accepted := look(); accepted {
		t.Fatal("the group's accept is gone and was not missed")
	}
}
