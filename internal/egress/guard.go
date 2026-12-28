package egress

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

const (
	// This host and its cloud's own services, whose metadata can hold the server's credentials: never a
	// customer's. Alibaba and Azure keep theirs outside the link-local range.
	hostOnly4 = "100.100.100.200, 127.0.0.0/8, 168.63.129.16, 169.254.0.0/16"
	hostOnly6 = "::1, fd00:ec2::254, fd20:ce::254, fe80::/10"
	// The networks this server stands in: other machines, containers, tunnels and customers.
	private4 = "10.0.0.0/8, 100.64.0.0/10, 172.16.0.0/12, 192.168.0.0/16"
	private6 = "fc00::/7"
)

// guards are the tunnels whose clients are held back here, to write their rules again when the
// admin's choice changes; stale is set while some still follow the choice before.
var guards = struct {
	sync.Mutex
	tunnels      map[string]traffic
	allowPrivate bool
	stale        bool
}{tunnels: map[string]traffic{}}

// guardTable drops what a tunnel's clients send on to where they have no business. It is a table of its
// own because no accept elsewhere, whatever its order, takes back a drop.
func (t traffic) guardTable(owner string, allowPrivate bool) *table {
	private := "drop"
	if allowPrivate {
		private = "accept"
	}
	rules := []string{"ct direction reply accept"}
	var dns4, dns6 []string
	for _, addr := range t.dns {
		if addr.Is4() {
			dns4 = append(dns4, addr.String())
		} else {
			dns6 = append(dns6, addr.String())
		}
	}
	for _, d := range []struct {
		family  string
		servers []string
	}{{"ip", dns4}, {"ip6", dns6}} {
		if len(d.servers) > 0 {
			rules = append(rules, fmt.Sprintf("%s daddr { %s } meta l4proto { tcp, udp } th dport { 53, 853 } accept", d.family, strings.Join(d.servers, ", ")))
		}
	}
	rules = append(rules,
		"ip daddr { "+hostOnly4+" } drop",
		"ip6 daddr { "+hostOnly6+" } drop",
		// A port this host publishes, sent on to a container or through a tunnel.
		"ct status dnat accept",
		"ip daddr { "+private4+" } "+private,
		"ip6 daddr { "+private6+" } "+private,
		t.toOwn+" "+private,
		"tcp dport 25 drop",
	)
	return &table{family: "inet", name: tableName(owner), chains: []chain{
		{name: "from_tunnel", rules: rules},
		{name: "hold_back", head: "type filter hook forward priority filter; policy accept;", rules: []string{t.from + " jump from_tunnel"}},
	}}
}

// addressesOf reads the DNS servers of a client profile, which may name search domains between them.
func addressesOf(dns []string) []netip.Addr {
	var out []netip.Addr
	for _, entry := range dns {
		addr, err := netip.ParseAddr(strings.TrimSpace(entry))
		if addr = addr.Unmap(); err == nil && addr.Zone() == "" && !slices.Contains(out, addr) {
			out = append(out, addr)
		}
	}
	return out
}

// Guard is the nft text that holds back the clients of a tunnel interface, for an engine that writes its
// NAT itself; dns are the servers its client profiles name. Unguard is the text that withdraws it.
func Guard(owner, device string, dns []string) (string, error) {
	if !ownerPattern.MatchString(owner) || !devicePattern.MatchString(device) {
		return "", fmt.Errorf("egress: invalid owner %q or device %q", owner, device)
	}
	guards.Lock()
	defer guards.Unlock()
	return fromDevice(device, dns).guardTable(owner, guards.allowPrivate).replace(), nil
}

func Unguard(owner string) string { return dropTable("inet", tableName(owner)) }

// AllowPrivate says whether the clients of this host's tunnels may reach private networks through it, and each
// other: off unless the admin wants it. The cloud's own addresses and mail to the internet stay closed.
func AllowPrivate(allow bool) error {
	guards.Lock()
	defer guards.Unlock()
	if guards.allowPrivate == allow && !guards.stale {
		return nil
	}
	guards.allowPrivate, guards.stale = allow, false
	var errs []error
	for owner, t := range guards.tunnels {
		if out, err := host.run(t.guardTable(owner, allow).replace(), "nft", "-f", "-"); err != nil {
			errs = append(errs, fmt.Errorf("egress: guarding %s: %w (%s)", owner, err, out))
			guards.stale = true
		}
	}
	if len(guards.tunnels) > 0 && !guards.stale {
		logger.Infof("egress: VPN clients may reach private networks: %v", allow)
	}
	return errors.Join(errs...)
}
