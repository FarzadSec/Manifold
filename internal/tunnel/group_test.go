package tunnel

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
)

type groupCalls struct {
	applied []string
	removed []string
	addrs   string
	sets    []egress.Balance
	// cut is what was let go: protocol and address.
	cut []string
	// settled counts how often every connection of the host was read, and whileReading runs meanwhile.
	settled      int
	whileReading func()
}

func (c *groupCalls) reading() {
	if c.whileReading != nil {
		c.whileReading()
	}
}

// picksOf writes where a set sends each protocol: tcp>1,2 udp>2.
func picksOf(b egress.Balance) string {
	var out []string
	for _, proto := range []string{ProtoTCP, ProtoUDP, ProtoESP} {
		if shares := b.Picks[proto]; len(shares) > 0 {
			out = append(out, proto+">"+strings.Trim(strings.ReplaceAll(fmt.Sprint(idsOf(shares)), " ", ","), "[]"))
		}
	}
	return strings.Join(out, " ")
}

func fakeGroupRules(t *testing.T) *groupCalls {
	t.Helper()
	calls := &groupCalls{}
	prevApply, prevRemove, prevForget := applyGroupForwards, removeGroupForwards, forgetGroupFlows
	applyGroupForwards = func(b egress.Balance) (func(), error) {
		calls.applied = append(calls.applied, b.Owner+" "+picksOf(b))
		calls.sets = append(calls.sets, b)
		return func() {
			calls.settled++
			calls.reading()
		}, nil
	}
	forgetGroupFlows = func(rules []egress.PortForward, gone []netip.Addr) int {
		for _, a := range gone {
			calls.cut = append(calls.cut, rules[0].Proto+" "+a.String())
		}
		calls.reading()
		return len(gone)
	}
	removeGroupForwards = func(owner string) { calls.removed = append(calls.removed, owner) }
	prevAddrs := applyGroupAddrs
	applyGroupAddrs = func(addrs []netip.Addr) error {
		calls.addrs = fmt.Sprint(addrs)
		return nil
	}
	t.Cleanup(func() {
		applyGroupForwards, removeGroupForwards, forgetGroupFlows, applyGroupAddrs = prevApply, prevRemove, prevForget, prevAddrs
	})
	return calls
}

func (c *groupCalls) last() string {
	if len(c.applied) == 0 {
		return ""
	}
	return c.applied[len(c.applied)-1]
}

// later moves a group's clock on, as if d had passed since each member's last fall.
func later(m *Manager, id int, d time.Duration) {
	for _, protos := range m.groups[id].health {
		for _, s := range protos {
			s.fell = s.fell.Add(-d)
			if !s.until.IsZero() {
				s.until = s.until.Add(-d)
			}
		}
	}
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
		if got := calls.last(); got != want {
			t.Fatalf("forwarding to %s, want %s", got, want)
		}
	}
	step("tg7 udp>2")
	m.entries[2] = relayEndRTT(2, true, slow)
	step("tg7 udp>3")
	m.entries[3] = relayEnd(3, false)
	step("tg7 udp>1,2")
	if len(calls.cut) != 1 || calls.cut[0] != "udp 10.83.0.2" {
		t.Fatalf("let go of %v; want only the dead backup's, the degraded members still carry theirs", calls.cut)
	}
}

func TestGroupsFollowTheTunnelsThatAnswer(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	m.entries = map[int]*entry{1: relayEnd(1, true), 2: relayEnd(2, true), 3: relayEnd(3, true)}
	forwards := []PortForward{{Listen: "443", Proto: ProtoTCP}}
	failover := Group{ID: 1, Name: "fo", Mode: ModeFailover, Members: []int{2, 1}, Forwards: forwards, Enabled: true}
	balance := Group{ID: 2, Name: "lb", Mode: ModeBalance, Members: []int{1, 2, 3}, Forwards: forwards, Enabled: true}

	m.ReconcileGroups([]Group{failover, balance})
	want := []string{"tg1 tcp>2", "tg2 tcp>1,2,3"}
	if strings.Join(calls.applied, "|") != strings.Join(want, "|") {
		t.Fatalf("applied %v, want %v", calls.applied, want)
	}
	m.ReconcileGroups([]Group{failover, balance})
	if len(calls.applied) != 2 {
		t.Fatalf("rules were rewritten with nothing changed: %v", calls.applied)
	}

	m.entries[2] = relayEnd(2, false)
	m.ReconcileGroups([]Group{failover, balance})
	want = append(want, "tg1 tcp>1", "tg2 tcp>1,3")
	if strings.Join(calls.applied, "|") != strings.Join(want, "|") {
		t.Fatalf("after tunnel 2 stopped answering: %v, want %v", calls.applied, want)
	}
	if strings.Join(calls.cut, "|") != "tcp 10.82.0.2|tcp 10.82.0.2" {
		t.Fatalf("let go of %v, want each group's connections on tunnel 2", calls.cut)
	}

	// Nothing answers: each group stays where it was rather than go back to a tunnel known dead.
	for _, id := range []int{1, 3} {
		m.entries[id] = relayEnd(id, false)
	}
	calls.cut = nil
	m.ReconcileGroups([]Group{failover, balance})
	if len(calls.applied) != len(want) || len(calls.cut) != 0 {
		t.Fatalf("with no tunnel answering the rules became %v and %v was cut, want both left alone", calls.applied, calls.cut)
	}
	if st := m.GroupStatuses(); st[0].Members[1].Protocols[0].Reason != "lastResort" {
		t.Fatalf("the group's page says %+v of the tunnel it stays on", st[0].Members[1].Protocols)
	}
	// The first to answer takes everything at once, however lately it fell.
	m.entries[2] = relayEnd(2, true)
	m.ReconcileGroups([]Group{failover, balance})
	want = append(want, "tg1 tcp>2", "tg2 tcp>2")
	if strings.Join(calls.applied, "|") != strings.Join(want, "|") {
		t.Fatalf("after tunnel 2 came back alone: %v, want %v", calls.applied, want)
	}

	m.ReconcileGroups([]Group{failover})
	if strings.Join(calls.removed, " ") != "tg2" {
		t.Fatalf("removed %v, want the dropped group's rules", calls.removed)
	}
}

// A tunnel that dies and comes back every few seconds took new connections each time, only to drop them.
func TestATunnelThatComesBackWaitsAndABouncingOneWaitsLonger(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	m.entries = map[int]*entry{1: relayEnd(1, true), 2: relayEnd(2, true)}
	g := Group{ID: 3, Name: "fo", Mode: ModeFailover, Members: []int{1, 2}, Forwards: []PortForward{{Listen: "443", Proto: ProtoTCP}}, Enabled: true}
	see := func(up bool, want string) {
		t.Helper()
		m.entries[1] = relayEnd(1, up)
		m.ReconcileGroups([]Group{g})
		if got := calls.last(); got != "tg3 tcp>"+want {
			t.Fatalf("first tunnel up %v: %s, want tunnel %s", up, got, want)
		}
	}
	see(true, "1")
	wait := 15 * time.Second
	for range 3 {
		see(false, "2")
		see(true, "2")
		if p := m.GroupStatuses()[0].Members[0].Protocols[0]; p.Reason != "recovering" || p.Until < time.Now().UnixMilli() {
			t.Fatalf("the page says %+v of a tunnel that just came back", p)
		}
		later(m, 3, wait-time.Second)
		see(true, "2")
		later(m, 3, time.Second)
		see(true, "1")
		wait *= 2
	}
	why := []string{}
	for _, sw := range m.GroupStatuses()[0].Switches {
		why = append(why, fmt.Sprintf("%s %v>%v %d", sw.Why, sw.From, sw.To, sw.Tunnel))
	}
	if got := strings.Join(why[:2], "|"); got != "recovered [2]>[1] 1|down [1]>[2] 1" || why[len(why)-1] != "start []>[1] 0" {
		t.Fatalf("the log says %v", why)
	}
}

// A panel that restarts has measured nothing yet: it sent every connection to a dead tunnel until its first echoes were lost.
func TestARestartedPanelLeavesTheGroupUntilItHasMeasured(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	m.present, m.looked = presentTables(t, "manifold_tg4"), true
	unmeasured := func(id int) *entry {
		e := relayEnd(id, true)
		e.prober = fakeProber(probeTarget{}, &pathProbe{proto: PathICMP})
		return e
	}
	m.entries = map[int]*entry{1: unmeasured(1), 2: unmeasured(2)}
	g := Group{ID: 4, Name: "fo", Mode: ModeFailover, Members: []int{1, 2}, Forwards: []PortForward{{Listen: "443", Proto: ProtoTCP}}, Enabled: true}
	m.ReconcileGroups([]Group{g})
	m.entries[2] = relayEnd(2, true)
	m.ReconcileGroups([]Group{g})
	if len(calls.applied) != 0 || len(calls.removed) != 0 {
		t.Fatalf("the rules in place were changed to %v before the first tunnel was measured", calls.applied)
	}
	m.entries[1] = relayEnd(1, false)
	m.ReconcileGroups([]Group{g})
	if got := calls.last(); got != "tg4 tcp>2" {
		t.Fatalf("once measured the group went to %s, want tunnel 2", got)
	}
}

func TestADrainedMemberTakesNothingNewAndKeepsWhatItHas(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	m.entries = map[int]*entry{1: relayEnd(1, true), 2: relayEnd(2, true)}
	g := Group{ID: 5, Name: "lb", Mode: ModeBalance, Members: []int{1, 2}, Forwards: []PortForward{{Listen: "443", Proto: ProtoTCP}}, Enabled: true}
	m.ReconcileGroups([]Group{g})
	g.Draining = []int{1}
	m.ReconcileGroups([]Group{g})
	if got := calls.last(); got != "tg5 tcp>2" || len(calls.cut) != 0 || len(calls.sets[len(calls.sets)-1].Members) != 2 {
		t.Fatalf("drained: %s, cut %v; want new connections on tunnel 2 alone and tunnel 1's left in place", got, calls.cut)
	}
	if sw := m.GroupStatuses()[0].Switches[0]; sw.Why != "drained" || sw.Tunnel != 1 {
		t.Fatalf("the log says %+v", sw)
	}
	// Rather the one being emptied than none at all.
	m.entries[2] = relayEnd(2, false)
	m.ReconcileGroups([]Group{g})
	if got := calls.last(); got != "tg5 tcp>1" {
		t.Fatalf("with every other tunnel down: %s, want the drained one", got)
	}
	if n := m.CutGroupMember(5, 1); n != 1 || calls.cut[len(calls.cut)-1] != "tcp 10.81.0.2" {
		t.Fatalf("cutting the drained tunnel's connections let go of %v", calls.cut)
	}
}

func TestWeightsAreTheAdminsInTheOrderOfTheMembers(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	m.entries = map[int]*entry{1: relayEnd(1, true), 2: relayEnd(2, true), 3: relayEnd(3, true)}
	g, err := NormalizeGroup(Group{ID: 6, Name: "w", Mode: ModeWeighted, Members: []int{3, 1, 3, 2}, Weights: []int{70, 20, 99, 10}, Forwards: []PortForward{{Listen: "443"}}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	m.ReconcileGroups([]Group{g})
	want := []egress.Share{{Member: 3, Weight: 70}, {Member: 1, Weight: 20}, {Member: 2, Weight: 10}}
	if got := calls.sets[0].Picks[ProtoTCP]; !slices.Equal(got, want) {
		t.Fatalf("shares %v, want %v", got, want)
	}
	if share := m.GroupStatuses()[0].Members[0].Protocols[0].Share; share != 70 {
		t.Fatalf("tunnel 3 is shown with %v %% of new connections, want 70", share)
	}
	for _, bad := range [][]int{{50}, {0, 1, 1}, {101, 1, 1}} {
		if _, err := NormalizeGroup(Group{Name: "w", Mode: ModeWeighted, Members: []int{1, 2, 3}, Weights: bad, Forwards: []PortForward{{Listen: "443"}}}); err == nil {
			t.Errorf("weights %v for three tunnels were taken", bad)
		}
	}
}

// A relay with 200,000 connections took half a second to read them, two times a minute, because the measured
// weights had moved a little; and whoever asked how the tunnels do, or a failover, waited for it.
func TestAGroupReadsTheConnectionsOnlyWhenItsPortsOrTunnelsChange(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	m.entries = map[int]*entry{1: relayEnd(1, true), 2: relayEnd(2, true), 3: relayEnd(3, true)}
	calls.whileReading = func() {
		answered := make(chan struct{})
		go func() { m.Statuses(); close(answered) }()
		select {
		case <-answered:
		case <-time.After(2 * time.Second):
			t.Error("the manager is held while the connections are read")
		}
	}
	g := Group{ID: 6, Name: "w", Mode: ModeWeighted, Members: []int{1, 2}, Weights: []int{70, 30}, Forwards: []PortForward{{Listen: "443", Proto: ProtoTCP}}, Enabled: true}
	for _, step := range []struct {
		name             string
		change           func()
		applied, settled int
	}{
		{"a new group", func() {}, 1, 1},
		{"other weights", func() { g.Weights = []int{69, 31} }, 2, 1},
		{"another port", func() { g.Forwards = []PortForward{{Listen: "8443", Proto: ProtoTCP}} }, 3, 2},
		{"another tunnel", func() { g.Members = []int{1, 3} }, 4, 3},
		{"rules a reload flushed", func() { m.present, m.looked = presentTables(t), true; m.missGroupsLocked() }, 5, 4},
	} {
		step.change()
		m.ReconcileGroups([]Group{g})
		if len(calls.applied) != step.applied || calls.settled != step.settled {
			t.Fatalf("after %s the rules were written %d times and the connections read %d times, want %d and %d", step.name, len(calls.applied), calls.settled, step.applied, step.settled)
		}
	}
	if m.CutGroupMember(6, 1) != 1 {
		t.Fatal("nothing was cut of a tunnel the admin empties")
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
		if got := calls.last(); got != want {
			t.Fatalf("forwarding to %s, want %s", got, want)
		}
	}
	step("tg5 tcp>1,2")
	m.entries[1] = relayEnd(1, false)
	step("tg5 tcp>2")
	m.entries[2] = relayEnd(2, false)
	step("tg5 tcp>3,4")
	g.Mode = ModeFailover
	step("tg5 tcp>3")
	m.entries[3] = relayEnd(3, false)
	step("tg5 tcp>4")
	m.entries[4] = relayEnd(4, false)
	g.Mode = ModeBalance
	step("tg5 tcp>4")
	m.entries[2] = relayEnd(2, true)
	step("tg5 tcp>2")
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

// A group forwards with nftables whatever its tunnels are: UDP alone, ESP and a range moved to other
// ports go; a machine behind one origin is not there behind the others.
func TestGroupForwardsAreRulesOfTheRelayItself(t *testing.T) {
	g, err := NormalizeGroup(Group{Name: "ipsec", Members: []int{1, 2}, Forwards: []PortForward{{Listen: "500", Proto: ProtoUDP}, {Listen: "4500", Proto: ProtoUDP}, {Proto: ProtoESP}}})
	if err != nil || len(g.Forwards) != 3 {
		t.Fatalf("UDP alone and ESP in a group: %+v %v", g.Forwards, err)
	}
	if g, err = NormalizeGroup(Group{Name: "g", Members: []int{1, 2}, Forwards: []PortForward{{Listen: "1000-1009", Target: "2000-2009"}}}); err != nil || g.Forwards[0].Target != "2000-2009" {
		t.Fatalf("a range moved to other ports: %+v %v", g.Forwards, err)
	}
	if _, err := NormalizeGroup(Group{Name: "g", Members: []int{1, 2}, Forwards: []PortForward{{Listen: "443", Host: "192.168.1.5"}}}); err == nil {
		t.Fatal("a group took a port for a machine behind its origins")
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
	if got := strings.Join(calls.applied, " "); got != "tg1 tcp>2 tg2 udp>1,2" {
		t.Fatalf("applied %s, want TCP only on tunnel 2 and UDP on both", got)
	}
	// One group of both protocols was judged by the worse of the two, and left a tunnel idle for the other.
	both := Group{ID: 3, Name: "both", Mode: ModeBalance, Members: []int{1, 2}, Forwards: []PortForward{{Listen: "8443", Proto: ProtoBoth}}, Enabled: true}
	m.ReconcileGroups([]Group{both})
	if got := calls.last(); got != "tg3 tcp>2 udp>1,2" {
		t.Fatalf("applied %s, want each protocol on the tunnels that carry it", got)
	}
}

// IKE, NAT traversal and ESP of one client belong together, so ESP goes where UDP does.
func TestESPFollowsUDP(t *testing.T) {
	calls := fakeGroupRules(t)
	m := newManager(t.TempDir(), func() string { return "" })
	udpDead := relayEnd(1, true)
	udpDead.prober.paths = append(udpDead.prober.paths, probed(PathUDP, false, 0))
	m.entries = map[int]*entry{1: udpDead, 2: relayEnd(2, true)}
	g := Group{
		ID: 1, Name: "ipsec", Mode: ModeBalance, Members: []int{1, 2}, Sticky: true, Enabled: true,
		Forwards: []PortForward{{Listen: "500", Proto: ProtoUDP}, {Listen: "4500", Proto: ProtoUDP}, {Proto: ProtoESP}},
	}
	m.ReconcileGroups([]Group{g})
	if got := calls.last(); got != "tg1 udp>2 esp>2" || !calls.sets[0].Sticky {
		t.Fatalf("applied %s, sticky %v; want ESP beside UDP on tunnel 2", got, calls.sets[0].Sticky)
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
	later(m, 3, time.Minute)
	m.ReconcileGroups([]Group{g})
	last := calls.sets[len(calls.sets)-1]
	if picksOf(last) != "tcp>1,4 udp>1,4" || !last.Members[1].Local || last.Members[1].Addr.String() != "169.254.64.4" {
		t.Fatalf("applied %+v, want the link and the reverse end's group address last", last)
	}

	// Without the interface the group cannot reach the reverse end: it says so and goes on over the link.
	applied := len(calls.applied)
	prevAddrs := applyGroupAddrs
	applyGroupAddrs = func([]netip.Addr) error { return errors.New("no dummy interfaces here") }
	m.groupAddrs = "-"
	m.ReconcileGroups([]Group{g})
	st := m.GroupStatuses()[0]
	if calls.last() != "tg3 tcp>1 udp>1" || len(calls.applied) != applied+1 || st.Error != "no dummy interfaces here" || st.Members[1].Protocols[0].Reason != "unfit" {
		t.Fatalf("without the group interface: applied %v, status %+v", calls.applied, st)
	}
	alone := g
	alone.Members = []int{4}
	m.ReconcileGroups([]Group{alone})
	if len(m.GroupStatuses()) != 1 || strings.Join(calls.removed, " ") != "tg3" {
		t.Fatalf("a group with no tunnel to run on: status %+v, removed %v", m.GroupStatuses(), calls.removed)
	}
	calls.removed, applyGroupAddrs = nil, prevAddrs

	m.ReconcileGroups(nil)
	if calls.addrs != "[]" || strings.Join(calls.removed, " ") != "tg3" {
		t.Fatalf("the group was dropped but the interface keeps %s and removed %v", calls.addrs, calls.removed)
	}
	if config, _ := os.ReadFile(m.configPath(4)); strings.Contains(string(config), "169.254.64.4") {
		t.Fatalf("the reverse end still listens for a group it left:\n%s", config)
	}
}
