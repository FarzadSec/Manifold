package egress

import (
	"net/netip"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// forgetUnforwarded drops the conntrack entries of forwarded UDP ports and ESP made before the
// forward: a client that keeps sending keeps its entry, and the DNAT never applies to it.
// TCP is left alone; its attempts were refused and end by themselves.
func forgetUnforwarded(target netip.Addr, rules []PortForward) {
	var stale []PortForward
	for _, f := range rules {
		if f.Proto == "udp" || f.Proto == ProtoESP {
			stale = append(stale, f)
		}
	}
	if len(stale) == 0 {
		return
	}
	if err := host.deleteConntrack(target.Is6(), stale); err != nil {
		logger.Warning("egress: clearing conntrack entries made before the forward: ", err)
	}
}
