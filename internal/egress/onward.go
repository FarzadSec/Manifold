package egress

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Onward is a port that came through a tunnel for another machine of this side's network.
type Onward struct {
	PortForward
	Host netip.Addr
}

// ApplyOnward sends ports that arrive through device for this host on to other machines, from this
// host's address so that they answer it. Calling it again for the same owner changes them in one step.
func ApplyOnward(owner, device string, rules []Onward) error {
	if !ownerPattern.MatchString(owner) || !devicePattern.MatchString(device) {
		return fmt.Errorf("egress: invalid owner %q or device %q", owner, device)
	}
	if len(rules) == 0 {
		return fmt.Errorf("egress: no port to send on")
	}
	plain := make([]PortForward, 0, len(rules))
	to := chain{name: "to_target"}
	for _, r := range rules {
		if err := validForward(r.PortForward); err != nil {
			return err
		}
		if !r.Host.IsValid() || r.Host.Is4() != rules[0].Host.Is4() {
			return fmt.Errorf("egress: %s is not an address of the tunnel's family", r.Host)
		}
		plain = append(plain, r.PortForward)
		to.rules = append(to.rules, r.dnat(Target{Addr: r.Host}))
	}
	if !host.has("nft") {
		return ErrNoNftables
	}
	dev := fmt.Sprintf("%q", device)
	counters, account := accounting(plain, nil)
	t := &table{family: family(rules[0].Host), name: tableName(owner), counters: counters, chains: append(account, to,
		chain{
			name: "prerouting", head: "type nat hook prerouting priority dstnat; policy accept;",
			rules: []string{"iifname " + dev + " " + localOnly + "jump to_target"},
		},
		chain{
			name: "postrouting", head: "type nat hook postrouting priority srcnat; policy accept;",
			rules: []string{"iifname " + dev + " oifname != " + dev + " ct status dnat masquerade"},
		},
		chain{name: "clamp_mss", head: "type filter hook forward priority mangle; policy accept;", rules: mssRules(dev)},
		chain{
			name: "count_routed", head: "type filter hook forward priority filter; policy accept;",
			rules: []string{"oifname " + dev + " jump " + accountChain, "iifname " + dev + " jump " + accountChain},
		})}
	before, err := t.install()
	if err != nil {
		return fmt.Errorf("egress: sending ports on from %s: %w", device, err)
	}
	if err := enableForwarding(rules[0].Host); err != nil {
		return err
	}
	syncForwardRules(filterTool(rules[0].Host), owner, [][]string{
		{"-i", device, "-m", "conntrack", "--ctstate", "DNAT"},
		{"-o", device, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED"},
	})
	var gone []PortForward
	for name := range before {
		if f, ok := forwardOfCounter(name); ok {
			gone = append(gone, f)
		}
	}
	forgetFlows(rules[0].Host.Is6(), func(f Flow) bool {
		for _, r := range rules {
			if r.covers(f) {
				return f.translated() && stale(f, []PortForward{r.PortForward}, []Target{{Addr: r.Host}})
			}
		}
		return f.translated() && slices.ContainsFunc(gone, func(r PortForward) bool { return r.covers(f) })
	})
	return nil
}

// CountPorts counts, per port, what programs of this host take and answer on it, for the ports a
// program carries through a tunnel instead of these rules. It changes no packet.
func CountPorts(owner string, rules []PortForward) error {
	if !ownerPattern.MatchString(owner) {
		return fmt.Errorf("egress: invalid owner %q", owner)
	}
	if !host.has("nft") {
		return ErrNoNftables
	}
	t := &table{family: "inet", name: tableName(owner), chains: []chain{{name: accountChain}}}
	for _, way := range []struct{ name, hook, port string }{{"up", "input", "dport"}, {"down", "output", "sport"}} {
		c := chain{name: "count_" + way.name, head: "type filter hook " + way.hook + " priority filter; policy accept;"}
		for _, proto := range []string{"tcp", "udp"} {
			var ports []string
			for _, f := range rules {
				if err := validForward(f); err != nil {
					return err
				}
				if f.Proto != proto {
					continue
				}
				t.counters = append(t.counters, f.counterName(way.name))
				ports = append(ports, fmt.Sprintf("%s : %q", f.span(), f.counterName(way.name)))
			}
			if len(ports) > 0 {
				c.rules = append(c.rules, fmt.Sprintf("meta l4proto %s counter name %s %s map { %s }", proto, proto, way.port, strings.Join(ports, ", ")))
			}
		}
		t.chains = append(t.chains, c)
	}
	if _, err := t.install(); err != nil {
		return fmt.Errorf("egress: counting ports of %s: %w", owner, err)
	}
	return nil
}

// Present is what of this package's rules the host holds now. Reloading a firewall flushes them
// all, and nothing else tells the panel that its forwards are gone.
type Present struct {
	tables  map[string]bool
	accepts map[string]int
	// inputs counts the INPUT accepts of each tag, by the tool that lists them; nil when it is not known.
	inputs map[string]map[string]int
}

// Has reports whether the owner's table is there and, when it needs them, its FORWARD accepts.
func (p Present) Has(owner string, accepts bool) bool {
	return p.tables[tableName(owner)] && (!accepts || p.accepts == nil || p.accepts[forwardTag(owner)] > 0)
}

// Accepting reports whether the owner's INPUT accepts for IPv4 are there, as many as it has.
func (p Present) Accepting(owner string, rules int) bool {
	return p.inputs == nil || p.inputs["iptables"][forwardTag(owner)] >= rules
}

// Opened reports whether what OpenInput let in for the owner is still let in.
func (p Present) Opened(owner string, o InputOpening) bool {
	for tool, tags := range p.inputs {
		if tags[forwardTag(owner)] < len(o.rules(tool)) {
			return false
		}
	}
	return true
}

// Owners lists the owners with a prefix that have a table.
func (p Present) Owners(prefix string) []string {
	var out []string
	for name := range p.tables {
		if rest, ok := strings.CutPrefix(name, tableName(prefix)); ok {
			out = append(out, prefix+rest)
		}
	}
	slices.Sort(out)
	return out
}

// Look reads what is installed; ok is false when nft cannot say.
func Look() (p Present, ok bool) {
	if !host.has("nft") {
		return Present{}, false
	}
	out, err := host.run("", "nft", "list", "tables")
	if err != nil {
		return Present{}, false
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[0] == "table" {
			names = append(names, f[2])
		}
	}
	p = PresentOf(names...)
	if !host.has("iptables") {
		return p, true
	}
	p.accepts, p.inputs = map[string]int{}, map[string]map[string]int{}
	for _, tool := range []string{"iptables", "ip6tables"} {
		if !host.has(tool) {
			continue
		}
		forward, ferr := host.run("", tool, "-w", "5", "-S", "FORWARD")
		input, ierr := host.run("", tool, "-w", "5", "-S", "INPUT")
		if ferr != nil || ierr != nil {
			p.accepts, p.inputs = nil, nil
			return p, true
		}
		for tag, n := range tagsIn(forward) {
			p.accepts[tag] += n
		}
		p.inputs[tool] = tagsIn(input)
	}
	return p, true
}

// tagsIn counts the rules of a listing by the tag this package gave them.
func tagsIn(listing string) map[string]int {
	tags := map[string]int{}
	for _, field := range strings.Fields(listing) {
		if tag := strings.Trim(field, `"`); strings.HasPrefix(tag, forwardTag("")) {
			tags[tag]++
		}
	}
	return tags
}

// PresentOf is a Present with these tables and nothing known of the firewall.
func PresentOf(tables ...string) Present {
	p := Present{tables: map[string]bool{}}
	for _, t := range tables {
		p.tables[t] = true
	}
	return p
}
