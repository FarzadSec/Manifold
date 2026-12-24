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
	// ModeWeighted gives each member new connections by its weight: the admin's, or, when the group
	// names none, what its latency, loss and load now say it is worth.
	ModeWeighted = "weighted"
)

// weightMax is the largest weight a member takes; the least is 1, and draining takes one out.
const weightMax = 100

// Group is a set of this relay's tunnels to several origins that share forwarded ports.
type Group struct {
	ID      int
	Name    string
	Mode    string
	Members []int
	// Backups carry the ports only while no member answers; Sticky keeps each client on one tunnel.
	Backups []int
	Sticky  bool
	// Weights are the members' in ModeWeighted, in their order; none has them measured.
	Weights []int
	// Draining members and backups take no new connection and keep those they have.
	Draining []int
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
	if g.Mode != ModeFailover && g.Mode != ModeBalance && g.Mode != ModeWeighted {
		return g, fmt.Errorf("tunnel: mode %q must be %s, %s or %s", g.Mode, ModeFailover, ModeBalance, ModeWeighted)
	}
	if g.Mode != ModeWeighted {
		g.Weights = nil
	}
	if len(g.Weights) > 0 && len(g.Weights) != len(g.Members) {
		return g, fmt.Errorf("tunnel: %d weights for %d tunnels: give each one its own, or none to have them measured", len(g.Weights), len(g.Members))
	}
	members := make([]int, 0, len(g.Members))
	var weights []int
	for i, id := range g.Members {
		if id > 0 && !slices.Contains(members, id) {
			members = append(members, id)
			if len(g.Weights) == 0 {
				continue
			}
			if w := g.Weights[i]; w < 1 || w > weightMax {
				return g, fmt.Errorf("tunnel: weight %d must be between 1 and %d", w, weightMax)
			}
			weights = append(weights, g.Weights[i])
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
	g.Members, g.Backups, g.Weights = members, backups, weights
	draining := make([]int, 0, len(g.Draining))
	for _, id := range g.Draining {
		if (slices.Contains(members, id) || slices.Contains(backups, id)) && !slices.Contains(draining, id) {
			draining = append(draining, id)
		}
	}
	g.Draining = draining
	// A group's ports are DNAT rules to its tunnels' addresses, as a kernel link's are.
	forwards, err := normalizeForwards(KindGRE, TunnelSettings{}, g.Forwards)
	if err != nil {
		return g, err
	}
	for _, f := range forwards {
		if f.Host != "" {
			return g, fmt.Errorf("tunnel: port %s of a group goes to the tunnels' far ends, not to a machine behind them", f.Listen)
		}
	}
	if len(forwards) == 0 {
		return g, errors.New("tunnel: a group forwards at least one port")
	}
	g.Forwards = forwards
	return g, nil
}

// Holds are the ports a group takes on the relay.
func (g Group) Holds() []PortHold {
	return Tunnel{Kind: KindGRE, Role: RoleServer, Settings: TunnelSettings{Forwards: g.Forwards}}.Holds()
}

// CanJoinGroup reports whether a tunnel end can carry a group's ports: a relay end with an
// interface and an address on the far side, or a reverse relay end, which listens for them.
func CanJoinGroup(t Tunnel) bool {
	if t.MapsPorts() {
		_, ok := groupListenAddr(t.ID)
		return t.Role == RoleServer && ok
	}
	return t.Role == RoleServer && t.HasInterface()
}

// CanServeGroup refuses forwards of a group that an end without an interface cannot carry; its address
// in a group is IPv4, so the group must be too.
func (t Tunnel) CanServeGroup(forwards []PortForward) error {
	ports := 1 // the health check's
	for _, f := range slices.Concat(switchedOn(t.Settings.Forwards), switchedOn(forwards)) {
		if r, err := parsePorts(f.Listen); err == nil {
			ports += r.high - r.low + 1
		}
	}
	if ports > backPackPortsMax {
		return fmt.Errorf("tunnel %q would serve %d ports with this group, and BackPack opens at most %d for one tunnel", t.Name, ports, backPackPortsMax)
	}
	for _, f := range forwards {
		switch {
		case f.Proto == ProtoESP:
			return fmt.Errorf("tunnel %q is a BackPack tunnel without an interface, which carries TCP and UDP but not ESP", t.Name)
		case t.Kind == KindReverse && t.Settings.Transport == "udp" && f.Proto != ProtoUDP:
			return fmt.Errorf("tunnel %q uses BackPack's udp transport, which forwards UDP only, so it cannot carry TCP port %s", t.Name, f.Listen)
		case t.TCPOnly() && f.Proto != ProtoTCP:
			return fmt.Errorf("tunnel %q uses BackPack's %s transport, which forwards TCP only, so it cannot carry UDP port %s", t.Name, t.Settings.Transport, f.Listen)
		}
	}
	return nil
}

// CanCarryRelayGroup reports whether this panel's end can be named in a group it places on the
// relay: the relay then balances over its own end of the same tunnel.
func CanCarryRelayGroup(t Tunnel) bool {
	return t.Role == RoleClient && (t.HasInterface() || t.MapsPorts())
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

// groupPorts are a group's ports as a reverse relay end serves them on addr: the same port,
// sent to the client end's target, so the group's DNAT only changes the address.
func groupPorts(addr netip.Addr, forwards []PortForward) extraPorts {
	var out extraPorts
	for _, f := range switchedOn(forwards) {
		if f.Proto == ProtoESP {
			continue
		}
		out.tcp = out.tcp || f.Proto != ProtoUDP
		out.udp = out.udp || f.Proto != ProtoTCP
		target := f.Target
		if target == "" {
			target = f.Listen
		}
		out.mappings = append(out.mappings, eachPort(addr.String()+":", f, target)...)
	}
	return out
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

// applyGroupForwards and removeGroupForwards change the relay's rules; tests replace them.
var (
	applyGroupForwards  = egress.InstallBalance
	forgetGroupFlows    = egress.ForgetFlows
	removeGroupForwards = func(owner string) {
		egress.RemoveTables(owner)
		egress.CloseInput(owner)
	}
)

// serveGroupsLocked has each reverse relay end of an enabled group listen for the group's ports
// on its own group address, restarting BackPack only when what it serves changes.
func (m *Manager) serveGroupsLocked(groups []Group) {
	served := map[int]extraPorts{}
	for _, g := range groups {
		if !g.Enabled {
			continue
		}
		for _, id := range slices.Concat(g.Members, g.Backups) {
			e := m.entries[id]
			addr, ok := groupListenAddr(id)
			if e == nil || e.disabled || !e.t.MapsPorts() || !CanJoinGroup(e.t) || !ok {
				continue
			}
			x, more := served[id], groupPorts(addr, g.Forwards)
			served[id] = extraPorts{mappings: append(x.mappings, more.mappings...), tcp: x.tcp || more.tcp, udp: x.udp || more.udp}
		}
	}
	var addrs []netip.Addr
	for id := range served {
		addr, _ := groupListenAddr(id)
		addrs = append(addrs, addr)
	}
	slices.SortFunc(addrs, func(a, b netip.Addr) int { return a.Compare(b) })
	if key := fmt.Sprint(addrs); key != m.groupAddrs {
		if err := applyGroupAddrs(addrs); err != nil {
			if m.groupAddrsErr != err.Error() {
				logger.Warning("tunnel groups: ", err)
			}
			m.groupAddrs, m.groupAddrsErr = "-", err.Error()
		} else {
			m.groupAddrs, m.groupAddrsErr = key, ""
		}
	}
	for id, e := range m.entries {
		if !e.t.MapsPorts() || e.t.Role != RoleServer || e.disabled {
			continue
		}
		want := served[id]
		if slices.Equal(want.mappings, e.grouped.mappings) && want.tcp == e.grouped.tcp && want.udp == e.grouped.udp {
			continue
		}
		e.grouped = want
		if e.err = m.ensureChild(e); e.err != nil {
			logger.Warning("tunnel ", id, " (", e.t.Name, "): ", e.err)
		}
		m.ensureProber(e)
	}
}
