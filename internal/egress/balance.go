package egress

import (
	"fmt"
	"hash/fnv"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Target is one far end that balanced forwards can send to: the other side's address inside a
// tunnel device, or, when Local, an address of this host where a reverse tunnel takes the ports as sent.
type Target struct {
	Device string
	Addr   netip.Addr
	Local  bool
}

// Member is a tunnel of a balanced set, known by its id whatever its place in the set.
type Member struct {
	ID int
	Target
}

func (m Member) counterName(way string) string { return fmt.Sprintf("m%d_%s", m.ID, way) }

func (m Member) chainName(proto string) string { return fmt.Sprintf("m%d_%s", m.ID, proto) }

// Share is how much of the new connections of a protocol one member takes, against the others' weights.
type Share struct {
	Member int
	Weight int
}

// Balance is a set of ports several tunnels carry together.
type Balance struct {
	Owner string
	// Members are every tunnel that may hold connections of these ports, whether it takes new ones or not.
	Members []Member
	Rules   []PortForward
	// Picks are the members new connections go to, by protocol: tcp, udp and esp.
	Picks      map[string][]Share
	Masquerade bool
	// Sticky sends a client's address to the same member while that member is picked.
	Sticky bool
}

// stickySlots is how finely clients are divided: each slot of addresses belongs to one member.
const stickySlots = 1024

// stickySeed fixes the hash: the kernel seeds it at random for each rule it is not named in, which sent one
// client's IKE and NAT traversal to two origins and moved every client whenever the rules were written.
const stickySeed = 0x4d666c62

// slotOwners gives each slot to a member by weighted rendezvous hashing: a member that leaves gives away
// only its own slots, and a weight that changes moves only the slots its share gains or loses.
func slotOwners(shares []Share, slots int) []int {
	owners := make([]int, slots)
	for slot := range owners {
		best := math.Inf(1)
		for _, s := range shares {
			if s.Weight <= 0 {
				continue
			}
			h := fnv.New64a()
			fmt.Fprintf(h, "%d/%d", slot, s.Member)
			// Mixed once more: FNV leaves neighbouring inputs with related high bits.
			x := h.Sum64()
			x ^= x >> 33
			x *= 0xff51afd7ed558ccd
			x ^= x >> 33
			draw := -math.Log((float64(x>>11)+0.5)/(1<<53)) / float64(s.Weight)
			if draw < best {
				best, owners[slot] = draw, s.Member
			}
		}
	}
	return owners
}

// turns is the order members take new connections in, each as often as its weight says and spread
// out evenly, rather than one member's whole share in a row.
func turns(shares []Share) []int {
	div, total := 0, 0
	for _, s := range shares {
		for a, b := div, max(s.Weight, 0); ; a, b = b, a%b {
			if b == 0 {
				div = a
				break
			}
		}
	}
	if div == 0 {
		return nil
	}
	for _, s := range shares {
		total += max(s.Weight, 0) / div
	}
	order := make([]int, 0, total)
	credit := make([]int, len(shares))
	for range total {
		best := -1
		for i, s := range shares {
			credit[i] += max(s.Weight, 0) / div
			if best < 0 || credit[i] > credit[best] {
				best = i
			}
		}
		credit[best] -= total
		order = append(order, shares[best].Member)
	}
	return order
}

// pick is the statement that sends a new connection of proto to one of the members' chains.
func (b Balance) pick(proto string) string {
	var shares []Share
	for _, s := range b.Picks[proto] {
		if s.Weight > 0 {
			shares = append(shares, s)
		}
	}
	chainOf := func(id int) string { return Member{ID: id}.chainName(proto) }
	if len(shares) == 1 {
		return "goto " + chainOf(shares[0].Member)
	}
	owners, by := turns(shares), "numgen inc"
	seed := ""
	if b.Sticky {
		owners, by = slotOwners(shares, stickySlots), "jhash "+family(b.Members[0].Addr)+" saddr"
		seed = fmt.Sprintf(" seed 0x%x", stickySeed)
	}
	entries := make([]string, len(owners))
	for i, id := range owners {
		entries[i] = fmt.Sprintf("%d : goto %s", i, chainOf(id))
	}
	return fmt.Sprintf("%s mod %d%s vmap { %s }", by, len(owners), seed, strings.Join(entries, ", "))
}

// deviceSet names the tunnel devices of members for nft, or "" when every one is local.
func deviceSet(members []Member) string {
	var names []string
	for _, m := range members {
		if !m.Local {
			names = append(names, fmt.Sprintf("%q", m.Device))
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return "{ " + strings.Join(names, ", ") + " }"
}

func (b Balance) table() *table {
	fam := family(b.Members[0].Addr)
	t := &table{family: fam, name: tableName(b.Owner)}
	devices := deviceSet(b.Members)
	counters, account := accounting(b.Rules, b.Members)
	t.counters, t.chains = counters, account
	entry := chain{name: "to_members"}
	for _, proto := range []string{"tcp", "udp", ProtoESP} {
		var ports []string
		for _, f := range b.Rules {
			if f.Proto == proto {
				ports = append(ports, f.span())
			}
		}
		if len(ports) == 0 {
			continue
		}
		for _, m := range b.Members {
			taken := m.counterName(proto + "_new")
			c := chain{name: m.chainName(proto), rules: []string{fmt.Sprintf("counter name %q", taken)}}
			for _, f := range b.Rules {
				if f.Proto == proto {
					c.rules = append(c.rules, f.dnat(m.Target))
				}
			}
			t.counters, t.chains = append(t.counters, taken), append(t.chains, c)
		}
		if len(b.Picks[proto]) == 0 {
			continue
		}
		t.chains = append(t.chains, chain{name: "pick_" + proto, rules: []string{b.pick(proto)}})
		match := "meta l4proto esp"
		if proto != ProtoESP {
			match = fmt.Sprintf("%s dport { %s }", proto, strings.Join(ports, ", "))
		}
		entry.rules = append(entry.rules, match+" goto pick_"+proto)
	}
	notFromTunnel := ""
	if devices != "" {
		notFromTunnel = "iifname != " + devices + " "
	}
	t.chains = append(t.chains, entry, chain{
		name: "prerouting", head: "type nat hook prerouting priority dstnat; policy accept;",
		rules: []string{notFromTunnel + localOnly + "jump to_members"},
	}, staysInside(b.targets()))
	if devices != "" {
		if b.Masquerade {
			t.chains = append(t.chains, chain{
				name: "postrouting", head: "type nat hook postrouting priority srcnat; policy accept;",
				rules: []string{"oifname " + devices + " masquerade"},
			})
		}
		t.chains = append(t.chains,
			chain{name: "clamp_mss", head: "type filter hook forward priority mangle; policy accept;", rules: mssRules(devices)},
			chain{
				name: "count_routed", head: "type filter hook forward priority filter; policy accept;",
				rules: []string{"oifname " + devices + " jump " + accountChain, "iifname " + devices + " jump " + accountChain},
			})
	}
	var local []string
	for _, m := range b.Members {
		if m.Local {
			local = append(local, m.Addr.String())
		}
	}
	if len(local) > 0 {
		at := strings.Join(local, ", ")
		t.chains = append(t.chains,
			chain{name: "count_in", head: "type filter hook input priority filter; policy accept;", rules: []string{fam + " daddr { " + at + " } jump " + accountChain}},
			// The reply still carries the listener's own address here: the DNAT is undone after this hook.
			chain{name: "count_out", head: "type filter hook output priority filter; policy accept;", rules: []string{fam + " saddr { " + at + " } jump " + accountChain}})
	}
	return t
}

func (b Balance) check() error {
	if !ownerPattern.MatchString(b.Owner) {
		return fmt.Errorf("egress: invalid owner %q", b.Owner)
	}
	if len(b.Members) == 0 {
		return fmt.Errorf("egress: no tunnel to forward to")
	}
	for _, m := range b.Members {
		if m.ID < 1 || m.Local != (m.Device == "") || (!m.Local && !devicePattern.MatchString(m.Device)) || !m.Addr.IsValid() {
			return fmt.Errorf("egress: invalid target %d %q %s", m.ID, m.Device, m.Addr)
		}
		if m.Addr.Is4() != b.Members[0].Addr.Is4() {
			return fmt.Errorf("egress: the targets of one set must be of one address family")
		}
	}
	for proto, shares := range b.Picks {
		for _, s := range shares {
			if !slices.ContainsFunc(b.Members, func(m Member) bool { return m.ID == s.Member }) {
				return fmt.Errorf("egress: %s is sent to tunnel %d, which is not in the set", proto, s.Member)
			}
		}
	}
	for _, f := range b.Rules {
		if err := validForward(f); err != nil {
			return err
		}
	}
	return nil
}

func (b Balance) targets() []Target {
	out := make([]Target, len(b.Members))
	for i, m := range b.Members {
		out[i] = m.Target
	}
	return out
}

// ApplyBalance installs ports that go to several tunnels. A later call for the same owner changes the set in one
// step: connections stay on the member they are on while it is in the set, and those of one that left are cut.
func ApplyBalance(b Balance) error {
	settle, err := InstallBalance(b)
	if err == nil {
		settle()
	}
	return err
}

// InstallBalance is ApplyBalance but for the cutting, which settle does: it reads every connection of the host,
// and is not needed when only the picks changed, since the members and ports still say the same of each.
func InstallBalance(b Balance) (settle func(), err error) {
	if err := b.check(); err != nil {
		return nil, err
	}
	if !host.has("nft") {
		return nil, ErrNoNftables
	}
	before, err := b.table().install()
	if err != nil {
		return nil, fmt.Errorf("egress: forwarding ports over %d tunnels: %w", len(b.Members), err)
	}
	first := b.Members[0].Addr
	if err := enableForwarding(first); err != nil {
		return nil, err
	}
	var forward, input [][]string
	for _, m := range b.Members {
		if m.Local {
			input = append(input, []string{"-d", m.Addr.String()})
			continue
		}
		forward = append(forward, acceptThrough(m.Device)...)
	}
	syncForwardRules(filterTool(first), b.Owner, forward)
	syncTagged("iptables", "INPUT", b.Owner, input)
	return func() { settleFlows(first.Is6(), before, b.Rules, b.targets()) }, nil
}

// Use is what the counters of an owner's table have seen since it was made; a forward's key names no target.
type Use struct {
	Forwards map[PortForward]Traffic
	Members  map[int]MemberUse
}

// Traffic is bytes from the users (Up) and to them (Down).
type Traffic struct{ Up, Down uint64 }

// MemberUse is what one member carried, and how many connections it was given by protocol.
type MemberUse struct {
	Traffic
	Opened map[string]uint64
}

// ReadUse reads the counters of an owner's table of a family, "ip", "ip6" or "inet"; ok is false
// when it has none that counts.
func ReadUse(owner, family string) (Use, bool) {
	if !ownerPattern.MatchString(owner) || !host.has("nft") {
		return Use{}, false
	}
	out, err := host.run("", "nft", "list", "counters", "table", family, tableName(owner))
	if err != nil {
		return Use{}, false
	}
	return useOf(parseTable(out).counters), true
}

func useOf(counters map[string]Counter) Use {
	u := Use{Forwards: map[PortForward]Traffic{}, Members: map[int]MemberUse{}}
	for name, c := range counters {
		if f, ok := forwardOfCounter(name); ok {
			u.Forwards[f] = Traffic{Up: c.Bytes, Down: counters[f.counterName("down")].Bytes}
			continue
		}
		id, kind, ok := strings.Cut(strings.TrimPrefix(name, "m"), "_")
		n, err := strconv.Atoi(id)
		if !ok || err != nil || !strings.HasPrefix(name, "m") {
			continue
		}
		m := u.Members[n]
		if m.Opened == nil {
			m.Opened = map[string]uint64{}
		}
		switch proto, isNew := strings.CutSuffix(kind, "_new"); {
		case isNew:
			m.Opened[proto] = c.Packets
		case kind == "up":
			m.Up = c.Bytes
		case kind == "down":
			m.Down = c.Bytes
		}
		u.Members[n] = m
	}
	return u
}
