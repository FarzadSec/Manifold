package service

import (
	"reflect"
	"testing"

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
			wantErr: "port 9443 is used by an inbound on this server",
		},
		{
			name:         "an inbound of another node does not hold this server's port",
			req:          TunnelCheckRequest{Tunnel: relayEnd(9000), ForwardsText: "7443"},
			wantForwards: []tunnel.PortForward{{Listen: "7443", Proto: tunnel.ProtoTCP}},
		},
		{
			name:    "a port another tunnel holds",
			req:     TunnelCheckRequest{Tunnel: relayEnd(9000), ForwardsText: "443"},
			wantErr: `port 443 is already used by tunnel "relay"`,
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
