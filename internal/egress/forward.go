package egress

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// ProtoESP is IPsec's ESP, IP protocol 50: it has no ports, so its forward names none.
const ProtoESP = "esp"

// PortForward sends Low..High of one protocol to TargetLow.. on the far end of a tunnel.
type PortForward struct {
	Proto     string
	Low, High int
	TargetLow int
}

// span is the forward's port or range as nft writes it.
func (f PortForward) span() string {
	if f.Low == f.High {
		return strconv.Itoa(f.Low)
	}
	return strconv.Itoa(f.Low) + "-" + strconv.Itoa(f.High)
}

func (f PortForward) match() string {
	if f.Proto == ProtoESP {
		return "meta l4proto esp"
	}
	return f.Proto + " dport " + f.span()
}

func (f PortForward) destination(target netip.Addr) string {
	host := target.String()
	if target.Is6() {
		host = "[" + host + "]"
	}
	switch {
	case f.Proto == ProtoESP:
		return target.String()
	case f.Low != f.High:
		return host
	case f.TargetLow == 0 || f.TargetLow == f.Low:
		return fmt.Sprintf("%s:%d", host, f.Low)
	default:
		return fmt.Sprintf("%s:%d", host, f.TargetLow)
	}
}

// enableForwarding turns on forwarding for the family the ports are sent on in.
func enableForwarding(target netip.Addr) error {
	if target.Is6() {
		if err := host.enableIPv6Forwarding(); err != nil {
			return fmt.Errorf("egress: enabling IPv6 forwarding: %w", err)
		}
		return nil
	}
	if err := host.enableIPv4Forwarding(); err != nil {
		return fmt.Errorf("egress: enabling IPv4 forwarding: %w", err)
	}
	return nil
}

func filterTool(target netip.Addr) string {
	if target.Is6() {
		return "ip6tables"
	}
	return "iptables"
}

func family(addr netip.Addr) string {
	if addr.Is6() {
		return "ip6"
	}
	return "ip"
}

func validForward(f PortForward) error {
	if f.Proto == ProtoESP {
		return nil
	}
	if f.Proto != "tcp" && f.Proto != "udp" {
		return fmt.Errorf("egress: protocol %q is not tcp, udp or esp", f.Proto)
	}
	if f.Low < 1 || f.High > 65535 || f.High < f.Low {
		return fmt.Errorf("egress: %d-%d is not a port range", f.Low, f.High)
	}
	if f.TargetLow < 0 || f.TargetLow+f.High-f.Low > 65535 {
		return fmt.Errorf("egress: %d-%d does not fit from port %d", f.Low, f.High, f.TargetLow)
	}
	if f.TargetLow != 0 && f.TargetLow != f.Low && f.High-f.Low >= shiftedRangeMax {
		return fmt.Errorf("egress: a range sent to other ports holds at most %d ports", shiftedRangeMax)
	}
	return nil
}

// shiftedRangeMax bounds a range sent to other ports: nftables has no arithmetic, so each port is a map entry.
const shiftedRangeMax = 4096

// localOnly keeps a forward to what is sent to this host itself: without it, traffic this host routes for its own
// VPN users to the same port of any site was sent into the tunnel.
const localOnly = "fib daddr type local "

// dnat is the rule that sends f's port to t; a range moved to other ports goes through a map of them.
func (f PortForward) dnat(t Target) string {
	low := f.Low
	if !t.Local && f.TargetLow != 0 {
		low = f.TargetLow
	}
	if f.Low == f.High || f.Proto == ProtoESP || low == f.Low {
		f.TargetLow = low
		return f.match() + " dnat to " + f.destination(t.Addr)
	}
	host := t.Addr.String()
	if t.Addr.Is6() {
		host = "[" + host + "]"
	}
	ports := make([]string, 0, f.High-f.Low+1)
	for p := f.Low; p <= f.High; p++ {
		ports = append(ports, fmt.Sprintf("%d : %d", p, low+p-f.Low))
	}
	return fmt.Sprintf("%s dnat to %s : %s dport map { %s }", f.match(), host, f.Proto, strings.Join(ports, ", "))
}

// counterName is the counter of what a forward carried one way: "up" from the user, "down" to them.
func (f PortForward) counterName(way string) string {
	return fmt.Sprintf("f_%s_%d_%d_%s", f.Proto, f.Low, f.High, way)
}

// forwardOfCounter reads the forward back out of the name of its counter.
func forwardOfCounter(name string) (PortForward, bool) {
	p := strings.Split(name, "_")
	if len(p) != 5 || p[0] != "f" || p[4] != "up" {
		return PortForward{}, false
	}
	low, err1 := strconv.Atoi(p[2])
	high, err2 := strconv.Atoi(p[3])
	return PortForward{Proto: p[1], Low: low, High: high}, err1 == nil && err2 == nil
}

// accounting counts, per forward and per member, what crosses the forward hook, and what a local member's
// listener takes and answers; each packet meets one map lookup per count.
func accounting(rules []PortForward, members []Member) (counters []string, chains []chain) {
	acct := chain{name: accountChain}
	for _, way := range []struct{ name, direction string }{{"up", "original"}, {"down", "reply"}} {
		var ofMember []string
		for _, m := range members {
			name := m.counterName(way.name)
			counters = append(counters, name)
			ofMember = append(ofMember, fmt.Sprintf("%s : %q", m.Addr, name))
		}
		member := ""
		if len(members) > 0 {
			member = fmt.Sprintf(" counter name ct reply %s saddr map { %s }", family(members[0].Addr), strings.Join(ofMember, ", "))
		}
		for _, proto := range []string{"tcp", "udp"} {
			var ports []string
			for _, f := range rules {
				if f.Proto != proto {
					continue
				}
				counters = append(counters, f.counterName(way.name))
				ports = append(ports, fmt.Sprintf("%s : %q", f.span(), f.counterName(way.name)))
			}
			if len(ports) > 0 {
				acct.rules = append(acct.rules, fmt.Sprintf("ct status dnat ct direction %s meta l4proto %s counter name ct original proto-dst map { %s }%s",
					way.direction, proto, strings.Join(ports, ", "), member))
			}
		}
		for _, f := range rules {
			if f.Proto == ProtoESP {
				counters = append(counters, f.counterName(way.name))
				acct.rules = append(acct.rules, fmt.Sprintf("ct status dnat ct direction %s meta l4proto esp counter name %q%s", way.direction, f.counterName(way.name), member))
			}
		}
	}
	return counters, []chain{acct}
}

func mssRules(devices string) []string {
	var rules []string
	for _, m := range bothWays(devices) {
		rules = append(rules, m+" tcp flags & (syn | rst) == syn tcp option maxseg size set rt mtu")
	}
	return rules
}

// staysInside drops what is on its way to a target by any way but its tunnel: with the tunnel gone it would leave
// by the default route, past the masquerade, and conntrack would hold its sender to that once the tunnel is back.
func staysInside(targets []Target) chain {
	c := chain{name: "stays_inside", head: "type filter hook forward priority filter; policy accept;"}
	for _, t := range targets {
		way := ""
		if !t.Local {
			way = fmt.Sprintf("oifname != %q ", t.Device)
		}
		c.rules = append(c.rules, fmt.Sprintf("%s daddr %s %sdrop", family(t.Addr), t.Addr, way))
	}
	return c
}

// forwardTable is the relay end of one tunnel's ports: what arrives for them on any other
// interface goes to target through device, optionally from this host's address.
func forwardTable(owner, device string, target netip.Addr, rules []PortForward, masquerade bool) *table {
	t := &table{family: family(target), name: tableName(owner)}
	dev := fmt.Sprintf("%q", device)
	to := chain{name: "to_target"}
	for _, f := range rules {
		to.rules = append(to.rules, f.dnat(Target{Device: device, Addr: target}))
	}
	counters, account := accounting(rules, nil)
	t.counters = counters
	t.chains = append(account, to, chain{
		name: "prerouting", head: "type nat hook prerouting priority dstnat; policy accept;",
		rules: []string{"iifname != " + dev + " " + localOnly + "jump to_target"},
	})
	if masquerade {
		t.chains = append(t.chains, chain{
			name: "postrouting", head: "type nat hook postrouting priority srcnat; policy accept;",
			rules: []string{"oifname " + dev + " masquerade"},
		})
	}
	t.chains = append(t.chains, staysInside([]Target{{Device: device, Addr: target}}),
		chain{name: "clamp_mss", head: "type filter hook forward priority mangle; policy accept;", rules: mssRules(dev)},
		chain{
			name: "count_routed", head: "type filter hook forward priority filter; policy accept;",
			rules: []string{"oifname " + dev + " jump " + accountChain, "iifname " + dev + " jump " + accountChain},
		})
	return t
}

// ApplyForwards installs the relay end of a tunnel's forwarded ports. Calling it again for the same
// owner changes them in one step: connections of the ports that stay go on, the others are cut.
func ApplyForwards(owner, device string, target netip.Addr, rules []PortForward, masquerade bool) error {
	if !ownerPattern.MatchString(owner) {
		return fmt.Errorf("egress: invalid owner %q", owner)
	}
	if !devicePattern.MatchString(device) {
		return fmt.Errorf("egress: invalid device %q", device)
	}
	if !target.IsValid() {
		return fmt.Errorf("egress: no address to forward to")
	}
	for _, f := range rules {
		if err := validForward(f); err != nil {
			return err
		}
	}
	if !host.has("nft") {
		return ErrNoNftables
	}
	before, err := forwardTable(owner, device, target, rules, masquerade).install()
	if err != nil {
		return fmt.Errorf("egress: forwarding ports to %s: %w", target, err)
	}
	if err := enableForwarding(target); err != nil {
		return err
	}
	syncForwardRules(filterTool(target), owner, acceptThrough(device))
	settleFlows(target.Is6(), before, rules, []Target{{Device: device, Addr: target}})
	return nil
}

func acceptThrough(device string) [][]string {
	return [][]string{{"-o", device}, {"-i", device, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED"}}
}

// settleFlows cuts what is tracked otherwise than the rules now say, the ports of the table before included.
func settleFlows(ipv6 bool, before map[string]Counter, rules []PortForward, targets []Target) {
	var gone []PortForward
	for name := range before {
		f, ok := forwardOfCounter(name)
		if ok && !slices.ContainsFunc(rules, func(r PortForward) bool { return r.Proto == f.Proto && r.Low <= f.Low && f.High <= r.High }) {
			gone = append(gone, f)
		}
	}
	forgetFlows(ipv6, func(f Flow) bool {
		if stale(f, rules, targets) {
			return true
		}
		if !f.translated() || slices.ContainsFunc(rules, func(r PortForward) bool { return r.covers(f) }) {
			return false
		}
		return slices.ContainsFunc(gone, func(r PortForward) bool { return r.covers(f) }) &&
			slices.ContainsFunc(targets, func(t Target) bool { return t.Addr == f.ReplySrc })
	})
}

// replyTransaction marks connections that came in through device, and their replies, this host's own
// or those of a machine behind it, so a routing rule on mark sends the replies back the same way.
func replyTransaction(owner, device string, mark uint32) string {
	table := tableName(owner)
	return fmt.Sprintf("add table inet %[1]s\ndelete table inet %[1]s\ntable inet %[1]s {\n"+
		"\tchain prerouting {\n\t\ttype filter hook prerouting priority mangle; policy accept;\n"+
		"\t\tiifname %[2]q ct state new ct mark set 0x%[3]x\n"+
		"\t\tiifname != %[2]q ct mark 0x%[3]x meta mark set 0x%[3]x\n\t}\n"+
		"\tchain output {\n\t\ttype route hook output priority mangle; policy accept;\n"+
		"\t\tct mark 0x%[3]x meta mark set 0x%[3]x\n\t}\n}\n", table, device, mark)
}

// ApplyReplyMark marks what arrives through device so its replies can be routed back.
func ApplyReplyMark(owner, device string, mark uint32) error {
	if !ownerPattern.MatchString(owner) || !devicePattern.MatchString(device) || mark == 0 {
		return fmt.Errorf("egress: invalid reply mark for %q on %q", owner, device)
	}
	if !host.has("nft") {
		return ErrNoNftables
	}
	if out, err := host.run(replyTransaction(owner, device, mark), "nft", "-f", "-"); err != nil {
		return fmt.Errorf("egress: marking replies on %s: %w (%s)", device, err, out)
	}
	return nil
}

// RemoveTables deletes the owner's table in every family the forward and reply rules use, and cuts the
// connections it forwarded: a UDP client that keeps sending would hold on to a target that is gone.
func RemoveTables(owner string) {
	if !ownerPattern.MatchString(owner) || !host.has("nft") {
		return
	}
	var tx strings.Builder
	was := map[bool][]PortForward{}
	for _, fam := range []string{"ip", "ip6", "inet"} {
		have, _ := readTable(fam, tableName(owner))
		for name := range have.counters {
			if f, ok := forwardOfCounter(name); ok {
				was[fam == "ip6"] = append(was[fam == "ip6"], f)
			}
		}
		tx.WriteString(dropTable(fam, tableName(owner)))
	}
	if out, err := host.run(tx.String(), "nft", "-f", "-"); err != nil {
		logger.Warning("egress: removing tables of ", owner, ": ", err, " ", out)
	}
	removeForwardRules(owner)
	for ipv6, rules := range was {
		forgetFlows(ipv6, func(f Flow) bool {
			return f.translated() && slices.ContainsFunc(rules, func(r PortForward) bool { return r.covers(f) })
		})
	}
}
