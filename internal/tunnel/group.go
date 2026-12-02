package tunnel

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// How a group spreads its ports over its tunnels.
const (
	// ModeFailover sends everything to the first member that answers, in order.
	ModeFailover = "failover"
	// ModeBalance gives each new connection to the next member that answers.
	ModeBalance = "balance"
)

// Group is a set of this relay's tunnels to several origins that share forwarded ports.
type Group struct {
	ID      int
	Name    string
	Mode    string
	Members []int
	// Backups carry the ports only while no member answers; Sticky keeps each client on one tunnel.
	Backups  []int
	Sticky   bool
	Forwards []PortForward
	Enabled  bool
}

// NormalizeGroup fills defaults and checks a group before it is saved.
func NormalizeGroup(g Group) (Group, error) {
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" || len(g.Name) > 64 {
		return g, errors.New("tunnel: a group name is 1 to 64 characters")
	}
	if g.Mode == "" {
		g.Mode = ModeFailover
	}
	if g.Mode != ModeFailover && g.Mode != ModeBalance {
		return g, fmt.Errorf("tunnel: mode %q must be %s or %s", g.Mode, ModeFailover, ModeBalance)
	}
	members := make([]int, 0, len(g.Members))
	for _, id := range g.Members {
		if id > 0 && !slices.Contains(members, id) {
			members = append(members, id)
		}
	}
	backups := make([]int, 0, len(g.Backups))
	for _, id := range g.Backups {
		if id > 0 && !slices.Contains(members, id) && !slices.Contains(backups, id) {
			backups = append(backups, id)
		}
	}
	if len(members) == 0 || len(members)+len(backups) < 2 || len(members)+len(backups) > 16 {
		return g, errors.New("tunnel: a group joins 2 to 16 tunnels, at least one of them not a backup")
	}
	g.Members, g.Backups = members, backups
	// A group's ports are DNAT rules to its tunnels' addresses, as a kernel link's are.
	forwards, err := normalizeForwards(KindGRE, "", g.Forwards)
	if err != nil {
		return g, err
	}
	if len(forwards) == 0 {
		return g, errors.New("tunnel: a group forwards at least one port")
	}
	g.Forwards = forwards
	return g, nil
}

// ListenPorts are the ports a group takes on the relay.
func (g Group) ListenPorts() map[int]string {
	return Tunnel{Role: RoleServer, Settings: TunnelSettings{Forwards: g.Forwards}}.ListenPorts()
}

// CanJoinGroup reports whether a tunnel end can carry a group's ports: a relay end with an
// interface and an address on the far side, or a reverse relay end, which listens for them.
func CanJoinGroup(t Tunnel) bool {
	if t.Kind == KindReverse {
		_, ok := groupListenAddr(t.ID)
		return t.Role == RoleServer && ok
	}
	return t.Role == RoleServer && t.HasInterface()
}

// CanCarryRelayGroup reports whether this panel's end can be named in a group it places on the
// relay: the relay then balances over its own end of the same tunnel.
func CanCarryRelayGroup(t Tunnel) bool {
	return t.Role == RoleClient && (t.HasInterface() || t.Kind == KindReverse)
}

// groupDevice holds an address per reverse relay end in a group. Link-local, unlike 127.0.0.0/8,
// it is reached by DNAT without route_localnet.
const groupDevice = "mfgroups"

func groupListenAddr(id int) (netip.Addr, bool) {
	if id < 1 || id >= 1<<14 {
		return netip.Addr{}, false
	}
	return netip.AddrFrom4([4]byte{169, 254, byte(64 + id>>8), byte(id)}), true
}

// groupMappings are a group's ports as a reverse relay end serves them on addr: the same port,
// sent to the client end's target, so the group's DNAT only changes the address.
func groupMappings(addr netip.Addr, forwards []PortForward) (out []string, udp bool) {
	for _, f := range forwards {
		if f.Proto == ProtoESP {
			continue
		}
		udp = udp || f.Proto == ProtoUDP || f.Proto == ProtoBoth
		listen := addr.String() + ":" + f.Listen
		switch {
		case strings.Contains(f.Listen, "-"):
			out = append(out, listen)
		case f.Target != "":
			out = append(out, listen+"=127.0.0.1:"+f.Target)
		default:
			out = append(out, listen+"=127.0.0.1:"+f.Listen)
		}
	}
	return out, udp
}

// applyGroupAddrs gives the group interface exactly addrs, making it first and removing it
// when none is left; tests replace it.
var applyGroupAddrs = func(addrs []netip.Addr) error {
	_, missing := host.read(sysNet(groupDevice, "ifindex"))
	if len(addrs) == 0 {
		if missing == nil {
			_, _ = host.run("ip", "link", "del", "dev", groupDevice)
		}
		return nil
	}
	if missing != nil {
		for _, args := range [][]string{{"link", "add", groupDevice, "type", "dummy"}, {"link", "set", "dev", groupDevice, "up"}} {
			if out, err := host.run("ip", args...); err != nil {
				return fmt.Errorf("tunnel: ip %s: %w (%s)", strings.Join(args, " "), err, out)
			}
		}
	}
	out, err := host.run("ip", "-4", "-o", "addr", "show", "dev", groupDevice)
	if err != nil {
		return fmt.Errorf("tunnel: reading %s: %w (%s)", groupDevice, err, out)
	}
	var have []netip.Addr
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		for i := 0; i+1 < len(fields); i++ {
			if p, err := netip.ParsePrefix(fields[i+1]); fields[i] == "inet" && err == nil {
				have = append(have, p.Addr())
			}
		}
	}
	for _, a := range have {
		if !slices.Contains(addrs, a) {
			_, _ = host.run("ip", "addr", "del", a.String()+"/32", "dev", groupDevice)
		}
	}
	for _, a := range addrs {
		if slices.Contains(have, a) {
			continue
		}
		if out, err := host.run("ip", "addr", "add", a.String()+"/32", "dev", groupDevice); err != nil {
			return fmt.Errorf("tunnel: ip addr add %s dev %s: %w (%s)", a, groupDevice, err, out)
		}
	}
	return nil
}

func groupOwner(id int) string { return fmt.Sprintf("tg%d", id) }

// How well a group's tunnel carries traffic now, best last; a plain int, so the API
// type generator, which reads this package, has nothing new to describe.
const (
	carryDown = iota
	carryDegraded
	carryUp
)

// chooseTargets is what a group forwards to now: the members fully up, else the backups that are, else
// the members and then the backups that answer with loss or delay, else every member, so a probe that
// cannot run never takes the ports away; failover takes the first.
func chooseTargets(mode string, members, backups []egress.Target, memberHealth, backupHealth []int) []egress.Target {
	var live []egress.Target
	for _, step := range []struct {
		targets []egress.Target
		health  []int
		want    int
	}{
		{members, memberHealth, carryUp},
		{backups, backupHealth, carryUp},
		{members, memberHealth, carryDegraded},
		{backups, backupHealth, carryDegraded},
	} {
		if live = withHealth(step.targets, step.health, step.want); len(live) > 0 {
			break
		}
	}
	if len(live) == 0 {
		live = slices.Clone(members)
	}
	if mode == ModeFailover {
		return live[:1]
	}
	return live
}

func withHealth(targets []egress.Target, health []int, want int) []egress.Target {
	var live []egress.Target
	for i, t := range targets {
		if health[i] == want {
			live = append(live, t)
		}
	}
	return live
}

// groupProtocols are the paths a group's ports need; ESP rides a kernel link, judged as a whole.
func groupProtocols(forwards []PortForward) []string {
	var out []string
	for _, f := range forwards {
		for _, p := range []string{PathTCP, PathUDP} {
			if (f.Proto == p || f.Proto == ProtoBoth) && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
		if f.Proto == ProtoESP && !slices.Contains(out, ProtoESP) {
			out = append(out, ProtoESP)
		}
	}
	return out
}

// carryFor is how well an end carries a group's protocols: the worst of their probed paths, so a
// tunnel whose TCP fails is left for TCP ports while its UDP answers; an unprobed path goes by the end.
func (m *Manager) carryFor(e *entry, protos []string) int {
	st := m.statusLocked(e)
	health := carryUp
	for _, proto := range protos {
		state := st.State
		for _, p := range st.Paths {
			if p.Proto == proto && p.State != StateConnecting {
				state = p.State
			}
		}
		switch state {
		case StateUp:
		case StateDegraded:
			health = min(health, carryDegraded)
		default:
			health = carryDown
		}
	}
	return health
}

// groupTargetsLocked lists the tunnels of ids that can carry a group, and how well each carries now;
// a reverse end is reached at its address on the group interface, when that interface is there.
func (m *Manager) groupTargetsLocked(ids []int, protos []string, groupIface bool) ([]egress.Target, []int) {
	var targets []egress.Target
	var health []int
	for _, id := range ids {
		e := m.entries[id]
		if e == nil || e.disabled || e.err != nil || !CanJoinGroup(e.t) {
			continue
		}
		var target egress.Target
		if e.t.Kind == KindReverse {
			addr, _ := groupListenAddr(id)
			if !groupIface || slices.Contains(protos, ProtoESP) {
				continue
			}
			target = egress.Target{Addr: addr, Local: true}
		} else {
			peer, err := netip.ParseAddr(e.t.Settings.PeerIP)
			if err != nil {
				continue
			}
			target = egress.Target{Device: e.t.Device(), Addr: peer}
		}
		targets = append(targets, target)
		health = append(health, m.carryFor(e, protos))
	}
	return targets, health
}

// applyGroupForwards and removeGroupForwards change the relay's rules; tests replace them.
var (
	applyGroupForwards  = egress.ApplyBalancedForwards
	removeGroupForwards = func(owner string) {
		egress.RemoveTables(owner)
		egress.CloseInput(owner)
	}
)

func targetsKey(targets []egress.Target, rules []egress.PortForward, sticky bool) string {
	return fmt.Sprint(targets, rules, sticky)
}

// serveGroupsLocked has each reverse relay end of an enabled group listen for the group's ports
// on its own group address, restarting BackPack only when what it serves changes.
func (m *Manager) serveGroupsLocked(groups []Group) bool {
	served := map[int]extraPorts{}
	for _, g := range groups {
		if !g.Enabled {
			continue
		}
		for _, id := range slices.Concat(g.Members, g.Backups) {
			e := m.entries[id]
			addr, ok := groupListenAddr(id)
			if e == nil || e.disabled || e.t.Kind != KindReverse || !CanJoinGroup(e.t) || !ok {
				continue
			}
			mappings, udp := groupMappings(addr, g.Forwards)
			x := served[id]
			x.mappings, x.udp = append(x.mappings, mappings...), x.udp || udp
			served[id] = x
		}
	}
	var addrs []netip.Addr
	for id := range served {
		addr, _ := groupListenAddr(id)
		addrs = append(addrs, addr)
	}
	slices.SortFunc(addrs, func(a, b netip.Addr) int { return a.Compare(b) })
	ifaceUp := true
	if key := fmt.Sprint(addrs); key != m.groupAddrs {
		if err := applyGroupAddrs(addrs); err != nil {
			logger.Warning("tunnel groups: ", err)
			ifaceUp = false
			m.groupAddrs = "-"
		} else {
			m.groupAddrs = key
		}
	}
	for id, e := range m.entries {
		if e.t.Kind != KindReverse || e.t.Role != RoleServer || e.disabled {
			continue
		}
		want := served[id]
		if slices.Equal(want.mappings, e.grouped.mappings) && want.udp == e.grouped.udp {
			continue
		}
		e.grouped = want
		if e.err = m.ensureChild(e); e.err != nil {
			logger.Warning("tunnel ", id, " (", e.t.Name, "): ", e.err)
		}
		e.ensureProber()
	}
	return ifaceUp
}

// ReconcileGroups points each group's ports at the members that answer now; it is run
// after every tunnel reconcile and on a timer, and changes rules only when the set moves.
func (m *Manager) ReconcileGroups(groups []Group) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.groups == nil {
		m.groups = map[int]string{}
	}
	groupIface := m.serveGroupsLocked(groups)
	wanted := map[int]bool{}
	for _, g := range groups {
		if !g.Enabled {
			continue
		}
		protos := groupProtocols(g.Forwards)
		members, health := m.groupTargetsLocked(g.Members, protos, groupIface)
		backups, backupHealth := m.groupTargetsLocked(g.Backups, protos, groupIface)
		if len(members) == 0 {
			members, health, backups, backupHealth = backups, backupHealth, nil, nil
		}
		if len(members) == 0 {
			continue
		}
		wanted[g.ID] = true
		targets := chooseTargets(g.Mode, members, backups, health, backupHealth)
		rules := portForwards(g.Forwards)
		key := targetsKey(targets, rules, g.Sticky)
		if m.groups[g.ID] == key {
			continue
		}
		if err := applyGroupForwards(groupOwner(g.ID), targets, rules, true, g.Sticky); err != nil {
			logger.Warning("tunnel group ", g.ID, " (", g.Name, "): ", err)
			delete(m.groups, g.ID)
			continue
		}
		if m.groups[g.ID] != "" {
			logger.Info("tunnel group ", g.Name, " now forwards to ", len(targets), " of ", len(members), " tunnels")
		}
		m.groups[g.ID] = key
	}
	for id := range m.groups {
		if !wanted[id] {
			removeGroupForwards(groupOwner(id))
			delete(m.groups, id)
		}
	}
}
