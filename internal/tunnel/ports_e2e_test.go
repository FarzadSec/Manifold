//go:build linux

package tunnel

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fbBehind is a machine on the far end's own network, which the far end alone reaches.
const fbBehind = "fbbehind"

// answerWithName has a namespace answer on each port, over TCP and UDP, with who it is and the port.
func answerWithName(t *testing.T, ns, who string, ports ...int) {
	t.Helper()
	for _, port := range ports {
		says := []byte(who + strconv.Itoa(port))
		inNS(t, ns, func() error {
			l, err := net.Listen("tcp4", ":"+strconv.Itoa(port))
			if err != nil {
				return err
			}
			u, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
			if err != nil {
				return err
			}
			t.Cleanup(func() { _, _ = l.Close(), u.Close() })
			go serveTCP(l, func(c net.Conn) { _, _ = c.Write(says) })
			go func() {
				buf := make([]byte, 64)
				for {
					_, from, err := u.ReadFromUDP(buf)
					if errors.Is(err, net.ErrClosed) {
						return
					}
					if err == nil {
						_, _ = u.WriteToUDP(says, from)
					}
				}
			}()
			return nil
		})
	}
}

// whoAnswers is what a user of the relay gets from one of its ports, "" when nothing answers.
func whoAnswers(t *testing.T, proto string, port int) string {
	t.Helper()
	var got string
	inNS(t, fbUser, func() error {
		c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(context.Background(), proto+"4", "10.92.0.1:"+strconv.Itoa(port))
		if err != nil {
			return nil
		}
		defer c.Close()
		buf := make([]byte, 64)
		for range 3 {
			if proto == ProtoUDP {
				_, _ = c.Write([]byte("?"))
			}
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			if n, err := c.Read(buf); err == nil {
				got = string(buf[:n])
				return nil
			}
		}
		return nil
	})
	return got
}

func lastOf(log string) string { return log[max(0, len(log)-1500):] }

// underlay frees a veth pair of the name a tunnel over it will take.
func underlay(t *testing.T, n int) {
	t.Helper()
	run(t, "ip", "-n", fbRelay, "link", "set", fmt.Sprintf("mft%d", n), "down")
	run(t, "ip", "-n", fbRelay, "link", "set", fmt.Sprintf("mft%d", n), "name", fmt.Sprintf("under%d", n), "up")
}

// groupDeviceOrStandIn lets the relay hold group addresses on a kernel without dummy interfaces.
func groupDeviceOrStandIn(t *testing.T) {
	t.Helper()
	if exec.CommandContext(context.Background(), "ip", "-n", fbRelay, "link", "add", "fbprobe", "type", "dummy").Run() == nil {
		run(t, "ip", "-n", fbRelay, "link", "del", "fbprobe")
	} else {
		t.Log("this kernel has no dummy interfaces: a veth stands in for the groups' one")
		run(t, "ip", "-n", fbRelay, "link", "add", groupDevice, "type", "veth", "peer", "name", "fbdummy")
		run(t, "ip", "-n", fbRelay, "link", "set", groupDevice, "up")
		run(t, "ip", "-n", fbRelay, "link", "set", "fbdummy", "up")
	}
}

// Every entry a port list takes has to reach the port, and the machine, it names on every engine; each
// port of a range went to the far end as the text of the whole range, which is no port.
func TestRealPortListsReachWhatTheyName(t *testing.T) {
	needBalanceE2E(t)
	engines := map[int]string{EngineV1: os.Getenv("XUI_BACKPACK_BIN"), EngineV2: os.Getenv("XUI_BACKPACK2_BIN")}
	inner := func(s TunnelSettings) TunnelSettings {
		s.LocalIP, s.PeerIP = "10.81.1.1/30", "10.81.1.2"
		return s
	}
	for _, c := range []struct {
		name string
		s    TunnelSettings
	}{
		{"v1 tcpmux", TunnelSettings{Transport: "tcpmux"}},
		{"v1 kcp", TunnelSettings{Transport: "kcp"}},
		{"v1 tcp dialled by the relay", TunnelSettings{Transport: "tcp", Dialer: RoleServer}},
		{"v1 l3 udp", inner(TunnelSettings{Carrier: "udp"})},
		{"v2 tcp", TunnelSettings{Engine: EngineV2, Transport: "tcp"}},
		{"v2 wsmux", TunnelSettings{Engine: EngineV2, Transport: "wsmux"}},
		{"v2 kcp", TunnelSettings{Engine: EngineV2, Transport: "kcp"}},
		{"v2 udp", TunnelSettings{Engine: EngineV2, Transport: "udp"}},
		{"v2 pck", TunnelSettings{Engine: EngineV2, Carrier: CarrierPCK}},
		{"v2 xdi", inner(TunnelSettings{Engine: EngineV2, Carrier: CarrierXDI})},
		{"v2 awg", inner(TunnelSettings{Engine: EngineV2, Carrier: CarrierAWG})},
	} {
		t.Run(c.name, func(t *testing.T) {
			if engines[c.s.Engine] == "" {
				t.Skipf("no BackPack binary for engine %d", c.s.Engine)
			}
			protos, carried := []string{ProtoTCP, ProtoUDP}, ProtoBoth
			if c.s.Transport == "udp" {
				protos, carried = []string{ProtoUDP}, ProtoUDP
			}
			buildBalanceNet(t, 1)
			underlay(t, 1)
			_ = netnsDel(fbBehind)
			run(t, "ip", "netns", "add", fbBehind)
			t.Cleanup(func() { _ = netnsDel(fbBehind) })
			run(t, "ip", "-n", fbOrigin(1), "link", "add", "lan0", "type", "veth", "peer", "name", "eth0", "netns", fbBehind)
			run(t, "ip", "-n", fbOrigin(1), "addr", "add", "10.93.0.1/24", "dev", "lan0")
			run(t, "ip", "-n", fbOrigin(1), "link", "set", "lan0", "up")
			run(t, "ip", "-n", fbBehind, "addr", "add", "10.93.0.2/24", "dev", "eth0")
			run(t, "ip", "-n", fbBehind, "link", "set", "eth0", "up")
			answerWithName(t, fbOrigin(1), "far end ", 6000, 6001, 6002, 6500, 7100, 7101, 7102)
			answerWithName(t, fbBehind, "machine ", 7200, 7300, 7301)

			s := c.s
			s.Port, s.Token, s.RemoteAddr = 20443, "0123456789abcdef0123456789abcdef0123456789abcdef", "10.80.1.2"
			s.Forwards = []PortForward{
				{Listen: "6000-6002", Proto: carried},
				{Listen: "6100-6102", Target: "7100-7102", Proto: carried},
				{Listen: "6200", Target: "7200", Proto: carried, Host: "10.93.0.2"},
				{Listen: "6300-6301", Target: "7300-7301", Proto: carried, Host: "10.93.0.2"},
				{Listen: "6500", Proto: carried, Off: true},
				{Listen: "6600", Proto: carried},
			}
			relay := normalized(t, Tunnel{ID: 1, Name: "ports", Kind: kindOf(s), Role: RoleServer, Enabled: true, Settings: s})
			panel := Mirror(relay, "10.80.1.1")
			panel.ID = 2
			far := helperProcess(t, fbOrigin(1), fbGroups{Tunnels: []Tunnel{normalized(t, panel)}})
			near := helperProcess(t, fbRelay, fbGroups{Tunnels: []Tunnel{relay}})

			want := map[int]string{
				6000: "far end 6000", 6001: "far end 6001", 6002: "far end 6002",
				6100: "far end 7100", 6101: "far end 7101", 6102: "far end 7102",
				6200: "machine 7200", 6300: "machine 7300", 6301: "machine 7301",
				6500: "",
			}
			var wrong []string
			for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
				if wrong = nil; whoAnswers(t, protos[0], 6000) != want[6000] {
					wrong = []string{"nothing crosses it"}
					continue
				}
				for port, who := range want {
					for _, proto := range protos {
						if got := whoAnswers(t, proto, port); got != who {
							wrong = append(wrong, fmt.Sprintf("%d/%s: %q, want %q", port, proto, got, who))
						}
					}
				}
				break
			}
			// The port test asks the relay's own port, and has to tell a service that is not there from one that is.
			if relay.MapsPorts() && protos[0] == ProtoTCP {
				inNS(t, fbRelay, func() error {
					for port, state := range map[string]string{"6001": portOpen, "6600": portRefused} {
						if got := dialThroughProxy("127.0.0.1:" + port); got != state {
							wrong = append(wrong, fmt.Sprintf("the port test says of %s %q, want %q", port, got, state))
						}
					}
					return nil
				})
			}
			if slices.Sort(wrong); len(wrong) > 0 {
				t.Errorf("%s\nrelay: %s\nfar end: %s", strings.Join(wrong, "\n"), lastOf(near()), lastOf(far()))
			}
		})
	}
}

// A group sends its ports, ranges among them, over tunnels of both BackPack releases and over pck, and a client
// that never stops sending goes on over the next one as they die.
func TestRealGroupOverBothBackPacks(t *testing.T) {
	needBalanceE2E(t)
	if os.Getenv("XUI_BACKPACK_BIN") == "" || os.Getenv("XUI_BACKPACK2_BIN") == "" {
		t.Skip("set XUI_BACKPACK_BIN and XUI_BACKPACK2_BIN to the two BackPack release binaries")
	}
	buildBalanceNet(t, 3)
	groupDeviceOrStandIn(t)
	var relayEnds []Tunnel
	for i, s := range []TunnelSettings{
		{Transport: "tcpmux"},
		{Engine: EngineV2, Transport: "tcp", Forwards: []PortForward{{Listen: "9000", Proto: ProtoUDP}}},
		{Engine: EngineV2, Carrier: CarrierPCK},
	} {
		n := i + 1
		underlay(t, n)
		s.Port, s.Token = 20443+n, fmt.Sprintf("0123456789abcdef0123456789abcdef012345678%d", n)
		if s.Carrier == CarrierPCK {
			s.RemoteAddr = fmt.Sprintf("10.80.%d.2", n)
		}
		end := normalized(t, Tunnel{ID: n, Name: fmt.Sprintf("t%d", n), Kind: kindOf(s), Role: RoleServer, Enabled: true, Settings: s})
		relayEnds = append(relayEnds, end)
		panel := Mirror(end, fmt.Sprintf("10.80.%d.1", n))
		panel.ID = 10 + n
		answerAs(t, n)
		answerWithName(t, fbOrigin(n), fmt.Sprintf("origin %d port ", n), 6000, 6001, 6002, 7100, 7101, 7102)
		helperProcess(t, fbOrigin(n), fbGroups{Tunnels: []Tunnel{normalized(t, panel)}})
	}
	output := helperProcess(t, fbRelay, fbGroups{Tunnels: relayEnds, Groups: []Group{
		{ID: 1, Name: "ranges", Mode: ModeBalance, Members: []int{1, 2, 3}, Enabled: true, Forwards: []PortForward{
			{Listen: "6000-6002", Proto: ProtoBoth}, {Listen: "6100-6102", Target: "7100-7102", Proto: ProtoBoth},
		}},
		{ID: 2, Name: "in turn", Mode: ModeFailover, Members: []int{1, 2, 3}, Enabled: true, Forwards: []PortForward{{Listen: "443", Target: "5000", Proto: ProtoUDP}}},
	}})

	// Every tunnel has to have carried every port of the ranges, over both protocols.
	leads := map[int]int{6000: 6000, 6001: 6001, 6002: 6002, 6100: 7100, 6101: 7101, 6102: 7102}
	missing := map[string]bool{}
	for _, proto := range []string{ProtoTCP, ProtoUDP} {
		for n := 1; n <= 3; n++ {
			for port, at := range leads {
				missing[fmt.Sprintf("%s %d: origin %d port %d", proto, port, n, at)] = true
			}
		}
	}
	var strange []string
	for deadline := time.Now().Add(90 * time.Second); len(missing) > 0 && time.Now().Before(deadline); {
		for _, proto := range []string{ProtoTCP, ProtoUDP} {
			// The group deals its connections out in turn: one more a round, or each port meets one tunnel only.
			whoAnswers(t, proto, 6000)
			for _, port := range slices.Sorted(maps.Keys(leads)) {
				got := whoAnswers(t, proto, port)
				delete(missing, fmt.Sprintf("%s %d: %s", proto, port, got))
				if got != "" && !strings.HasSuffix(got, " port "+strconv.Itoa(leads[port])) {
					strange = append(strange, fmt.Sprintf("%s %d reached %q", proto, port, got))
				}
			}
		}
	}
	if len(missing) > 0 || len(strange) > 0 {
		t.Fatalf("never seen: %v\nwrong: %v\n%s", slices.Sorted(maps.Keys(missing)), strange, lastOf(output()))
	}

	// A flow that began before the first tunnel was measured stays on the second, as it should.
	var flow *livingFlow
	for try, ok := 0, false; !ok; try++ {
		if try == 10 {
			t.Fatalf("new flows of the failover group go to origin %d, want its first tunnel\n%s", flow.origin.Load(), lastOf(output()))
		}
		flow = startLivingFlow(t, 443, 20*time.Millisecond)
		_, ok = flow.waitOrigin(1, 2*time.Second)
	}
	for dead := 1; dead <= 2; dead++ {
		blackhole(t, dead)
		took, ok := flow.waitOrigin(int32(dead+1), 30*time.Second)
		if !ok {
			t.Fatalf("tunnel %d is dead and the flow is on origin %d after %s\n%s", dead, flow.origin.Load(), took, lastOf(output()))
		}
		t.Logf("tunnel %d died and its flow went on over tunnel %d in %s", dead, dead+1, took.Round(10*time.Millisecond))
	}
	if got := whoAnswers(t, ProtoTCP, 6001); got != "origin 3 port 6001" {
		t.Errorf("a new connection got %q, want the only tunnel left", got)
	}
}

// Moving a tunnel to BackPack 2.1 can take its interface, its kind or its device's name from under a group. The
// group has to go on over it, and the client that was on it has to come back.
func TestRealGroupFollowsItsTunnelsToBackPack2(t *testing.T) {
	needBalanceE2E(t)
	if os.Getenv("XUI_BACKPACK_BIN") == "" || os.Getenv("XUI_BACKPACK2_BIN") == "" {
		t.Skip("set XUI_BACKPACK_BIN and XUI_BACKPACK2_BIN to the two BackPack release binaries")
	}
	buildBalanceNet(t, 3)
	groupDeviceOrStandIn(t)
	var relayWas, relayIs []Tunnel
	panels := map[int]func(fbGroups){}
	panelIs := map[int]Tunnel{}
	for i, s := range []TunnelSettings{
		{Carrier: "udp", LocalIP: "10.81.1.1/30", PeerIP: "10.81.1.2"},
		{Transport: "tcp", Dialer: RoleServer},
		{Carrier: "pck", LocalIP: "10.81.3.1/30", PeerIP: "10.81.3.2"},
	} {
		n := i + 1
		underlay(t, n)
		s.Port, s.Token, s.RemoteAddr = 20443+n, fmt.Sprintf("0123456789abcdef0123456789abcdef012345678%d", n), fmt.Sprintf("10.80.%d.2", n)
		was := normalized(t, Tunnel{ID: n, Name: fmt.Sprintf("t%d", n), Kind: kindOf(s), Role: RoleServer, Enabled: true, Settings: s})
		is, changes, err := UpgradeV2(was, fmt.Sprintf("10.80.%d.1", n))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s becomes %s (%v)", was.Protocol(), is.Protocol(), changes)
		relayWas, relayIs = append(relayWas, was), append(relayIs, is)
		far := func(end Tunnel) Tunnel {
			panel := Mirror(end, fmt.Sprintf("10.80.%d.1", n))
			panel.ID = 10 + n
			return normalized(t, panel)
		}
		answerAs(t, n)
		answerWithName(t, fbOrigin(n), fmt.Sprintf("origin %d port ", n), 6000)
		_, panels[n] = savingHelper(t, fbOrigin(n), fbGroups{Tunnels: []Tunnel{far(was)}})
		panelIs[n] = far(is)
	}
	groups := []Group{{ID: 1, Name: "moved", Mode: ModeBalance, Members: []int{1, 2, 3}, Enabled: true, Forwards: []PortForward{
		{Listen: "443", Target: "5000", Proto: ProtoBoth}, {Listen: "6000", Proto: ProtoTCP},
	}}}
	output, save := savingHelper(t, fbRelay, fbGroups{Tunnels: relayWas, Groups: groups})
	reached := func(within time.Duration) map[string]bool {
		seen := map[string]bool{}
		for deadline := time.Now().Add(within); len(seen) < 3 && time.Now().Before(deadline); {
			if got := whoAnswers(t, ProtoTCP, 6000); got != "" {
				seen[got] = true
			}
		}
		return seen
	}
	if seen := reached(60 * time.Second); len(seen) < 3 {
		t.Fatalf("before the move the group reaches %v, want all three\n%s", seen, lastOf(output()))
	}
	on := map[int32]*livingFlow{}
	for try := 0; len(on) < 3 && try < 20; try++ {
		f := startLivingFlow(t, 443, 50*time.Millisecond)
		time.Sleep(500 * time.Millisecond)
		if n := f.origin.Load(); n > 0 && on[n] == nil {
			on[n] = f
		}
	}
	if len(on) < 3 {
		t.Fatalf("the flows are on %d tunnels, want one on each", len(on))
	}

	// The panel moves the relay's end and then its own, one tunnel after the other.
	save(fbGroups{Tunnels: relayIs, Groups: groups})
	for n := 1; n <= 3; n++ {
		panels[n](fbGroups{Tunnels: []Tunnel{panelIs[n]}})
	}
	moved := time.Now()
	for n, f := range on {
		for f.at.Load() < moved.Add(3*time.Second).UnixNano() && time.Since(moved) < 60*time.Second {
			time.Sleep(50 * time.Millisecond)
		}
		if f.at.Load() < moved.Add(3*time.Second).UnixNano() {
			t.Errorf("the client that was on tunnel %d hears nothing since the move\n%s", n, lastOf(output()))
		}
	}
	time.Sleep(3 * time.Second)
	// One that fell twice while the ends moved one by one gets nothing new for half a minute.
	if seen := reached(2 * time.Minute); len(seen) < 3 {
		t.Errorf("after the move the group reaches %v, want all three\n%s", seen, lastOf(output()))
	}
	t.Logf("all three carry the group again %s after the move", time.Since(moved).Round(100*time.Millisecond))
}

// ufw and firewalld write their INPUT chain anew when they are reloaded. A relay that lets in only what it is told
// then lost the tunnel's own port, the groups' and the health checks, and got them back when the panel restarted.
func TestRealInputRulesComeBackAfterAFirewallReload(t *testing.T) {
	needBalanceE2E(t)
	if os.Getenv("XUI_BACKPACK2_BIN") == "" {
		t.Skip("set XUI_BACKPACK2_BIN to the BackPack 2 release binary")
	}
	buildBalanceNet(t, 2)
	groupDeviceOrStandIn(t)
	token := "0123456789abcdef0123456789abcdef0123456789abcdef"
	var ends []Tunnel
	for i, s := range []TunnelSettings{
		{Engine: EngineV2, Transport: "tcpmux", PeerAddr: "10.80.1.2"},
		{Engine: EngineV2, Carrier: CarrierXDI, Dialer: RoleServer, RemoteAddr: "10.80.2.2", LocalIP: "10.81.2.1/30", PeerIP: "10.81.2.2"},
	} {
		underlay(t, i+1)
		s.Port, s.Token = 20444+i, token
		ends = append(ends, normalized(t, Tunnel{ID: i + 1, Name: fmt.Sprintf("t%d", i+1), Kind: kindOf(s), Role: RoleServer, Enabled: true, Settings: s}))
	}
	output := helperProcess(t, fbRelay, fbGroups{Tunnels: ends, Groups: []Group{
		{ID: 1, Name: "g", Mode: ModeBalance, Members: []int{1, 2}, Enabled: true, Forwards: []PortForward{{Listen: "443", Proto: ProtoBoth}}},
	}})
	inputs := func() []string {
		out, err := exec.CommandContext(context.Background(), "ip", "netns", "exec", fbRelay, "iptables", "-S", "INPUT").CombinedOutput()
		if err != nil {
			t.Fatalf("iptables: %v %s", err, out)
		}
		var ours []string
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "manifold:") {
				ours = append(ours, line)
			}
		}
		slices.Sort(ours)
		return ours
	}
	var before []string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		all := strings.Join(inputs(), "\n")
		if strings.Contains(all, "manifold:tp1") && strings.Contains(all, "manifold:tg1") && strings.Contains(all, "manifold:tunnelhealth") {
			before = inputs()
			break
		}
	}
	if len(before) == 0 {
		t.Fatalf("not all three are let in: %v\n%s", inputs(), lastOf(output()))
	}
	run(t, "ip", "netns", "exec", fbRelay, "iptables", "-F", "INPUT")
	var after []string
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline) && !slices.Equal(after, before); time.Sleep(500 * time.Millisecond) {
		after = inputs()
	}
	if !slices.Equal(after, before) {
		t.Fatalf("40 s after the reload the relay lets in\n%s\nwant\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
}

// Why gue-ipip is refused beside a plain IPIP link to the same server: BackPack names this server's address in it, and
// the kernel gives what arrives from there to the link that names both, where no rule of the plain one looks.
func TestRealGUETakesThePacketsOfAPlainIPIPLink(t *testing.T) {
	needBalanceE2E(t)
	if os.Getenv("XUI_BACKPACK2_BIN") == "" {
		t.Skip("set XUI_BACKPACK2_BIN to the BackPack 2 release binary")
	}
	for _, mod := range []string{"ipip", "fou"} {
		if out, err := exec.CommandContext(context.Background(), "modprobe", mod).CombinedOutput(); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("this kernel has no %s: %s", mod, out)
			}
			t.Skipf("this kernel has no %s", mod)
		}
	}
	buildBalanceNet(t, 1)
	underlay(t, 1)
	token := "0123456789abcdef0123456789abcdef0123456789abcdef"
	plain := normalized(t, Tunnel{ID: 1, Name: "plain", Kind: KindIPIP, Role: RoleServer, Enabled: true, Settings: TunnelSettings{
		RemoteAddr: "10.80.1.2", LocalIP: "10.81.1.1/30", PeerIP: "10.81.1.2", Forwards: []PortForward{{Listen: "6000", Proto: ProtoTCP}},
	}})
	gue := normalized(t, Tunnel{ID: 2, Name: "gue", Kind: KindL3, Role: RoleServer, Enabled: true, Settings: TunnelSettings{
		Engine: EngineV2, Carrier: CarrierGUEIPIP, Port: 20444, Token: token, RemoteAddr: "10.80.1.2", LocalIP: "10.81.2.1/30", PeerIP: "10.81.2.2",
	}})
	far := func(end Tunnel) Tunnel {
		panel := Mirror(end, "10.80.1.1")
		panel.ID = 10 + end.ID
		return normalized(t, panel)
	}
	answerWithName(t, fbOrigin(1), "origin ", 6000)
	// As on a server with Docker or ufw: what is forwarded passes by the tunnels' own accepts or not at all.
	run(t, "ip", "netns", "exec", fbRelay, "iptables", "-P", "FORWARD", "DROP")
	_, panel := savingHelper(t, fbOrigin(1), fbGroups{Tunnels: []Tunnel{far(plain)}})
	output, relay := savingHelper(t, fbRelay, fbGroups{Tunnels: []Tunnel{plain}})
	ping := func(addr string) bool {
		return exec.CommandContext(context.Background(), "ip", "netns", "exec", fbRelay, "ping", "-c", "1", "-W", "1", addr).Run() == nil
	}
	within := func(limit time.Duration, is func() bool) bool {
		for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
			if is() {
				return true
			}
		}
		return false
	}
	served := func() bool { return whoAnswers(t, ProtoTCP, 6000) == "origin 6000" }
	received := func(of Tunnel) int {
		out, err := exec.CommandContext(context.Background(), "ip", "netns", "exec", fbRelay, "cat", "/sys/class/net/"+of.Device()+"/statistics/rx_packets").Output()
		if err != nil {
			t.Fatal(err)
		}
		n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
		return n
	}
	if !within(20*time.Second, served) {
		t.Fatalf("the plain link carries nothing by itself\n%s", lastOf(output()))
	}
	panel(fbGroups{Tunnels: []Tunnel{far(plain), far(gue)}})
	relay(fbGroups{Tunnels: []Tunnel{plain, gue}})
	if !within(30*time.Second, func() bool { return ping("10.81.2.2") }) {
		t.Fatalf("gue-ipip does not come up\n%s", lastOf(output()))
	}
	plainBefore, gueBefore := received(plain), received(gue)
	answered := 0
	for range 5 {
		if ping("10.81.1.2") {
			answered++
		}
	}
	atPlain, atGUE, still := received(plain)-plainBefore, received(gue)-gueBefore, served()
	t.Logf("beside gue-ipip %d of 5 pings over the plain link are answered, %d packets come in by it and %d by gue-ipip; its customer is served: %t", answered, atPlain, atGUE, still)
	if atPlain != 0 || still {
		t.Error("the plain link keeps its packets beside gue-ipip: the two need not be refused together")
	}
	panel(fbGroups{Tunnels: []Tunnel{far(plain)}})
	relay(fbGroups{Tunnels: []Tunnel{plain}})
	if !within(30*time.Second, served) {
		t.Fatal("the plain link does not serve its customer again once gue-ipip is gone")
	}
}
