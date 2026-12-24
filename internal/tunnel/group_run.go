package tunnel

import (
	"net/netip"
	"slices"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// How well a group's tunnel carries a protocol now, best last; a plain int, so the API
// type generator, which reads this package, has nothing new to describe.
const (
	carryDown = iota
	// carrySilent never answered over this protocol while the tunnel answers over another: a filter
	// stops it, or the far end runs a panel too old to answer.
	carrySilent
	// carryUnknown is not measured yet.
	carryUnknown
	carryDegraded
	// carryRecovering answers well again, but fell so lately that it takes nothing new yet while another can.
	carryRecovering
	carryUp
)

const (
	// A member that fell and came back takes new connections after recoverFirst; each further
	// fall doubles the wait up to recoverMost, and recoverForget without one starts it over.
	recoverFirst  = 15 * time.Second
	recoverMost   = 5 * time.Minute
	recoverForget = 10 * time.Minute
	// groupSettle is how long a panel that just started leaves a group's rules as it found them
	// while its first echoes are out.
	groupSettle = 10 * time.Second
	// GroupCheckEvery is how often the groups are looked at with no tunnel's state moving: for a
	// wait that ends and for measured weights.
	GroupCheckEvery = 3 * time.Second
	// groupSwitchesKept bounds the log of one group.
	groupSwitchesKept = 50
)

// standing is how a group sees one member for one protocol. It falls at once and rises after a wait.
type standing struct {
	seen  bool
	raw   int
	rank  int
	falls int
	fell  time.Time
	until time.Time
	// cut is set once the connections of a dead member were let go.
	cut bool
}

func recoverWait(falls int) time.Duration {
	if falls < 1 {
		return 0
	}
	return min(recoverFirst<<min(falls-1, 10), recoverMost)
}

func (s *standing) see(raw int, now time.Time) {
	if s.falls > 0 && s.rank == carryUp && now.Sub(s.fell) > recoverForget {
		s.falls = 0
	}
	switch {
	case !s.seen || raw < s.rank:
		if s.seen && s.rank == carryUp {
			s.falls, s.fell = s.falls+1, now
		}
		s.rank, s.until = raw, time.Time{}
	case raw == s.rank:
		s.until = time.Time{}
	default:
		if s.until.IsZero() || raw < s.raw {
			s.until = now.Add(recoverWait(s.falls))
		}
		if !now.Before(s.until) {
			s.rank, s.until = raw, time.Time{}
		}
	}
	s.seen, s.raw = true, raw
	if raw > carrySilent {
		s.cut = false
	}
}

// carries is what a choice goes by: a member still waiting stands above a degraded one, below one fully up.
func (s *standing) carries() int {
	if s.raw == carryUp && s.rank != carryUp {
		return carryRecovering
	}
	return s.raw
}

// seat is one tunnel of a group: where its ports go, and how it stands for each protocol.
type seat struct {
	egress.Member
	backup   bool
	draining bool
	health   map[string]*standing
}

// GroupSwitch is one change of the tunnels a group's new connections of a protocol go to.
type GroupSwitch struct {
	T     int64  `json:"t" example:"1763300000000"`
	Proto string `json:"proto" example:"udp"`
	// From and To are tunnel ids of the server that runs the group.
	From []int `json:"from" example:"[1]"`
	To   []int `json:"to" example:"[2]"`
	// Why is start, saved, down, degraded, silent, drained, undrained, recovered or none.
	Why string `json:"why" example:"down"`
	// Tunnel is the one that made the difference, 0 when it was the group itself.
	Tunnel int `json:"tunnel" example:"1"`
}

// groupRun is a group as it runs here.
type groupRun struct {
	group    Group
	began    time.Time
	applied  string
	// shape is applied but for the picks: while it stays, what is tracked still goes where the rules say.
	shape    string
	health   map[int]map[string]*standing
	draining []int
	seats    []*seat
	// known are the tunnels the group had when its choice was last made.
	known []int
	// picks are the tunnels each protocol's new connections go to, with their shares.
	picks    map[string][]egress.Share
	weigher  weigher
	switches []GroupSwitch
	err      string
}

// groupProtocols are the paths a group's ports need, ESP last.
func groupProtocols(forwards []PortForward) []string {
	var out []string
	for _, want := range []string{PathTCP, PathUDP, ProtoESP} {
		if slices.ContainsFunc(switchedOn(forwards), func(f PortForward) bool {
			return f.Proto == want || (f.Proto == ProtoBoth && want != ProtoESP)
		}) {
			out = append(out, want)
		}
	}
	return out
}

// carryFor is how well an end carries proto: by that protocol's own path, or by the end when it has
// none. ESP goes beside the IKE of UDP 500 and 4500, so it is judged with UDP.
func carryFor(e *entry, st TunnelStatus, proto string) int {
	state := st.State
	if proto == ProtoESP {
		proto = PathUDP
	}
	for _, p := range st.Paths {
		if p.Proto == proto {
			state = p.State
		}
	}
	switch state {
	case StateUp:
		return carryUp
	case StateDegraded:
		return carryDegraded
	case StateConnecting:
		return carryUnknown
	}
	answers := st.State == StateUp || st.State == StateDegraded
	if answers && e.prober != nil && slices.ContainsFunc(e.prober.paths, func(p *pathProbe) bool { return p.proto == proto && !p.window.everAnswered() }) {
		return carrySilent
	}
	return carryDown
}

// seatsLocked are the tunnels of a group that can carry its ports, members first. A reverse end is
// reached at its address on the group interface, when that interface is there.
func (m *Manager) seatsLocked(run *groupRun, protos []string, statuses map[int]TunnelStatus, now time.Time) []*seat {
	var out []*seat
	g := run.group
	for i, id := range slices.Concat(g.Members, g.Backups) {
		e := m.entries[id]
		if e == nil || e.disabled || !CanJoinGroup(e.t) {
			continue
		}
		s := &seat{backup: i >= len(g.Members), draining: slices.Contains(g.Draining, id)}
		s.ID = id
		if e.t.MapsPorts() {
			if m.groupAddrs == "-" || slices.Contains(protos, ProtoESP) {
				continue
			}
			s.Addr, _ = groupListenAddr(id)
			s.Local = true
		} else {
			peer, err := netip.ParseAddr(e.t.Settings.PeerIP)
			if err != nil {
				continue
			}
			s.Device, s.Addr = e.t.Device(), peer
		}
		if run.health[id] == nil {
			run.health[id] = map[string]*standing{}
		}
		s.health = run.health[id]
		for _, proto := range protos {
			if s.health[proto] == nil {
				s.health[proto] = &standing{}
			}
			s.health[proto].see(carryFor(e, statuses[id], proto), now)
		}
		out = append(out, s)
	}
	return out
}

// choose is where a group's new connections of proto go: the best standing any tunnel has, its members
// before its backups at each step, and a draining one only when nothing else answers. When nothing
// answers at all it is nil, and the group stays where it was.
func choose(mode string, seats []*seat, proto string) []*seat {
	for _, draining := range []bool{false, true} {
		for _, step := range []int{carryUp, carryRecovering, carryDegraded, carryUnknown, carrySilent} {
			for _, backup := range []bool{false, true} {
				var live []*seat
				for _, s := range seats {
					if s.draining == draining && s.backup == backup && s.health[proto].carries() == step {
						live = append(live, s)
					}
				}
				if len(live) == 0 {
					continue
				}
				if mode == ModeFailover {
					return live[:1]
				}
				return live
			}
		}
	}
	return nil
}

// lastResort is where a protocol stays when no tunnel answers: the ones it was on, or every member,
// so that a probe that cannot run never takes the ports away.
func lastResort(run *groupRun, seats []*seat, proto string) []*seat {
	var was, members []*seat
	for _, s := range seats {
		if slices.ContainsFunc(run.picks[proto], func(p egress.Share) bool { return p.Member == s.ID }) {
			was = append(was, s)
		}
		if !s.backup {
			members = append(members, s)
		}
	}
	stay := was
	if len(stay) == 0 {
		stay = members
	}
	if len(stay) == 0 {
		stay = seats
	}
	if run.group.Mode == ModeFailover {
		return stay[:1]
	}
	return stay
}

// sharesOf weighs the chosen tunnels against each other.
func (run *groupRun) sharesOf(chosen []*seat) []egress.Share {
	g := run.group
	out := make([]egress.Share, 0, len(chosen))
	for _, s := range chosen {
		weight := 1
		if g.Mode == ModeWeighted && len(chosen) > 1 {
			if i := slices.Index(g.Members, s.ID); len(g.Weights) > 0 && i >= 0 {
				weight = g.Weights[i]
			} else if len(g.Weights) == 0 {
				weight = run.weigher.weight(s.ID)
			}
		}
		out = append(out, egress.Share{Member: s.ID, Weight: weight})
	}
	return out
}

func idsOf(shares []egress.Share) []int {
	out := make([]int, len(shares))
	for i, s := range shares {
		out[i] = s.Member
	}
	slices.Sort(out)
	return out
}

// why names what moved a protocol from one set of tunnels to another, and the tunnel behind it.
func (run *groupRun) why(proto string, from, to []int, seats []*seat, answered bool) (string, int) {
	for _, id := range from {
		if slices.Contains(to, id) {
			continue
		}
		i := slices.IndexFunc(seats, func(s *seat) bool { return s.ID == id })
		switch {
		case i < 0:
			return "saved", id
		case seats[i].draining && !slices.Contains(run.draining, id):
			return "drained", id
		}
		switch seats[i].health[proto].raw {
		case carryDown:
			return "down", id
		case carrySilent, carryUnknown:
			return "silent", id
		case carryDegraded:
			return "degraded", id
		}
	}
	if !answered {
		return "none", 0
	}
	for _, id := range to {
		if slices.Contains(from, id) {
			continue
		}
		if slices.Contains(run.draining, id) {
			return "undrained", id
		}
		if slices.Contains(run.known, id) {
			return "recovered", id
		}
		return "saved", id
	}
	return "saved", 0
}

// missGroupsLocked has the groups whose rules a firewall reload flushed written again.
func (m *Manager) missGroupsLocked() {
	if !m.looked {
		return
	}
	for id, run := range m.groups {
		local := 0
		for _, s := range run.seats {
			if s.Local {
				local++
			}
		}
		if run.applied == "" || (m.present.Has(groupOwner(id), local < len(run.seats)) && m.present.Accepting(groupOwner(id), local)) {
			continue
		}
		logger.Warning("tunnel group ", run.group.Name, ": its rules are gone from the firewall; writing them again")
		run.applied = ""
	}
}

// ReconcileGroups points each group's ports at the tunnels that carry them best now. It runs after every
// tunnel reconcile, when a tunnel's state moves and on a timer, and writes rules only when the choice moves.
// One call at a time: what it cuts goes by the rules it wrote.
func (m *Manager) ReconcileGroups(groups []Group) {
	// A busy relay tracks hundreds of thousands of connections, and nobody is to wait while they are read.
	for _, cut := range m.placeGroups(groups) {
		cut()
	}
}

// placeGroups writes the groups' rules and returns what is to be cut by them, with the manager free again.
func (m *Manager) placeGroups(groups []Group) (cuts []func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if m.groups == nil {
		m.groups = map[int]*groupRun{}
		m.dropStrayGroupsLocked(groups)
	}
	m.serveGroupsLocked(groups)
	statuses := map[int]TunnelStatus{}
	for id, e := range m.entries {
		statuses[id] = m.statusLocked(e)
	}
	wanted := map[int]bool{}
	for _, g := range groups {
		if !g.Enabled {
			continue
		}
		run := m.groups[g.ID]
		if run == nil {
			run = &groupRun{began: now, health: map[int]map[string]*standing{}, picks: map[string][]egress.Share{}, weigher: weigher{}}
		}
		run.group = g
		cuts = append(cuts, m.runGroupLocked(run, statuses, now)...)
		wanted[g.ID] = true
		m.groups[g.ID] = run
	}
	for id := range m.groups {
		if !wanted[id] {
			removeGroupForwards(groupOwner(id))
			delete(m.groups, id)
		}
	}
	return cuts
}

// dropStrayGroupsLocked removes the rules of groups that were deleted while no panel ran.
func (m *Manager) dropStrayGroupsLocked(groups []Group) {
	for _, owner := range m.present.Owners("tg") {
		if !slices.ContainsFunc(groups, func(g Group) bool { return groupOwner(g.ID) == owner }) {
			removeGroupForwards(owner)
		}
	}
}

// runGroupLocked applies one group and returns what is to be cut; one without a tunnel to run on has no rules.
func (m *Manager) runGroupLocked(run *groupRun, statuses map[int]TunnelStatus, now time.Time) (cuts []func()) {
	g := run.group
	protos := groupProtocols(g.Forwards)
	seats := m.seatsLocked(run, protos, statuses, now)
	run.seats = seats
	if len(seats) == 0 || len(protos) == 0 {
		if run.applied != "" {
			removeGroupForwards(groupOwner(g.ID))
		}
		run.applied, run.picks = "", map[string][]egress.Share{}
		return nil
	}
	if g.Mode == ModeWeighted && len(g.Weights) == 0 {
		run.weigher.observe(m.observations(seats, protos, statuses), now)
	}
	fresh := run.applied == "" && len(run.switches) == 0
	if fresh && m.looked && m.present.Has(groupOwner(g.ID), false) && now.Sub(run.began) < groupSettle && !settled(seats, protos) {
		// The rules of the panel that ran before still serve; its choice stands until the echoes are back.
		return nil
	}
	picks := map[string][]egress.Share{}
	live := map[string]bool{}
	for _, proto := range protos {
		chosen := choose(g.Mode, seats, proto)
		live[proto] = len(chosen) > 0
		if !live[proto] {
			chosen = lastResort(run, seats, proto)
		}
		picks[proto] = run.sharesOf(chosen)
	}
	members := make([]egress.Member, len(seats))
	for i, s := range seats {
		members[i] = s.Member
	}
	slices.SortFunc(members, func(a, b egress.Member) int { return a.ID - b.ID })
	b := egress.Balance{
		Owner: groupOwner(g.ID), Members: members, Rules: portForwards(g.Forwards), Picks: picks,
		Masquerade: true, Sticky: g.Sticky && g.Mode != ModeFailover,
	}
	if key := ruleKey(b); key != run.applied {
		settle, err := applyGroupForwards(b)
		if err != nil {
			if run.err != err.Error() {
				logger.Warning("tunnel group ", g.ID, " (", g.Name, "): ", err)
			}
			run.applied, run.err = "", err.Error()
			return nil
		}
		shape := ruleKey(b.Members, b.Rules)
		if run.applied == "" || shape != run.shape {
			cuts = append(cuts, settle)
		}
		run.applied, run.shape, run.err = key, shape, ""
	}
	for _, proto := range protos {
		from, to := idsOf(run.picks[proto]), idsOf(picks[proto])
		if slices.Equal(from, to) {
			continue
		}
		why, id := "start", 0
		if !fresh {
			why, id = run.why(proto, from, to, seats, live[proto])
		}
		run.switches = append(run.switches, GroupSwitch{T: now.UnixMilli(), Proto: proto, From: from, To: to, Why: why, Tunnel: id})
		if over := len(run.switches) - groupSwitchesKept; over > 0 {
			run.switches = slices.Delete(run.switches, 0, over)
		}
		logger.Infof("tunnel group %s: %s goes to %s (%s)", g.Name, proto, m.namesOf(to), why)
	}
	run.picks, run.draining, run.known = picks, slices.Clone(g.Draining), nil
	for _, s := range seats {
		run.known = append(run.known, s.ID)
	}
	return append(cuts, run.cutDead(protos, live)...)
}

// settled reports whether every tunnel of a group was measured for each of its protocols.
func settled(seats []*seat, protos []string) bool {
	for _, s := range seats {
		for _, proto := range protos {
			if s.health[proto].raw == carryUnknown {
				return false
			}
		}
	}
	return true
}

// cutDead has the connections let go that are on tunnels which stopped carrying their protocol, once
// another answers: a client that keeps sending would otherwise stay on the dead one for ever.
func (run *groupRun) cutDead(protos []string, live map[string]bool) (cuts []func()) {
	for _, proto := range protos {
		proven := slices.ContainsFunc(run.picks[proto], func(p egress.Share) bool {
			return run.health[p.Member][proto].raw >= carryDegraded
		})
		if !live[proto] || !proven {
			continue
		}
		var dead []netip.Addr
		for _, s := range run.seats {
			h := s.health[proto]
			picked := slices.ContainsFunc(run.picks[proto], func(p egress.Share) bool { return p.Member == s.ID })
			if h.cut || picked || h.raw > carrySilent {
				continue
			}
			h.cut = true
			dead = append(dead, s.Addr)
		}
		if len(dead) == 0 {
			continue
		}
		name, rules := run.group.Name, slices.DeleteFunc(portForwards(run.group.Forwards), func(r egress.PortForward) bool { return r.Proto != proto })
		cuts = append(cuts, func() {
			if n := forgetGroupFlows(rules, dead); n > 0 {
				logger.Infof("tunnel group %s: %d %s connections let go of tunnels that stopped answering", name, n, proto)
			}
		})
	}
	return cuts
}

// CutGroupMember ends the connections a group still has on one of its tunnels, so that a drained one
// is free now instead of when its last client leaves. It returns how many there were.
func (m *Manager) CutGroupMember(groupID, tunnelID int) int {
	var rules []egress.PortForward
	var at []netip.Addr
	m.mu.Lock()
	if run := m.groups[groupID]; run != nil {
		for _, s := range run.seats {
			if s.ID == tunnelID {
				rules, at = portForwards(run.group.Forwards), []netip.Addr{s.Addr}
			}
		}
	}
	m.mu.Unlock()
	if len(at) == 0 {
		return 0
	}
	return forgetGroupFlows(rules, at)
}

func (m *Manager) namesOf(ids []int) string {
	out := ""
	for _, id := range ids {
		name := "?"
		if e := m.entries[id]; e != nil {
			name = e.t.Name
		}
		if out != "" {
			out += ", "
		}
		out += name
	}
	return out
}
