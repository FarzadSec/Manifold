package egress

import (
	"errors"
	"net"
	"net/netip"
	"syscall"

	"github.com/vishvananda/netlink"
)

// tcpEstablished is the kernel's TCP_CONNTRACK_ESTABLISHED; a connection past it is closing.
const tcpEstablished = 3

func flowOf(c *netlink.ConntrackFlow) Flow {
	f := Flow{
		Src: addrOf(c.Forward.SrcIP), Dst: addrOf(c.Forward.DstIP), DstPort: int(c.Forward.DstPort),
		ReplySrc: addrOf(c.Reverse.SrcIP), ReplyPort: int(c.Reverse.SrcPort), Open: true,
	}
	switch c.Forward.Protocol {
	case syscall.IPPROTO_TCP:
		f.Proto = "tcp"
		if p, ok := c.ProtoInfo.(*netlink.ProtoInfoTCP); ok {
			f.Open = p.State <= tcpEstablished
		}
	case syscall.IPPROTO_UDP:
		f.Proto = "udp"
	case syscall.IPPROTO_ESP:
		f.Proto = ProtoESP
	}
	return f
}

func addrOf(ip net.IP) netip.Addr {
	a, _ := netip.AddrFromSlice(ip)
	return a.Unmap()
}

type flowMatch func(Flow) bool

func (m flowMatch) MatchConntrackFlow(c *netlink.ConntrackFlow) bool { return m(flowOf(c)) }

func deleteConntrackIn(h *netlink.Handle, ipv6 bool, match func(Flow) bool) (int, error) {
	n, err := h.ConntrackDeleteFilters(netlink.ConntrackTable, inetFamily(ipv6), flowMatch(match))
	if errors.Is(err, netlink.ErrDumpInterrupted) {
		// The table changed under the dump, which may have missed entries: once more finds the rest.
		var more uint
		more, err = h.ConntrackDeleteFilters(netlink.ConntrackTable, inetFamily(ipv6), flowMatch(match))
		n += more
	}
	if errors.Is(err, netlink.ErrDumpInterrupted) {
		err = nil
	}
	return int(n), err
}

func conntrackIn(h *netlink.Handle, ipv6 bool) ([]Flow, error) {
	rows, err := h.ConntrackTableList(netlink.ConntrackTable, inetFamily(ipv6))
	if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
		return nil, err
	}
	out := make([]Flow, len(rows))
	for i, c := range rows {
		out[i] = flowOf(c)
	}
	return out, nil
}

func localAddrsIn(h *netlink.Handle) ([]netip.Addr, error) {
	rows, err := h.AddrList(nil, netlink.FAMILY_ALL)
	if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(rows))
	for _, a := range rows {
		out = append(out, addrOf(a.IP))
	}
	return out, nil
}

func withHandle[T any](fn func(*netlink.Handle) (T, error)) (T, error) {
	h, err := netlink.NewHandle(syscall.NETLINK_ROUTE, syscall.NETLINK_NETFILTER)
	if err != nil {
		var none T
		return none, err
	}
	defer h.Close()
	return fn(h)
}

func (osSystem) deleteConntrack(ipv6 bool, match func(Flow) bool) (int, error) {
	return withHandle(func(h *netlink.Handle) (int, error) { return deleteConntrackIn(h, ipv6, match) })
}

func (osSystem) conntrack(ipv6 bool) ([]Flow, error) {
	return withHandle(func(h *netlink.Handle) ([]Flow, error) { return conntrackIn(h, ipv6) })
}

func (osSystem) localAddrs() ([]netip.Addr, error) {
	return withHandle(localAddrsIn)
}

func inetFamily(ipv6 bool) netlink.InetFamily {
	if ipv6 {
		return syscall.AF_INET6
	}
	return syscall.AF_INET
}
