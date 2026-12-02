package egress

import (
	"net/netip"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// forgetUnforwarded drops conntrack entries of forwarded UDP ports and ESP made before the forward,
// which a client that keeps sending keeps alive past the DNAT; refused TCP ends by itself.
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
