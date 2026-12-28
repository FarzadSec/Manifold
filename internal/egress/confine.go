package egress

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// Confinement is how far another server gets into this one through the tunnels a test builds.
type Confinement struct {
	// Group runs the programs that dial for the other server: they reach it, Served on loopback, and
	// the ports AllowConfined adds.
	Group int
	Peer  []netip.Addr
	// Devices are the test's interfaces, a name or a prefix ending in *. From them only Served and ping
	// answer, and nothing is passed on.
	Devices []string
	Served  int
}

const confinedPorts = "confined_ports"

func (c Confinement) table(owner string) (string, error) {
	if c.Group <= 0 || c.Served < 1 || c.Served > 65535 {
		return "", errors.New("egress: a confinement needs a group and the port it leaves open")
	}
	served := "meta l4proto { tcp, udp } th dport " + strconv.Itoa(c.Served) + " accept"
	// Only the group is held: what the kernel sends from sockets of its own, as a ping's answer, has no
	// group, and "skgid != group accept" let that fall through to the reject.
	programs := chain{name: "from_programs", head: "type filter hook output priority 0; policy accept;", rules: []string{
		"meta skgid " + strconv.Itoa(c.Group) + " jump group_dials",
	}}
	dials := chain{name: "group_dials", rules: []string{
		// Only what opens a connection is held: the rest belongs to one let through here.
		"tcp flags & (syn | ack) != syn accept",
	}}
	for _, a := range c.Peer {
		family := "ip"
		if a = a.Unmap(); a.Is6() {
			family = "ip6"
		}
		dials.rules = append(dials.rules, fmt.Sprintf("%s daddr %s accept", family, a))
	}
	dials.rules = append(dials.rules, "ip daddr 127.0.0.1 "+served, "ip daddr 127.0.0.1 tcp dport @"+confinedPorts+" accept", "reject")
	arrives := chain{name: "from_devices", head: "type filter hook input priority 0; policy accept;"}
	passes := chain{name: "through_host", head: "type filter hook forward priority 0; policy accept;"}
	for _, d := range c.Devices {
		if !devicePattern.MatchString(strings.TrimSuffix(d, "*")) {
			return "", fmt.Errorf("egress: invalid device %q", d)
		}
		arrives.rules = append(arrives.rules, fmt.Sprintf("iifname %q jump served_only", d))
		passes.rules = append(passes.rules, fmt.Sprintf("iifname %q drop", d))
	}
	only := chain{name: "served_only", rules: []string{
		"ct state established,related accept", "meta l4proto { icmp, ipv6-icmp } accept", served, "drop",
	}}
	t := table{family: "inet", name: tableName(owner), chains: []chain{only, dials, programs, arrives, passes}}
	head := fmt.Sprintf("table inet %s {\n", t.name)
	set := fmt.Sprintf("\tset %s {\n\t\ttype inet_service\n\t}\n", confinedPorts)
	return strings.Replace(t.replace(), head, head+set, 1), nil
}

// Confine holds the programs of c.Group and what c.Devices bring to what c names, until Unconfine.
func Confine(owner string, c Confinement) error {
	if !ownerPattern.MatchString(owner) {
		return fmt.Errorf("egress: invalid owner %q", owner)
	}
	rules, err := c.table(owner)
	if err != nil {
		return err
	}
	if !host.has("nft") {
		return ErrNoNftables
	}
	if out, err := host.run(rules, "nft", "-f", "-"); err != nil {
		return fmt.Errorf("egress: confining %s: %w (%s)", owner, err, out)
	}
	return nil
}

// AllowConfined lets the confined programs of owner reach one more TCP port of 127.0.0.1, or no more.
func AllowConfined(owner string, port int, allowed bool) error {
	verb := "add"
	if !allowed {
		verb = "delete"
	}
	if out, err := host.run("", "nft", verb, "element", "inet", tableName(owner), confinedPorts, fmt.Sprintf("{ %d }", port)); err != nil {
		return fmt.Errorf("egress: %s port %d for %s: %w (%s)", verb, port, owner, err, out)
	}
	return nil
}

// Unconfine takes the confinement of owner away.
func Unconfine(owner string) {
	if !ownerPattern.MatchString(owner) || !host.has("nft") {
		return
	}
	if out, err := host.run(dropTable("inet", tableName(owner)), "nft", "-f", "-"); err != nil {
		logger.Warning("egress: lifting the confinement of ", owner, ": ", err, " ", out)
	}
}
