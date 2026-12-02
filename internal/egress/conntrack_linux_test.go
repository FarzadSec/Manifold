package egress

import (
	"net"
	"syscall"
	"testing"

	"github.com/vishvananda/netlink"
)

func TestOnlyEntriesTheForwardNeverTouchedAreForgotten(t *testing.T) {
	relay, origin, user := net.ParseIP("203.0.113.1"), net.ParseIP("10.80.0.2"), net.ParseIP("198.51.100.9")
	flow := func(proto uint8, port uint16, repliedBy net.IP) *netlink.ConntrackFlow {
		return &netlink.ConntrackFlow{
			Forward: netlink.IPTuple{Protocol: proto, SrcIP: user, DstIP: relay, DstPort: port},
			Reverse: netlink.IPTuple{Protocol: proto, SrcIP: repliedBy, DstIP: user},
		}
	}
	match := unforwarded{{Proto: "udp", Low: 5000, High: 5010}, {Proto: ProtoESP}}
	for _, tc := range []struct {
		name string
		flow *netlink.ConntrackFlow
		want bool
	}{
		{"UDP to a forwarded port that reached the relay itself", flow(syscall.IPPROTO_UDP, 5005, relay), true},
		{"UDP the forward already sends on", flow(syscall.IPPROTO_UDP, 5005, origin), false},
		{"UDP to another port", flow(syscall.IPPROTO_UDP, 5011, relay), false},
		{"TCP to a forwarded port", flow(syscall.IPPROTO_TCP, 5005, relay), false},
		{"ESP that reached the relay itself", flow(syscall.IPPROTO_ESP, 0, relay), true},
	} {
		if got := match.MatchConntrackFlow(tc.flow); got != tc.want {
			t.Errorf("%s: matched %v, want %v", tc.name, got, tc.want)
		}
	}
}
