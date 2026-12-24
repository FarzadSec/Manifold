package egress

import (
	"net/netip"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// Flow is one tracked connection as it reached this host; ReplySrc and ReplyPort are who answers it,
// which a DNAT makes another address than Dst.
type Flow struct {
	Proto     string
	Src       netip.Addr
	Dst       netip.Addr
	DstPort   int
	ReplySrc  netip.Addr
	ReplyPort int
	// Open is false for a TCP connection that ended and waits to be forgotten.
	Open bool
}

func (f Flow) translated() bool { return f.ReplySrc != f.Dst }

// covers reports whether the forward takes what f was sent to.
func (r PortForward) covers(f Flow) bool {
	if r.Proto != f.Proto {
		return false
	}
	return r.Proto == ProtoESP || (r.Low <= f.DstPort && f.DstPort <= r.High)
}

// arrivesAt is the port a flow of this forward must reach on t.
func (r PortForward) arrivesAt(f Flow, t Target) int {
	if r.Proto == ProtoESP {
		return f.ReplyPort
	}
	if t.Local || r.TargetLow == 0 {
		return f.DstPort
	}
	return r.TargetLow + f.DstPort - r.Low
}

// stale reports whether f is tracked for a port of rules in a way the rules no longer say: never forwarded,
// which refused TCP ends by itself, or sent to an address or port that is no target now.
func stale(f Flow, rules []PortForward, targets []Target) bool {
	for _, r := range rules {
		if !r.covers(f) {
			continue
		}
		if !f.translated() {
			return r.Proto != "tcp"
		}
		for _, t := range targets {
			if t.Addr == f.ReplySrc && r.arrivesAt(f, t) == f.ReplyPort {
				return false
			}
		}
		return true
	}
	return false
}

// forgetFlows drops the tracked connections to this host's own addresses that match, so that the next packet of
// each meets the rules as they are now; a client that keeps sending keeps its entry alive for ever.
func forgetFlows(ipv6 bool, match func(Flow) bool) int {
	own := map[netip.Addr]bool{}
	addrs, err := host.localAddrs()
	if err != nil {
		logger.Warning("egress: reading this host's addresses: ", err)
		return 0
	}
	for _, a := range addrs {
		own[a] = true
	}
	n, err := host.deleteConntrack(ipv6, func(f Flow) bool { return own[f.Dst] && match(f) })
	if err != nil {
		logger.Warning("egress: clearing tracked connections: ", err)
	}
	return n
}

// ForgetFlows cuts the connections that rules sent to any of gone, and returns how many there were.
func ForgetFlows(rules []PortForward, gone []netip.Addr) int {
	if len(rules) == 0 || len(gone) == 0 {
		return 0
	}
	dead := map[netip.Addr]bool{}
	for _, a := range gone {
		dead[a] = true
	}
	return forgetFlows(gone[0].Is6(), func(f Flow) bool {
		if !f.translated() || !dead[f.ReplySrc] {
			return false
		}
		for _, r := range rules {
			if r.covers(f) {
				return true
			}
		}
		return false
	})
}

// Flows lists the connections forwarded by this host that are open now.
func Flows(ipv6 bool) ([]Flow, error) {
	all, err := host.conntrack(ipv6)
	if err != nil {
		return nil, err
	}
	open := all[:0]
	for _, f := range all {
		if f.Open && f.translated() {
			open = append(open, f)
		}
	}
	return open, nil
}

// Covers reports whether a forward takes the port f was sent to.
func Covers(r PortForward, f Flow) bool { return r.covers(f) }
