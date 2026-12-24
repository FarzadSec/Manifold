package service

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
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

// entry is a public port of this server that leads to a client's inbound.
type entry struct {
	port     int
	tcp, udp bool
}

// clientEntries are the ports a client reaches its inbounds at: the inbounds' own, and the shared
// port or fallback parent in front of one that listens on this host alone.
func clientEntries(email string) ([]entry, error) {
	serving, err := servingInbounds([]string{email})
	if err != nil || len(serving) == 0 {
		return nil, err
	}
	db := database.GetDB()
	var inbounds []model.Inbound
	if err := db.Where("enable = ? AND node_id IS NULL", true).Find(&inbounds).Error; err != nil {
		return nil, err
	}
	var shared []model.IngressListener
	if err := db.Where("enable = ?", true).Find(&shared).Error; err != nil {
		return nil, err
	}
	var fallbacks []model.InboundFallback
	if err := db.Find(&fallbacks).Error; err != nil {
		return nil, err
	}
	byID := map[int]*model.Inbound{}
	for i := range inbounds {
		byID[inbounds[i].Id] = &inbounds[i]
	}

	var out []entry
	add := func(port int, tcp, udp bool) {
		for i := range out {
			if out[i].port == port {
				out[i].tcp, out[i].udp = out[i].tcp || tcp, out[i].udp || udp
				return
			}
		}
		out = append(out, entry{port: port, tcp: tcp, udp: udp})
	}
	visited := map[int]bool{}
	var follow func(ib *model.Inbound)
	follow = func(ib *model.Inbound) {
		if ib == nil || visited[ib.Id] {
			return
		}
		visited[ib.Id] = true
		transports := inboundTransports(ib.Protocol, ib.StreamSettings, ib.Settings)
		if listen, ok := listenAddress(ib.Listen); ok && !listen.IsLoopback() && ib.Port > 0 {
			add(ib.Port, transports&transportTCP != 0, transports&transportUDP != 0)
		}
		if transports&transportTCP == 0 {
			return
		}
		for _, in := range shared {
			if leadsTo(in.DefaultTarget, ib) || slices.ContainsFunc(in.Routes, func(r model.IngressRoute) bool { return leadsTo(r.Target, ib) }) {
				add(in.Port, true, false)
			}
		}
		for _, f := range fallbacks {
			if f.ChildId == ib.Id || leadsTo(f.Dest, ib) {
				follow(byID[f.MasterId])
			}
		}
	}
	for _, s := range serving {
		follow(byID[s.Id])
	}
	return out, nil
}

// leadsTo reports whether a target of this host, "port", "host:port" or a socket, is ib's listener.
func leadsTo(target string, ib *model.Inbound) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		if _, numeric := strconv.Atoi(target); numeric != nil {
			return target == ib.Listen
		}
		host, port = "127.0.0.1", target
	}
	if n, err := strconv.Atoi(port); err != nil || n != ib.Port {
		return false
	}
	if host == "localhost" || host == ib.Listen {
		return true
	}
	address, err := netip.ParseAddr(host)
	return err == nil && address.IsLoopback()
}

func tcpEntries(entries []entry) (listeners []netip.AddrPort) {
	for _, e := range entries {
		if e.tcp {
			listeners = append(listeners, netip.AddrPortFrom(netip.IPv4Unspecified(), uint16(e.port)))
		}
	}
	return listeners
}

func parseAddresses(ips []string) map[string]netip.Addr {
	out := map[string]netip.Addr{}
	for _, ip := range ips {
		if addr, err := netip.ParseAddr(strings.Trim(ip, "[]")); err == nil {
			out[ip] = addr.Unmap()
		}
	}
	return out
}

// connectedPeers is what the kernel knows of who is connected; tests substitute their own.
var connectedPeers = xray.ConnectedPeers

// FirewallSees returns those of a client's addresses that a firewall of this server can shut out.
// Behind a CDN or proxy that hands on the address, the packets come from the proxy's.
func FirewallSees(email string, ips []string) []string {
	entries, err := clientEntries(email)
	if err != nil {
		logger.Warning("ip limit: finding the ports of a client:", err)
		return nil
	}
	if len(entries) == 0 {
		return nil
	}
	if slices.ContainsFunc(entries, func(e entry) bool { return e.udp }) {
		// The kernel keeps no list of who sends datagrams.
		return ips
	}
	peers, err := connectedPeers(tcpEntries(entries))
	if err != nil {
		return ips
	}
	// An address seen on another server is that server's to judge.
	elsewhere, _ := (&InboundService{}).GetClientIpNodeAttribution(email)
	local, _ := (&SettingService{}).GetPanelGuid()
	addresses := parseAddresses(ips)
	return slices.DeleteFunc(slices.Clone(ips), func(ip string) bool {
		if guid := elsewhere[ip]; guid != "" && guid != local {
			return false
		}
		return !peers[addresses[ip]]
	})
}

// BlockClientIPs drops what these addresses send to the ports that lead to the client's inbounds
// for a while and closes the connections they have there; the rest of the server stays open.
func BlockClientIPs(email string, ips []string) error {
	entries, err := clientEntries(email)
	if err != nil {
		return err
	}
	addresses := slices.SortedFunc(maps.Values(parseAddresses(ips)), netip.Addr.Compare)
	if len(entries) == 0 || len(addresses) == 0 {
		return nil
	}
	return blockAddresses(entries, addresses)
}

func blockAddresses(entries []entry, addresses []netip.Addr) error {
	ctx, cancel := context.WithTimeout(context.Background(), cutCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nft", "-f", "-")
	cmd.Stdin = strings.NewReader(ipBlockTransaction(entries, addresses))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("nft: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return closeConnections(tcpEntries(entries), addresses)
}

// ipBlockTransaction adds every address and port pair; adding what is there changes nothing. TCP
// and UDP are apart: one port number often leads to two inbounds.
func ipBlockTransaction(entries []entry, addresses []netip.Addr) string {
	var b strings.Builder
	fmt.Fprintf(&b, "add table inet %[1]s\nadd chain inet %[1]s input { type filter hook input priority filter - 5; policy accept; }\nflush chain inet %[1]s input\n", ipBlockTable)
	for _, transport := range []string{"tcp", "udp"} {
		for _, family := range []string{"ip", "ip6"} {
			set, kind := blockSet(family == "ip6", transport), "ipv4_addr"
			if family == "ip6" {
				kind = "ipv6_addr"
			}
			fmt.Fprintf(&b, "add set inet %s %s { type %s . inet_service; flags timeout; }\n", ipBlockTable, set, kind)
			fmt.Fprintf(&b, "add rule inet %s input %s saddr . %s dport @%s drop\n", ipBlockTable, family, transport, set)
		}
	}
	for _, a := range addresses {
		add := func(transport string, port int) {
			fmt.Fprintf(&b, "add element inet %s %s { %s . %d timeout %ds }\n", ipBlockTable, blockSet(a.Is6(), transport), a, port, int(ipBlockFor.Seconds()))
		}
		for _, e := range entries {
			if e.tcp {
				add("tcp", e.port)
			}
			if e.udp {
				add("udp", e.port)
			}
		}
	}
	return b.String()
}

func blockSet(v6 bool, transport string) string {
	if v6 {
		return "blocked6_" + transport
	}
	return "blocked4_" + transport
}
