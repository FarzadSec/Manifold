// Package egress lets the clients of a tunnel reach the internet through this host, and
// only that: it masquerades and accepts their traffic, and holds back what is not for them.
package egress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// ErrNoNftables is returned when the host has no nft command to install NAT with.
var ErrNoNftables = errors.New("egress: the nft command is missing; install the nftables package")

// The owner ends up inside nft syntax and an iptables comment.
var ownerPattern = regexp.MustCompile(`^[a-z0-9]{1,24}$`)

// system is the part of the OS this package drives; tests substitute a fake.
type system interface {
	run(stdin, name string, args ...string) (string, error)
	has(name string) bool
	enableIPv4Forwarding() error
	enableIPv6Forwarding() error
	// deleteConntrack drops the tracked connections that match and says how many there were.
	deleteConntrack(ipv6 bool, match func(Flow) bool) (int, error)
	conntrack(ipv6 bool) ([]Flow, error)
	localAddrs() ([]netip.Addr, error)
}

var host system = osSystem{}

// The device ends up inside a quoted nft string; this is wg-quick's own rule for a name.
var devicePattern = regexp.MustCompile(`^[a-zA-Z0-9_=+.-]{1,15}$`)

// traffic says which packets belong to a tunnel: by source subnet when its
// interfaces come and go (ppp), by interface when it has one of its own.
type traffic struct {
	nat string
	// mss matches each direction of the tunnel's forwarded connections.
	mss     []string
	forward [][]string
	// from and toOwn match what the clients send, and what they send to each other.
	from, toOwn string
	dns         []netip.Addr
}

func fromSubnet(subnet netip.Prefix, dns []string) traffic {
	return traffic{
		from: "ip saddr " + subnet.String(), toOwn: "ip daddr " + subnet.String(), dns: addressesOf(dns),
		nat: fmt.Sprintf("ip saddr %s ip daddr != %s masquerade", subnet, subnet),
		mss: []string{"ip saddr " + subnet.String(), "ip daddr " + subnet.String()},
		forward: [][]string{
			{"-s", subnet.String()},
			{"-d", subnet.String(), "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED"},
		},
	}
}

func fromDevice(device string, dns []string) traffic {
	return traffic{
		from: fmt.Sprintf("iifname %q", device), toOwn: fmt.Sprintf("oifname %q", device), dns: addressesOf(dns),
		nat: fmt.Sprintf("iifname %q oifname != %q masquerade", device, device),
		mss: bothWays(fmt.Sprintf("%q", device)),
		forward: [][]string{
			{"-i", device},
			{"-o", device, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED"},
		},
	}
}

func bothWays(devices string) []string {
	return []string{"iifname " + devices, "oifname " + devices}
}

// mssChain lowers the MSS of every connection a match opens to the smaller MTU of its two
// routes, both ways, so TCP fits a narrow tunnel or a user's VPN without relying on ICMP.
func mssChain(matches []string) string {
	var b strings.Builder
	// Not "mss": nft 1.0.2 (Ubuntu 22.04) reads that as a keyword and rejects the whole table.
	b.WriteString("\tchain clamp_mss {\n\t\ttype filter hook forward priority mangle; policy accept;\n")
	for _, m := range matches {
		fmt.Fprintf(&b, "\t\t%s tcp flags & (syn | rst) == syn tcp option maxseg size set rt mtu\n", m)
	}
	b.WriteString("\t}\n")
	return b.String()
}

// Apply masquerades what leaves subnet, accepts its forwarding and holds back what AllowPrivate leaves out, but
// for the DNS servers its clients are given. Calling it again for an owner replaces that owner's rules.
func Apply(owner string, subnet netip.Prefix, dns []string) error {
	if !subnet.IsValid() || !subnet.Addr().Is4() {
		return fmt.Errorf("egress: %q is not an IPv4 subnet", subnet)
	}
	return apply(owner, fromSubnet(subnet.Masked(), dns))
}

// ApplyDevice is Apply for a tunnel with an interface of its own: whatever
// enters through device is masqueraded, whichever address it carries.
func ApplyDevice(owner, device string, dns []string) error {
	if !devicePattern.MatchString(device) {
		return fmt.Errorf("egress: invalid device %q", device)
	}
	return apply(owner, fromDevice(device, dns))
}

func apply(owner string, t traffic) error {
	if !ownerPattern.MatchString(owner) {
		return fmt.Errorf("egress: invalid owner %q", owner)
	}
	if !host.has("nft") {
		return ErrNoNftables
	}
	if err := installNAT(owner, t); err != nil {
		return err
	}
	if err := host.enableIPv4Forwarding(); err != nil {
		return fmt.Errorf("egress: enabling IPv4 forwarding: %w", err)
	}
	syncForwardRules("iptables", owner, t.forward)
	return nil
}

// installNAT writes the NAT and its guard in one transaction: there is no NAT that nothing holds back.
func installNAT(owner string, t traffic) error {
	guards.Lock()
	defer guards.Unlock()
	tx := t.guardTable(owner, guards.allowPrivate).replace() + natTransaction(owner, t.nat, t.mss)
	if out, err := host.run(tx, "nft", "-f", "-"); err != nil {
		return fmt.Errorf("egress: applying NAT for %s: %w (%s)", owner, err, out)
	}
	guards.tunnels[owner] = t
	return nil
}

// RequireIPsec drops packets for a UDP port of this host that did not arrive
// through IPsec. Remove, with the same owner, lifts it.
func RequireIPsec(owner string, port int) error {
	if !ownerPattern.MatchString(owner) {
		return fmt.Errorf("egress: invalid owner %q", owner)
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("egress: %d is not a UDP port", port)
	}
	if !host.has("nft") {
		return ErrNoNftables
	}
	table := tableName(owner)
	guard := fmt.Sprintf("add table ip %[1]s\ndelete table ip %[1]s\n"+
		"table ip %[1]s {\n"+
		"\tchain input {\n"+
		"\t\ttype filter hook input priority 0; policy accept;\n"+
		"\t\tudp dport %[2]d meta ipsec missing drop\n"+
		"\t}\n}\n", table, port)
	if out, err := host.run(guard, "nft", "-f", "-"); err != nil {
		return fmt.Errorf("egress: requiring IPsec for UDP port %d: %w (%s)", port, err, out)
	}
	return nil
}

// Remove withdraws everything Apply or RequireIPsec installed for owner.
func Remove(owner string) {
	if !ownerPattern.MatchString(owner) {
		return
	}
	guards.Lock()
	delete(guards.tunnels, owner)
	if host.has("nft") {
		if out, err := host.run(Unguard(owner)+natTransaction(owner, "", nil), "nft", "-f", "-"); err != nil {
			logger.Warning("egress: removing NAT for ", owner, ": ", err, " ", out)
		}
	}
	guards.Unlock()
	removeForwardRules(owner)
}

func tableName(owner string) string { return "manifold_" + owner }

func forwardTag(owner string) string { return "manifold:" + owner }

// natTransaction replaces the owner's table atomically; an empty rule only
// deletes it, and "add" first keeps the delete valid when the table is absent.
func natTransaction(owner, rule string, mss []string) string {
	table := tableName(owner)
	tx := fmt.Sprintf("add table ip %s\ndelete table ip %s\n", table, table)
	if rule == "" {
		return tx
	}
	return tx + fmt.Sprintf("table ip %s {\n"+
		"\tchain postrouting {\n"+
		"\t\ttype nat hook postrouting priority 100; policy accept;\n"+
		"\t\t%s\n"+
		"\t}\n%s}\n", table, rule, mssChain(mss))
}

// syncForwardRules is best effort: with a FORWARD policy of ACCEPT the rules
// are redundant, so a host without iptables still forwards.
func syncForwardRules(tool, owner string, matches [][]string) {
	other := "ip6tables"
	if tool == other {
		other = "iptables"
	}
	syncTagged(tool, "FORWARD", owner, matches)
	removeTagged(other, "FORWARD", owner)
}

// syncTagged leaves in chain exactly the owner's accepts for matches. What is there already stays, and new ones
// go in before old ones go: with a policy of DROP every connection stopped while they were written anew.
func syncTagged(tool, chain, owner string, matches [][]string) {
	have, ok := listTagged(tool, chain, owner)
	if !ok {
		return
	}
	accept := []string{"-m", "comment", "--comment", forwardTag(owner), "-j", "ACCEPT"}
	kept := make([]bool, len(have))
	for _, match := range matches {
		want := append(slices.Clone(match), accept...)
		at := -1
		for i := range have {
			if !kept[i] && at < 0 && sameRule(have[i], want) {
				at = i
			}
		}
		if at >= 0 {
			kept[at] = true
			continue
		}
		args := append([]string{"-w", "5", "-I", chain, "1"}, want...)
		if out, err := host.run("", tool, args...); err != nil {
			logger.Warning("egress: adding ", chain, " accept for ", owner, ": ", err, " ", out)
		}
	}
	for i, rule := range have {
		if !kept[i] {
			deleteTagged(tool, chain, owner, rule)
		}
	}
}

// sameRule compares a rule as iptables lists it with one as it is given: a listed address names its prefix.
func sameRule(listed, given []string) bool {
	return slices.EqualFunc(listed, given, func(a, b string) bool {
		return a == b || a == b+"/32" || a == b+"/128"
	})
}

// removeForwardRules deletes every FORWARD rule carrying the owner's comment,
// whatever subnet or family it was written for.
func removeForwardRules(owner string) {
	removeTagged("iptables", "FORWARD", owner)
	removeTagged("ip6tables", "FORWARD", owner)
}

func removeTagged(tool, chain, owner string) {
	have, _ := listTagged(tool, chain, owner)
	for _, rule := range have {
		deleteTagged(tool, chain, owner, rule)
	}
}

func deleteTagged(tool, chain, owner string, rule []string) {
	if out, err := host.run("", tool, append([]string{"-w", "5", "-D", chain}, rule...)...); err != nil {
		logger.Warning("egress: removing ", chain, " accept for ", owner, ": ", err, " ", out)
	}
}

// listTagged reads the rules of chain that carry the owner's comment; ok is false when the tool cannot say.
func listTagged(tool, chain, owner string) (rules [][]string, ok bool) {
	if !host.has(tool) {
		return nil, false
	}
	listing, err := host.run("", tool, "-w", "5", "-S", chain)
	if err != nil {
		logger.Warning("egress: listing ", chain, " rules: ", err, " ", listing)
		return nil, false
	}
	tag := forwardTag(owner)
	for _, line := range strings.Split(listing, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] != "-A" {
			continue
		}
		// -S quotes the comment; passed back verbatim the quotes would be part of it.
		for i := range fields {
			fields[i] = strings.Trim(fields[i], `"`)
		}
		if hasComment(fields, tag) {
			rules = append(rules, fields[2:])
		}
	}
	return rules, true
}

func hasComment(fields []string, tag string) bool {
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "--comment" && fields[i+1] == tag {
			return true
		}
	}
	return false
}

type osSystem struct{}

func (osSystem) run(stdin, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

func (osSystem) has(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func (osSystem) enableIPv4Forwarding() error {
	return os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1\n"), 0o644)
}

func (osSystem) enableIPv6Forwarding() error {
	return enableIPv6ForwardingIn("/proc/sys/net/ipv6/conf")
}

// enableIPv6ForwardingIn turns IPv6 forwarding on; where it was off, interfaces taking router
// advertisements (accept_ra 1) first get 2, since forwarding makes the kernel ignore 1.
func enableIPv6ForwardingIn(conf string) error {
	if raw, err := os.ReadFile(filepath.Join(conf, "all", "forwarding")); err == nil && strings.TrimSpace(string(raw)) == "1" {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(conf, "*", "accept_ra"))
	for _, path := range paths {
		if raw, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(raw)) == "1" {
			_ = os.WriteFile(path, []byte("2\n"), 0o644)
		}
	}
	return os.WriteFile(filepath.Join(conf, "all", "forwarding"), []byte("1\n"), 0o644)
}
