package service

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	ipLimitJailFile = "/etc/fail2ban/jail.d/manifold-ipl.conf"
	ipBlockTable    = "manifold_iplimit"
	// Long enough to end the use of one account at two places, short enough for a mistake.
	ipBlockFor = 10 * time.Minute
)

// IPLimitJailInstalled reports whether Fail2ban was given the jail that bans what the IP limit
// reports ("manifold iplimit install"); it then bans for as long as the admin chose.
func IPLimitJailInstalled() bool {
	if _, err := os.Stat(ipLimitJailFile); err != nil {
		return false
	}
	_, err := exec.LookPath("fail2ban-client")
	return err == nil
}

// OwnIPBansUsable reports whether the panel can keep an address from an inbound by itself.
func OwnIPBansUsable() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := exec.LookPath("nft")
	return err == nil
}

// BlockClientIPs drops what these addresses send to the client's inbounds for a while and
// closes the connections they have there; the rest of the server stays open to them.
func BlockClientIPs(email string, ips []string) error {
	inbounds, err := servingInbounds([]string{email})
	if err != nil {
		return err
	}
	var ports []int
	for _, ib := range inbounds {
		ports = append(ports, ib.Port)
	}
	var addresses []netip.Addr
	for _, ip := range ips {
		if addr, err := netip.ParseAddr(strings.Trim(ip, "[]")); err == nil {
			addresses = append(addresses, addr.Unmap())
		}
	}
	if len(ports) == 0 || len(addresses) == 0 {
		return nil
	}
	return blockAddresses(ports, addresses)
}

func blockAddresses(ports []int, addresses []netip.Addr) error {
	ctx, cancel := context.WithTimeout(context.Background(), cutCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nft", "-f", "-")
	cmd.Stdin = strings.NewReader(ipBlockTransaction(ports, addresses))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nft: %w: %s", err, strings.TrimSpace(string(out)))
	}
	var listeners []netip.AddrPort
	for _, port := range ports {
		listeners = append(listeners, netip.AddrPortFrom(netip.IPv4Unspecified(), uint16(port)))
	}
	return closeConnections(listeners, addresses)
}

// ipBlockTransaction adds every address and port pair; adding what is there changes nothing.
func ipBlockTransaction(ports []int, addresses []netip.Addr) string {
	var b strings.Builder
	fmt.Fprintf(&b, `add table inet %[1]s
add set inet %[1]s blocked4 { type ipv4_addr . inet_service; flags timeout; }
add set inet %[1]s blocked6 { type ipv6_addr . inet_service; flags timeout; }
add chain inet %[1]s input { type filter hook input priority filter - 5; policy accept; }
flush chain inet %[1]s input
add rule inet %[1]s input meta l4proto { tcp, udp } ip saddr . th dport @blocked4 drop
add rule inet %[1]s input meta l4proto { tcp, udp } ip6 saddr . th dport @blocked6 drop
`, ipBlockTable)
	for _, a := range addresses {
		set := "blocked4"
		if a.Is6() {
			set = "blocked6"
		}
		for _, port := range ports {
			fmt.Fprintf(&b, "add element inet %s %s { %s . %d timeout %ds }\n", ipBlockTable, set, a, port, int(ipBlockFor.Seconds()))
		}
	}
	return b.String()
}
