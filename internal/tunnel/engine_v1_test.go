package tunnel

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// v1Rows are tunnels as rows written before 0.28 hold them, so none names an engine.
func v1Rows() []Tunnel {
	base := func(kind, role string, s TunnelSettings) Tunnel {
		s.Port, s.Token = 8443, "0123456789abcdef0123456789abcdef"
		return Tunnel{ID: 7, PairID: "aabbccddeeff", Name: "old", Kind: kind, Role: role, Enabled: true, Settings: s}
	}
	both := []PortForward{{Listen: "443", Proto: ProtoTCP}, {Listen: "2053-2060", Proto: ProtoBoth}, {Listen: "8080", Target: "80", Proto: ProtoTCP}}
	udp := []PortForward{{Listen: "51820", Proto: ProtoUDP}, {Listen: "4500", Target: "4501", Proto: ProtoBoth}}
	back := []PortForward{{Listen: "9090", Target: "19090", Proto: ProtoTCP}}
	var rows []Tunnel
	for _, tr := range []string{"tcp", "tcpmux", "stealth", "ws", "wsmux", "wss", "wssmux", "kcp", "quic", "udp", "pck", "xdi"} {
		s := TunnelSettings{Transport: tr, Forwards: both, ProxyProtocol: true}
		if tr == "udp" {
			s.Forwards = udp
		}
		client := s
		client.RemoteAddr = "relay.example.com"
		rows = append(rows, base(KindReverse, RoleServer, s), base(KindReverse, RoleClient, client))
		switch tr {
		case "tcp", "tcpmux", "stealth", "ws", "wsmux", "wss", "wssmux":
			s.ReverseForwards, client.ReverseForwards = back, back
			rows = append(rows, base(KindReverse, RoleServer, s), base(KindReverse, RoleClient, client))
		}
	}
	for _, tr := range []string{"tcp", "stealth", "ws", "wss"} {
		s := TunnelSettings{Transport: tr, Dialer: RoleServer, Forwards: both, ReverseForwards: back}
		server := s
		server.RemoteAddr = "2001:db8::7"
		rows = append(rows, base(KindReverse, RoleServer, server), base(KindReverse, RoleClient, s))
	}
	for _, c := range []string{"udp", "quic", "pck", "sni", "xdi"} {
		for _, dialer := range []string{RoleServer, RoleClient} {
			s := TunnelSettings{Carrier: c, Dialer: dialer, Forwards: both, ReverseForwards: back, MTU: 1360}
			server, client := s, s
			server.LocalIP, server.PeerIP = "10.80.0.1/30", "10.80.0.2"
			client.LocalIP, client.PeerIP = "10.80.0.2/30", "10.80.0.1"
			if dialer == RoleServer {
				server.RemoteAddr = "198.51.100.7"
			} else {
				client.RemoteAddr = "203.0.113.10"
				client.MTU = 0
			}
			rows = append(rows, base(KindL3, RoleServer, server), base(KindL3, RoleClient, client))
		}
	}
	return rows
}

// Every restart of a BackPack process cuts the users crossing it, and one byte of its file
// that moves restarts it: testdata/backpack-v1.txt is what 0.27.0 wrote, but for ranges, which it wrote wrongly.
func TestRowsFromBeforeEngineV2RenderAsTheyDid(t *testing.T) {
	want, err := os.ReadFile("testdata/backpack-v1.txt")
	if err != nil {
		t.Fatal(err)
	}
	sections := strings.Split(string(want), "=== ")[1:]
	rows := v1Rows()
	if len(sections) != len(rows) {
		t.Fatalf("the golden file has %d tunnels, the test %d", len(sections), len(rows))
	}
	m := newManager(t.TempDir(), func() string { return "" })
	for i, row := range rows {
		if got := v1Section(t, m, row); got != sections[i] {
			t.Errorf("row %d changed\n--- was\n%s--- is\n%s", i, sections[i], got)
		}
	}
}

func v1Section(t *testing.T, m *Manager, row Tunnel) string {
	t.Helper()
	n, err := Normalize(row)
	if err != nil {
		t.Fatalf("%s %s %s: %v", row.Kind, row.Settings.Transport, row.Role, err)
	}
	stored, _ := json.Marshal(n.Settings)
	e := &entry{t: n, grouped: extraPorts{mappings: []string{"169.254.64.7:993=127.0.0.1:993"}, udp: true}}
	code, err := PairingCode(n, "192.0.2.9")
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s %s%s %s\n%s\n%s\n%s\n%s", n.Kind, n.Settings.Transport, n.Settings.Carrier, n.Role, stored, m.configFor(e), renderReturn(n), code+"\n")
}
