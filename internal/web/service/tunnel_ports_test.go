package service

import (
	"net/netip"
	"reflect"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// The form asks before saving: the lists read with the shared parser, then every check a save
// makes, so a port an inbound or another tunnel holds shows while the admin types.
func TestCheckReadsTheListsAndFindsWhatASaveWouldRefuse(t *testing.T) {
	s := initTunnelDB(t)
	saved, err := s.Add(relayEnd(8443, tunnel.PortForward{Listen: "443"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Create(&model.Inbound{Port: 9443, Enable: true, Protocol: model.VLESS, Tag: "in-9443"}).Error; err != nil {
		t.Fatal(err)
	}
	nodeID := 3
	if err := database.GetDB().Create(&model.Inbound{Port: 7443, Enable: true, Protocol: model.VLESS, Tag: "node-7443", NodeID: &nodeID}).Error; err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name         string
		req          TunnelCheckRequest
		wantForwards []tunnel.PortForward
		wantReturn   int
		wantErr      string
	}{
		{
			name:         "free ports both ways over a reverse tunnel",
			req:          TunnelCheckRequest{Tunnel: relayEnd(9000), ForwardsText: "3053-3054/both, 8080:80", ReverseForwardsText: "9090:19090"},
			wantForwards: []tunnel.PortForward{{Listen: "3053-3054", Proto: tunnel.ProtoBoth}, {Listen: "8080", Target: "80", Proto: tunnel.ProtoTCP}},
			wantReturn:   9001,
		},
		{
			name:         "a client end's port that is off needs no second tunnel",
			req:          TunnelCheckRequest{Tunnel: relayEnd(9000), ForwardsText: "8080", ReverseForwardsText: "!9090:19090"},
			wantForwards: []tunnel.PortForward{{Listen: "8080", Proto: tunnel.ProtoTCP}},
		},
		{
			name:    "a list that does not parse",
			req:     TunnelCheckRequest{Tunnel: relayEnd(9000), ForwardsText: "443/sctp"},
			wantErr: `tunnel: protocol "sctp" must be tcp, udp or both`,
		},
		{
			name:    "UDP alone over BackPack",
			req:     TunnelCheckRequest{Tunnel: relayEnd(9000), ReverseForwardsText: "53/udp"},
			wantErr: "tunnel: a BackPack tunnel forwards TCP, or TCP and UDP together, not UDP alone",
		},
		{
			name:    "a port an inbound holds",
			req:     TunnelCheckRequest{Tunnel: relayEnd(9000), ForwardsText: "9440-9450"},
			wantErr: "port 9443 is used by an inbound on this server; port 9451 is free",
		},
		{
			name:         "an inbound of another node does not hold this server's port",
			req:          TunnelCheckRequest{Tunnel: relayEnd(9000), ForwardsText: "7443"},
			wantForwards: []tunnel.PortForward{{Listen: "7443", Proto: tunnel.ProtoTCP}},
		},
		{
			name:    "a port another tunnel holds",
			req:     TunnelCheckRequest{Tunnel: relayEnd(9000), ForwardsText: "443"},
			wantErr: `port 443 is already used by tunnel "relay"; port 2083 is free`,
		},
		{
			name:         "the tunnel's own ports, when it is edited",
			req:          TunnelCheckRequest{Id: saved.Id, Tunnel: relayEnd(8443), ForwardsText: "443"},
			wantForwards: []tunnel.PortForward{{Listen: "443", Proto: tunnel.ProtoTCP}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := s.Check(tt.req)
			if got.Error != tt.wantErr {
				t.Fatalf("error = %q, want %q", got.Error, tt.wantErr)
			}
			if tt.wantErr != "" {
				return
			}
			if !reflect.DeepEqual(got.Forwards, tt.wantForwards) || got.ReturnPort != tt.wantReturn {
				t.Fatalf("forwards %+v, return port %d; want %+v, %d", got.Forwards, got.ReturnPort, tt.wantForwards, tt.wantReturn)
			}
		})
	}
}

// The form fills ports from the panel's own inbounds, each with what it listens on.
func TestInboundPortsSayWhatEachProtocolNeeds(t *testing.T) {
	s := initTunnelDB(t)
	nodeID := 2
	for _, ib := range []model.Inbound{
		{Port: 443, Protocol: model.VLESS, Tag: "vless", Remark: "vless", StreamSettings: `{"network":"tcp"}`},
		{Port: 8443, Protocol: model.VMESS, Tag: "kcp", StreamSettings: `{"network":"kcp"}`},
		{Port: 8388, Protocol: model.Shadowsocks, Tag: "ss", Settings: `{"network":"tcp,udp"}`},
		{Port: 1194, Protocol: model.OpenVPN, Tag: "ovpn", Settings: `{"server":{"proto":"udp"}}`},
		{Port: 1195, Protocol: model.OpenVPN, Tag: "ovpn-tcp", Settings: `{"server":{"proto":"tcp"}}`},
		{Port: 51820, Protocol: model.WireGuard, Tag: "wg"},
		{Port: 1701, Protocol: model.L2TP, Tag: "l2tp"},
		{Port: 2443, Protocol: model.VLESS, Tag: "on-a-node", NodeID: &nodeID},
	} {
		ib.Enable = true
		if err := database.GetDB().Create(&ib).Error; err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.InboundPorts()
	if err != nil {
		t.Fatal(err)
	}
	byTag := map[string][]tunnel.PortForward{}
	for _, ib := range got {
		byTag[ib.Tag] = ib.Forwards
	}
	udp, tcp := tunnel.ProtoUDP, tunnel.ProtoTCP
	want := map[string][]tunnel.PortForward{
		"vless":    {{Listen: "443", Proto: tcp}},
		"kcp":      {{Listen: "8443", Proto: udp}},
		"ss":       {{Listen: "8388", Proto: tunnel.ProtoBoth}},
		"ovpn":     {{Listen: "1194", Proto: udp}},
		"ovpn-tcp": {{Listen: "1195", Proto: tcp}},
		"wg":       {{Listen: "51820", Proto: udp}},
		"l2tp":     {{Listen: "500", Proto: udp}, {Listen: "4500", Proto: udp}, {Proto: tunnel.ProtoESP}},
	}
	if !reflect.DeepEqual(byTag, want) {
		t.Fatalf("inbound ports = %+v\nwant %+v", byTag, want)
	}
}

// A port is a number and a protocol: TCP 443 was refused beside a Hysteria inbound on UDP 443, and a program that was
// not the panel's own was found only when users did not get through.
func TestAPortIsRefusedOnlyForWhatReallyHoldsIt(t *testing.T) {
	s := initTunnelDB(t)
	for _, ib := range []model.Inbound{
		{Port: 443, Enable: true, Protocol: model.Hysteria, Tag: "hy", Remark: "fast"},
		{Port: 8080, Enable: true, Protocol: model.VLESS, Tag: "vless", Remark: "web"},
	} {
		if err := database.GetDB().Create(&ib).Error; err != nil {
			t.Fatal(err)
		}
	}
	any4, loopback := netip.MustParseAddr("0.0.0.0"), netip.MustParseAddr("127.0.0.1")
	tunnelListeners = func() []tunnel.Listener {
		return []tunnel.Listener{
			{Proto: "tcp", Addr: any4, Port: 9000},
			{Proto: "tcp", Addr: loopback, Port: 9100},
			{Proto: "udp", Addr: any4, Port: 60123},
			{Proto: "tcp", Addr: netip.MustParseAddr("169.254.64.3"), Port: 9200},
		}
	}
	kernel := greRelay(1)
	reverse := relayEnd(8443)
	for _, tc := range []struct {
		name, ports string
		tunnel      TunnelRequest
		want        *TunnelPortConflict
	}{
		{"TCP beside UDP", "443", kernel, nil},
		{"UDP on UDP", "443/udp", kernel, &TunnelPortConflict{Port: 443, Proto: "udp", Holder: heldByInbound, Name: "fast", Free: 8443}},
		{"BackPack opens every port for UDP once one needs it", "443, 53/both", reverse, &TunnelPortConflict{Port: 443, Proto: "udp", Holder: heldByInbound, Name: "fast", Free: 2083}},
		{"a program's port", "9000", kernel, &TunnelPortConflict{Port: 9000, Proto: "tcp", Holder: heldByProgram, Free: 9001}},
		{"inside a range", "8000-8100", kernel, &TunnelPortConflict{Port: 8080, Proto: "tcp", Holder: heldByInbound, Name: "web", Free: 8101}},
		{"a program on loopback, which the relay's rules pass by", "9100", kernel, nil},
		{"a program on loopback, which BackPack cannot share with", "9100", reverse, &TunnelPortConflict{Port: 9100, Proto: "tcp", Holder: heldByProgram, Free: 9101}},
		{"a socket of this server's own queries", "60000-60200/udp", kernel, nil},
		{"a group's own listener", "9200", kernel, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := s.Check(TunnelCheckRequest{Tunnel: tc.tunnel, ForwardsText: tc.ports})
			if tc.want == nil {
				if got.Error != "" {
					t.Fatalf("refused: %s", got.Error)
				}
				return
			}
			if got.Conflict == nil || *got.Conflict != *tc.want || got.Error == "" {
				t.Fatalf("conflict %+v (%s), want %+v", got.Conflict, got.Error, tc.want)
			}
		})
	}
	// The tunnel's own BackPack listens on its ports: editing it must not find itself in the way.
	reverse.Settings.Forwards, reverse.Settings.Token = forwardsOn("7000"), "0123456789abcdef0123"
	v, err := s.Add(reverse)
	if err != nil {
		t.Fatal(err)
	}
	tunnelListeners = func() []tunnel.Listener { return []tunnel.Listener{{Proto: "tcp", Addr: any4, Port: 7000}} }
	got := s.Check(TunnelCheckRequest{Id: v.Id, Tunnel: reverse, ForwardsText: "7000, 7001"})
	if got.Error != "" || !got.Restarts {
		t.Fatalf("editing the tunnel says %+v, want no conflict and a restart of its BackPack", got)
	}
	// A group had BackPack open the tunnel's ports for UDP too, which the tunnel's own list does not say.
	program := "backpack-linux-"
	prevProgram := programOf
	programOf = func(tunnel.Listener) string { return program }
	t.Cleanup(func() { programOf = prevProgram })
	tunnelListeners = func() []tunnel.Listener { return []tunnel.Listener{{Proto: "udp", Addr: any4, Port: 7000}} }
	if got := s.Check(TunnelCheckRequest{Id: v.Id, Tunnel: reverse, ForwardsText: "7000/both"}); got.Error != "" {
		t.Fatalf("the tunnel's own BackPack is in its way: %s", got.Error)
	}
	program = "dnsmasq"
	if got := s.Check(TunnelCheckRequest{Id: v.Id, Tunnel: reverse, ForwardsText: "7000/both"}); got.Conflict == nil || got.Conflict.Name != "dnsmasq" {
		t.Fatalf("another program on the port's UDP side: %+v", got)
	}
	if got := s.Check(TunnelCheckRequest{Id: v.Id, Tunnel: reverse, ForwardsText: "7000"}); got.Restarts {
		t.Fatal("the same ports are said to restart BackPack")
	}
}

// Fifty thousand ports were looked up one by one in the database at every key the admin pressed.
func TestALongRangeIsCheckedAtOnce(t *testing.T) {
	s := initTunnelDB(t)
	start := time.Now()
	if got := s.Check(TunnelCheckRequest{Tunnel: greRelay(1), ForwardsText: "10000-60000/udp"}); got.Error != "" {
		t.Fatal(got.Error)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("checking a range took %s", took)
	}
}
