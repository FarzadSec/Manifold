package egress

import (
	"syscall"

	"github.com/vishvananda/netlink"
)

// unforwarded matches entries for these ports whose replies come from where they were sent,
// which no DNAT has touched.
type unforwarded []PortForward

func (u unforwarded) MatchConntrackFlow(flow *netlink.ConntrackFlow) bool {
	if !flow.Forward.DstIP.Equal(flow.Reverse.SrcIP) {
		return false
	}
	for _, f := range u {
		switch {
		case f.Proto == ProtoESP && flow.Forward.Protocol == syscall.IPPROTO_ESP:
			return true
		case f.Proto == "udp" && flow.Forward.Protocol == syscall.IPPROTO_UDP &&
			int(flow.Forward.DstPort) >= f.Low && int(flow.Forward.DstPort) <= f.High:
			return true
		}
	}
	return false
}

func (osSystem) deleteConntrack(ipv6 bool, stale []PortForward) error {
	_, err := netlink.ConntrackDeleteFilters(netlink.ConntrackTable, inetFamily(ipv6), unforwarded(stale))
	return err
}

func inetFamily(ipv6 bool) netlink.InetFamily {
	if ipv6 {
		return syscall.AF_INET6
	}
	return syscall.AF_INET
}
