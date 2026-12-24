package egress

import (
	"net/netip"
	"testing"
)

func TestOnlyFlowsTheRulesNoLongerSayAreStale(t *testing.T) {
	relay, origin, other, user := netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("10.80.0.2"), netip.MustParseAddr("10.80.9.2"), netip.MustParseAddr("198.51.100.9")
	flow := func(proto string, port int, by netip.Addr, byPort int) Flow {
		return Flow{Proto: proto, Src: user, Dst: relay, DstPort: port, ReplySrc: by, ReplyPort: byPort, Open: true}
	}
	rules := []PortForward{
		{Proto: "udp", Low: 5000, High: 5010, TargetLow: 5000},
		{Proto: "udp", Low: 6000, High: 6010, TargetLow: 7000},
		{Proto: "tcp", Low: 443, High: 443, TargetLow: 2096},
		{Proto: ProtoESP},
	}
	targets := []Target{{Device: "mft1", Addr: origin}}
	for _, tc := range []struct {
		name string
		flow Flow
		want bool
	}{
		{"UDP to a forwarded port that reached the relay itself", flow("udp", 5005, relay, 5005), true},
		{"UDP the forward already sends on", flow("udp", 5005, origin, 5005), false},
		{"UDP of a moved range, on its new port", flow("udp", 6003, origin, 7003), false},
		{"UDP of a moved range, still on the port it had", flow("udp", 6003, origin, 6003), true},
		{"UDP to another port", flow("udp", 5011, relay, 5011), false},
		{"TCP that reached a program of the relay", flow("tcp", 443, relay, 443), false},
		{"TCP on the target port", flow("tcp", 443, origin, 2096), false},
		{"TCP on the target port before the change", flow("tcp", 443, origin, 443), true},
		{"TCP on a tunnel that is no target now", flow("tcp", 443, other, 2096), true},
		{"ESP that reached the relay itself", flow(ProtoESP, 0, relay, 0), true},
		{"ESP the forward already sends on", flow(ProtoESP, 0, origin, 0), false},
	} {
		if got := stale(tc.flow, rules, targets); got != tc.want {
			t.Errorf("%s: stale %v, want %v", tc.name, got, tc.want)
		}
	}
}
