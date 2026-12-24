package tunnel

import (
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
)

// GroupStatus is how a group runs on this server now.
type GroupStatus struct {
	ID      int                 `json:"id" example:"1"`
	Members []GroupMemberStatus `json:"members"`
	// Switches are the latest changes of where new connections go, newest first.
	Switches []GroupSwitch `json:"switches"`
	Ports    []PortUse     `json:"ports"`
	// Error is why the group's rules could not be written, empty when they are in place.
	Error string `json:"error,omitempty" example:""`
}

// GroupMemberStatus is one tunnel of a group and why it is or is not used now.
type GroupMemberStatus struct {
	TunnelID int    `json:"tunnelId" example:"1"`
	PairID   string `json:"pairId" example:"5d1c0a9e7b2f4c11a0e3d8f6"`
	Name     string `json:"name" example:"uk-relay"`
	Backup   bool   `json:"backup" example:"false"`
	Draining bool   `json:"draining" example:"false"`
	MTU      int    `json:"mtu" example:"1476"`
	// LatencyMs and Loss are the tunnel's own, of its best path.
	LatencyMs float64                `json:"latencyMs" example:"42.5"`
	Loss      float64                `json:"loss" example:"0"`
	Protocols []GroupMemberPath      `json:"protocols"`
	Traffic   GroupMemberTrafficView `json:"traffic"`
}

// GroupMemberPath is what one protocol of a group does on one member.
type GroupMemberPath struct {
	Proto     string  `json:"proto" example:"udp"`
	State     string  `json:"state" example:"up"`
	LatencyMs float64 `json:"latencyMs" example:"42.5"`
	Loss      float64 `json:"loss" example:"0"`
	// Share is how much of the new connections it takes now, in percent.
	Share float64 `json:"share" example:"50"`
	// Reason is carrying, standby, recovering, degraded, down, silent, connecting, draining, disabled,
	// error, unfit or lastResort.
	Reason string `json:"reason" example:"carrying"`
	// Until is when a recovering member takes new connections again, 0 otherwise.
	Until int64 `json:"until,omitempty" example:"0"`
}

// GroupMemberTrafficView is what a group's ports have on one member.
type GroupMemberTrafficView struct {
	Connections int    `json:"connections" example:"120"`
	UpBytes     uint64 `json:"upBytes" example:"1048576"`
	DownBytes   uint64 `json:"downBytes" example:"9437184"`
}

// PortUse is what one forward carried since its rules were made, and who is on it now.
type PortUse struct {
	Listen string `json:"listen" example:"443"`
	Proto  string `json:"proto" example:"tcp"`
	// Counted is false when this server cannot count the port.
	Counted     bool   `json:"counted" example:"true"`
	UpBytes     uint64 `json:"upBytes" example:"1048576"`
	DownBytes   uint64 `json:"downBytes" example:"9437184"`
	Connections int    `json:"connections" example:"120"`
}

// flowCache keeps the last reading of the connection table, which is read whole each time: on a
// busy relay every open page asking for itself would cost more than the forwarding.
type flowCache struct {
	mu   sync.Mutex
	at   [2]time.Time
	rows [2][]egress.Flow
}

const flowCacheFor = 4 * time.Second

var (
	trackedFlows flowCache
	readFlows    = egress.Flows
	readUse      = egress.ReadUse
)

func (c *flowCache) read(ipv6 bool) []egress.Flow {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := 0
	if ipv6 {
		i = 1
	}
	if time.Since(c.at[i]) >= flowCacheFor {
		c.rows[i], _ = readFlows(ipv6)
		c.at[i] = time.Now()
	}
	return c.rows[i]
}

// portUse joins what the counters of owner say of forwards with the connections open on them.
func portUse(owner, family string, forwards []PortForward, open func(egress.PortForward) int) ([]PortUse, egress.Use) {
	use, counted := readUse(owner, family)
	out := make([]PortUse, 0, len(forwards))
	for _, f := range switchedOn(forwards) {
		row := PortUse{Listen: f.Listen, Proto: f.Proto, Counted: counted}
		for _, r := range portForwards([]PortForward{f}) {
			seen := use.Forwards[egress.PortForward{Proto: r.Proto, Low: r.Low, High: r.High}]
			row.UpBytes += seen.Up
			row.DownBytes += seen.Down
			row.Connections += open(r)
		}
		out = append(out, row)
	}
	return out, use
}

// GroupStatuses reports how every group that runs on this server is doing.
func (m *Manager) GroupStatuses() []GroupStatus {
	m.mu.Lock()
	statuses := map[int]TunnelStatus{}
	runs := make([]*groupRun, 0, len(m.groups))
	for _, run := range m.groups {
		runs = append(runs, run)
	}
	for id, e := range m.entries {
		statuses[id] = m.statusLocked(e)
	}
	out := make([]GroupStatus, 0, len(runs))
	kept := make([]groupReading, 0, len(runs))
	for _, run := range runs {
		out = append(out, m.groupStatusLocked(run, statuses))
		r := groupReading{group: run.group, addrs: map[int]egress.Target{}}
		for _, s := range run.seats {
			r.addrs[s.ID] = s.Target
		}
		kept = append(kept, r)
	}
	m.mu.Unlock()
	// The kernel is read without the lock: a long connection table must not hold up a failover.
	for i := range out {
		kept[i].count(&out[i])
	}
	slices.SortFunc(out, func(a, b GroupStatus) int { return a.ID - b.ID })
	return out
}

type groupReading struct {
	group Group
	addrs map[int]egress.Target
}

func (r groupReading) count(st *GroupStatus) {
	ipv6 := false
	for _, t := range r.addrs {
		ipv6 = t.Addr.Is6()
	}
	rules := portForwards(r.group.Forwards)
	flows := trackedFlows.read(ipv6)
	on := map[int]int{}
	for _, f := range flows {
		if !slices.ContainsFunc(rules, func(rule egress.PortForward) bool { return egress.Covers(rule, f) }) {
			continue
		}
		for id, t := range r.addrs {
			if t.Addr == f.ReplySrc {
				on[id]++
			}
		}
	}
	family := "ip"
	if ipv6 {
		family = "ip6"
	}
	ports, use := portUse(groupOwner(r.group.ID), family, r.group.Forwards, func(rule egress.PortForward) int {
		n := 0
		for _, f := range flows {
			if !egress.Covers(rule, f) {
				continue
			}
			for _, t := range r.addrs {
				if t.Addr == f.ReplySrc {
					n++
				}
			}
		}
		return n
	})
	st.Ports = ports
	for i := range st.Members {
		id := st.Members[i].TunnelID
		st.Members[i].Traffic = GroupMemberTrafficView{Connections: on[id], UpBytes: use.Members[id].Up, DownBytes: use.Members[id].Down}
	}
}

func (m *Manager) groupStatusLocked(run *groupRun, statuses map[int]TunnelStatus) GroupStatus {
	g := run.group
	st := GroupStatus{ID: g.ID, Error: run.err, Members: []GroupMemberStatus{}, Switches: []GroupSwitch{}, Ports: []PortUse{}}
	for _, sw := range slices.Backward(run.switches) {
		st.Switches = append(st.Switches, sw)
	}
	protos := groupProtocols(g.Forwards)
	for i, id := range slices.Concat(g.Members, g.Backups) {
		row := GroupMemberStatus{TunnelID: id, Backup: i >= len(g.Members), Draining: slices.Contains(g.Draining, id), Protocols: []GroupMemberPath{}}
		e := m.entries[id]
		end := statuses[id]
		if e != nil {
			row.PairID, row.Name, row.LatencyMs, row.Loss = e.t.PairID, e.t.Name, end.LatencyMs, end.Loss
			row.MTU = m.memberMTU(e)
		}
		var at *seat
		if n := slices.IndexFunc(run.seats, func(s *seat) bool { return s.ID == id }); n >= 0 {
			at = run.seats[n]
		}
		if at == nil && e != nil && e.t.MapsPorts() && st.Error == "" {
			st.Error = m.groupAddrsErr
		}
		for _, proto := range protos {
			row.Protocols = append(row.Protocols, run.memberPath(proto, at, end, e == nil || e.disabled))
		}
		st.Members = append(st.Members, row)
	}
	return st
}

func (m *Manager) memberMTU(e *entry) int {
	if !e.t.HasInterface() {
		return 0
	}
	raw, err := host.read(sysNet(e.t.Device(), "mtu"))
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(raw)
	return n
}

// memberPath says what one protocol does on a member and why.
func (run *groupRun) memberPath(proto string, s *seat, end TunnelStatus, off bool) GroupMemberPath {
	p := GroupMemberPath{Proto: proto, State: end.State, LatencyMs: end.LatencyMs, Loss: end.Loss}
	by := proto
	if proto == ProtoESP {
		by = PathUDP
	}
	for _, path := range end.Paths {
		if path.Proto == by {
			p.State, p.LatencyMs, p.Loss = path.State, path.LatencyMs, path.Loss
		}
	}
	if p.State == "" {
		p.State = StateDisabled
	}
	switch {
	case off:
		p.Reason = "disabled"
		return p
	case end.State == StateError:
		p.Reason = "error"
		return p
	case s == nil:
		p.Reason = "unfit"
		return p
	}
	total, own := 0, 0
	for _, share := range run.picks[proto] {
		total += share.Weight
		if share.Member == s.ID {
			own = share.Weight
		}
	}
	h := s.health[proto]
	if own > 0 {
		p.Share = 100 * float64(own) / float64(total)
		p.Reason = "carrying"
		if h.raw <= carrySilent {
			p.Reason = "lastResort"
		}
		return p
	}
	switch {
	case h.raw == carryDown:
		p.Reason = "down"
	case s.draining:
		p.Reason = "draining"
	case h.raw == carrySilent:
		p.Reason = "silent"
	case h.raw == carryUnknown:
		p.Reason = "connecting"
	case h.raw == carryDegraded:
		p.Reason = "degraded"
	case h.raw != h.rank:
		p.Reason, p.Until = "recovering", h.until.UnixMilli()
	default:
		p.Reason = "standby"
	}
	return p
}
