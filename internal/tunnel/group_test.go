package tunnel

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
)

type groupCalls struct {
	applied []string
	removed []string
	addrs   string
}

func fakeGroupRules(t *testing.T) *groupCalls {
	t.Helper()
	calls := &groupCalls{}
	prevApply, prevRemove := applyGroupForwards, removeGroupForwards
	applyGroupForwards = func(owner string, targets []egress.Target, rules []egress.PortForward, _, _ bool) error {
		var devs []string
		for _, tg := range targets {
			if tg.Local {
				devs = append(devs, tg.Addr.String())
				continue
			}
			devs = append(devs, tg.Device)
		}
		calls.applied = append(calls.applied, fmt.Sprintf("%s:%s:%d", owner, strings.Join(devs, ","), len(rules)))
		return nil
	}
	removeGroupForwards = func(owner string) { calls.removed = append(calls.removed, owner) }
	prevAddrs := applyGroupAddrs
	applyGroupAddrs = func(addrs []netip.Addr) error {
		calls.addrs = fmt.Sprint(addrs)
		return nil
	}
	t.Cleanup(func() { applyGroupForwards, removeGroupForwards, applyGroupAddrs = prevApply, prevRemove, prevAddrs })
	return calls
}

// fakeProber holds windows filled by the test instead of probes that run.
func fakeProber(target probeTarget, paths ...*pathProbe) *prober {
	return &prober{target: target, paths: paths, cancel: func() {}}
}

func probed(proto string, answering bool, rtt time.Duration) *pathProbe {
	p := &pathProbe{proto: proto}
	for range 5 {
		p.window.add(result{rtt: rtt, lost: !answering})
	}
	return p
}

// relayEnd is a running relay end of a GRE tunnel whose probe saw the far side answer or not.
func relayEnd(id int, answering bool) *entry {
	return relayEndRTT(id, answering, 20*time.Millisecond)
}

func relayEndRTT(id int, answering bool, rtt time.Duration) *entry {
	e := &entry{t: Tunnel{
		ID: id, Kind: KindGRE, Role: RoleServer, Enabled: true,
		Settings: TunnelSettings{PeerIP: fmt.Sprintf("10.8%d.0.2", id), LocalIP: fmt.Sprintf("10.8%d.0.1/30", id)},
	}}
	e.prober = fakeProber(probeTarget{}, probed(PathICMP, answering, rtt))
	return e
}

// A degraded tunnel (loss or delay over the limits) kept its share of every client while a healthy
// one sat beside it: everyone hashed onto it got the slow link.
func TestGroupsLeaveADegradedTunnelWhileAHealthyOneCarries(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	slow := 2 * time.Second
	m.entries = map[int]*entry{1: relayEndRTT(1, true, slow), 2: relayEnd(2, true), 3: relayEnd(3, true)}
	forwards := []PortForward{{Listen: "8007", Proto: ProtoUDP}}
	g := Group{ID: 7, Name: "lb", Mode: ModeBalance, Members: []int{1, 2}, Backups: []int{3}, Forwards: forwards, Enabled: true}
	step := func(want string) {
		t.Helper()
		m.ReconcileGroups([]Group{g})
		if got := calls.applied[len(calls.applied)-1]; got != want {
			t.Fatalf("forwarding to %s, want %s", got, want)
		}
	}
	step("tg7:mft2:1")
	m.entries[2] = relayEndRTT(2, true, slow)
	step("tg7:mft3:1")
	m.entries[3] = relayEnd(3, false)
	step("tg7:mft1,mft2:1")
}

func TestGroupsFollowTheTunnelsThatAnswer(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	m.entries = map[int]*entry{1: relayEnd(1, true), 2: relayEnd(2, true), 3: relayEnd(3, true)}
	forwards := []PortForward{{Listen: "443", Proto: ProtoTCP}}
	failover := Group{ID: 1, Name: "fo", Mode: ModeFailover, Members: []int{2, 1}, Forwards: forwards, Enabled: true}
	balance := Group{ID: 2, Name: "lb", Mode: ModeBalance, Members: []int{1, 2, 3}, Forwards: forwards, Enabled: true}

	m.ReconcileGroups([]Group{failover, balance})
	want := []string{"tg1:mft2:1", "tg2:mft1,mft2,mft3:1"}
	if strings.Join(calls.applied, " ") != strings.Join(want, " ") {
		t.Fatalf("applied %v, want %v", calls.applied, want)
	}
	m.ReconcileGroups([]Group{failover, balance})
	if len(calls.applied) != 2 {
		t.Fatalf("rules were rewritten with nothing changed: %v", calls.applied)
	}

	m.entries[2] = relayEnd(2, false)
	m.ReconcileGroups([]Group{failover, balance})
	want = append(want, "tg1:mft1:1", "tg2:mft1,mft3:1")
	if strings.Join(calls.applied, " ") != strings.Join(want, " ") {
		t.Fatalf("after tunnel 2 stopped answering: %v, want %v", calls.applied, want)
	}

	for _, id := range []int{1, 3} {
		m.entries[id] = relayEnd(id, false)
	}
	m.ReconcileGroups([]Group{failover, balance})
	want = append(want, "tg1:mft2:1", "tg2:mft1,mft2,mft3:1")
	if strings.Join(calls.applied, " ") != strings.Join(want, " ") {
		t.Fatalf("with no tunnel answering the ports went to %v, want back to every member", calls.applied)
	}

	m.ReconcileGroups([]Group{failover})
	if strings.Join(calls.removed, " ") != "tg2" {
		t.Fatalf("removed %v, want the dropped group's rules", calls.removed)
	}
}

func TestNormalizeGroupNeedsTwoTunnelsAndAPort(t *testing.T) {
	if _, err := NormalizeGroup(Group{Name: "g", Members: []int{1, 1}, Forwards: []PortForward{{Listen: "443"}}}); err == nil {
		t.Fatal("a group of one tunnel was taken")
	}
	if _, err := NormalizeGroup(Group{Name: "g", Members: []int{1, 2}}); err == nil {
		t.Fatal("a group without ports was taken")
	}
	g, err := NormalizeGroup(Group{Name: " g ", Members: []int{1, 2}, Forwards: []PortForward{{Listen: "443"}}})
	if err != nil || g.Mode != ModeFailover || g.Name != "g" || g.Forwards[0].Proto != ProtoTCP {
		t.Fatalf("normalized %+v %v", g, err)
	}
}

func TestBackupsCarryTheGroupOnlyWhenNoMemberAnswers(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	m.entries = map[int]*entry{1: relayEnd(1, true), 2: relayEnd(2, true), 3: relayEnd(3, true), 4: relayEnd(4, true)}
	forwards := []PortForward{{Listen: "443", Proto: ProtoTCP}}
	g := Group{ID: 5, Name: "lb", Mode: ModeBalance, Members: []int{1, 2}, Backups: []int{3, 4}, Forwards: forwards, Enabled: true}
	step := func(want string) {
		t.Helper()
		m.ReconcileGroups([]Group{g})
		if got := calls.applied[len(calls.applied)-1]; got != want {
			t.Fatalf("forwarding to %s, want %s", got, want)
		}
	}
	step("tg5:mft1,mft2:1")
	m.entries[1] = relayEnd(1, false)
	step("tg5:mft2:1")
	m.entries[2] = relayEnd(2, false)
	step("tg5:mft3,mft4:1")
	g.Mode = ModeFailover
	step("tg5:mft3:1")
	m.entries[3] = relayEnd(3, false)
	step("tg5:mft4:1")
	// Nothing answers: every primary member, so a probe that cannot run never takes the ports away.
	m.entries[4] = relayEnd(4, false)
	g.Mode = ModeBalance
	step("tg5:mft1,mft2:1")
	m.entries[2] = relayEnd(2, true)
	step("tg5:mft2:1")
}

func TestStickyGroupHashesTheClientsAddress(t *testing.T) {
	var sticky []bool
	prev := applyGroupForwards
	applyGroupForwards = func(_ string, _ []egress.Target, _ []egress.PortForward, _, s bool) error {
		sticky = append(sticky, s)
		return nil
	}
	t.Cleanup(func() { applyGroupForwards = prev })
	m := newManager(t.TempDir(), func() string { return "" })
	m.entries = map[int]*entry{1: relayEnd(1, true), 2: relayEnd(2, true)}
	m.ReconcileGroups([]Group{{ID: 1, Name: "ipsec", Mode: ModeBalance, Members: []int{1, 2}, Sticky: true, Forwards: []PortForward{{Listen: "500", Proto: ProtoUDP}}, Enabled: true}})
	if len(sticky) != 1 || !sticky[0] {
		t.Fatalf("sticky passed as %v", sticky)
	}
}

func TestNormalizeGroupKeepsBackupsApartFromMembers(t *testing.T) {
	g, err := NormalizeGroup(Group{Name: "g", Members: []int{1}, Backups: []int{2, 1, 2, 0}, Forwards: []PortForward{{Listen: "443"}}})
	if err != nil {
		t.Fatalf("one member and one backup: %v", err)
	}
	if len(g.Members) != 1 || len(g.Backups) != 1 || g.Backups[0] != 2 {
		t.Fatalf("normalized members %v backups %v", g.Members, g.Backups)
	}
	if _, err := NormalizeGroup(Group{Name: "g", Backups: []int{1, 2}, Forwards: []PortForward{{Listen: "443"}}}); err == nil {
		t.Fatal("a group of backups alone was taken")
	}
	many := make([]int, 17)
	for i := range many {
		many[i] = i + 1
	}
	if _, err := NormalizeGroup(Group{Name: "g", Members: many[:10], Backups: many[10:], Forwards: []PortForward{{Listen: "443"}}}); err == nil {
		t.Fatal("17 tunnels were taken")
	}
}

// A group forwards with nftables whatever its tunnels are: UDP alone and ESP go, a remapped range cannot.
func TestGroupForwardsAreRulesOfTheRelayItself(t *testing.T) {
	g, err := NormalizeGroup(Group{Name: "ipsec", Members: []int{1, 2}, Forwards: []PortForward{{Listen: "500", Proto: ProtoUDP}, {Listen: "4500", Proto: ProtoUDP}, {Proto: ProtoESP}}})
	if err != nil || len(g.Forwards) != 3 {
		t.Fatalf("UDP alone and ESP in a group: %+v %v", g.Forwards, err)
	}
	if _, err := NormalizeGroup(Group{Name: "g", Members: []int{1, 2}, Forwards: []PortForward{{Listen: "1000-1009", Target: "2000-2009"}}}); err == nil {
		t.Fatal("a remapped range was taken, which the group's rules would send to the same ports")
	}
}

// A group's TCP ports went to a tunnel whose ICMP answered while its TCP did not; each group
// now judges its tunnels by the protocols it forwards.
func TestGroupsJudgeTunnelsByTheProtocolsTheyForward(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	tcpDead := relayEnd(1, true)
	tcpDead.prober.paths = append(tcpDead.prober.paths, probed(PathTCP, false, 0), probed(PathUDP, true, 20*time.Millisecond))
	m.entries = map[int]*entry{1: tcpDead, 2: relayEnd(2, true)}
	web := Group{ID: 1, Name: "web", Mode: ModeBalance, Members: []int{1, 2}, Forwards: []PortForward{{Listen: "443", Proto: ProtoTCP}}, Enabled: true}
	dns := Group{ID: 2, Name: "dns", Mode: ModeBalance, Members: []int{1, 2}, Forwards: []PortForward{{Listen: "53", Proto: ProtoUDP}}, Enabled: true}
	m.ReconcileGroups([]Group{web, dns})
	if got := strings.Join(calls.applied, " "); got != "tg1:mft2:1 tg2:mft1,mft2:1" {
		t.Fatalf("applied %s, want TCP only on mft2 and UDP on both", got)
	}
}

// writeConnected stands in for the metrics BackPack writes once its control channel is up.
func writeConnected(t *testing.T, m *Manager, id int) {
	t.Helper()
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.metricsPath(id), []byte(`{"connected":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Reverse relay ends had no tunnel address and could not join a group; one now listens for the
// group's ports on its own address of the group interface, and the group's DNAT sends it a share.
func TestReverseRelayEndsJoinAGroupBesideAKernelLink(t *testing.T) {
	calls := fakeGroupRules(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "backpack")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := newManager(filepath.Join(dir, "tunnels"), func() string { return script })
	t.Cleanup(m.StopAll)
	reverse := normalized(t, Tunnel{ID: 4, Name: "r", Kind: KindReverse, Role: RoleServer, Enabled: true, Settings: TunnelSettings{
		Transport: "tcpmux", Port: 8443, Token: "0123456789abcdef0123",
	}})
	if !CanJoinGroup(reverse) {
		t.Fatal("a reverse relay end cannot join a group")
	}
	target := probeTarget{echo: netip.AddrPortFrom(healthListenAddr(4), HealthPort), tcp: true}
	m.entries = map[int]*entry{1: relayEnd(1, true), 4: {t: reverse, prober: fakeProber(target, probed(PathTCP, true, 30*time.Millisecond))}}
	writeConnected(t, m, 4)
	g := Group{ID: 3, Name: "mixed", Mode: ModeBalance, Members: []int{1, 4}, Forwards: []PortForward{{Listen: "443", Target: "2096", Proto: ProtoBoth}}, Enabled: true}
	m.ReconcileGroups([]Group{g})

	if e := m.entries[4]; e.err != nil {
		t.Fatalf("the reverse end did not take the group's ports: %v", e.err)
	}
	if calls.addrs != "[169.254.64.4]" {
		t.Fatalf("group interface given %s", calls.addrs)
	}
	config, err := os.ReadFile(m.configPath(4))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"169.254.64.4:443=127.0.0.1:2096"`, `"127.77.0.4:61990=127.0.0.1:61990"`, "accept_udp = true"} {
		if !strings.Contains(string(config), want) {
			t.Fatalf("the reverse end's config lacks %s:\n%s", want, config)
		}
	}
	// Serving the group restarted BackPack with UDP, so a new prober took over the end; what its
	// first echo met is the restart, so the group is judged once it answers, on the next run.
	e := m.entries[4]
	if e.prober == nil || !e.prober.target.udp || !e.prober.target.tcp {
		t.Fatal("the reverse end now forwards UDP for the group, so its UDP path must be probed")
	}
	e.prober.stop()
	e.prober = fakeProber(e.prober.target, probed(PathTCP, true, 30*time.Millisecond), probed(PathUDP, true, 30*time.Millisecond))
	m.ReconcileGroups([]Group{g})
	if got := calls.applied[len(calls.applied)-1]; got != "tg3:mft1,169.254.64.4:2" {
		t.Fatalf("applied %v, want the link and the reverse end's group address last", calls.applied)
	}

	m.ReconcileGroups(nil)
	if calls.addrs != "[]" || strings.Join(calls.removed, " ") != "tg3" {
		t.Fatalf("the group was dropped but the interface keeps %s and removed %v", calls.addrs, calls.removed)
	}
	if config, _ := os.ReadFile(m.configPath(4)); strings.Contains(string(config), "169.254.64.4") {
		t.Fatalf("the reverse end still listens for a group it left:\n%s", config)
	}
}
