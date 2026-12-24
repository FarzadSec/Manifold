package tunnel

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const testToken = "0123456789abcdef0123"

// reverseEnd is the relay's end of a BackPack reverse tunnel carrying ports both ways.
func reverseEnd(dialer, transport string) Tunnel {
	return Tunnel{ID: 5, Name: "r", Kind: KindReverse, Role: RoleServer, Enabled: true, Settings: TunnelSettings{
		Transport: transport, Port: 8443, Token: testToken, Dialer: dialer, RemoteAddr: "origin.example.com",
		Forwards:        []PortForward{{Listen: "443"}, {Listen: "2053-2054", Proto: ProtoBoth}},
		ReverseForwards: []PortForward{{Listen: "9090", Target: "19090"}, {Listen: "5353", Proto: ProtoBoth}},
	}}
}

// Either side may open a BackPack tunnel, and the pairing code must make the other end
// with the same dialer, the dialing side holding the other's address and the ports both ways.
func TestPairingCarriesWhoDialsAndBothDirections(t *testing.T) {
	tests := []struct {
		name       string
		end        Tunnel
		wantRemote string
	}{
		{"reverse, the client end dials the relay", reverseEnd(RoleClient, "tcpmux"), "203.0.113.10"},
		{"reverse, the relay dials the client end", reverseEnd(RoleServer, "wss"), ""},
		{"layer 3, the relay dials", Tunnel{Name: "l", Kind: KindL3, Role: RoleServer, Settings: TunnelSettings{
			Carrier: "udp", Port: 9000, Dialer: RoleServer, RemoteAddr: "203.0.113.20", LocalIP: "10.9.0.1/30", PeerIP: "10.9.0.2",
			Forwards: []PortForward{{Listen: "443"}}, ReverseForwards: []PortForward{{Listen: "9090", Proto: ProtoBoth}},
		}}, ""},
		{"layer 3, the client end dials", Tunnel{Name: "l", Kind: KindL3, Role: RoleServer, Settings: TunnelSettings{
			Carrier: "quic", Port: 9000, Dialer: RoleClient, LocalIP: "10.9.0.1/30", PeerIP: "10.9.0.2",
			ReverseForwards: []PortForward{{Listen: "9090", Proto: ProtoBoth}},
		}}, "203.0.113.10"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			end := normalized(t, tt.end)
			code, err := PairingCode(end, "203.0.113.10")
			if err != nil {
				t.Fatal(err)
			}
			other, err := ParsePairingCode(code)
			if err != nil {
				t.Fatal(err)
			}
			if other.Role != RoleClient || other.Settings.Dialer != end.Settings.Dialer {
				t.Fatalf("other end: role %q dialer %q, want client and %q", other.Role, other.Settings.Dialer, end.Settings.Dialer)
			}
			if other.Settings.RemoteAddr != tt.wantRemote {
				t.Fatalf("other end's remote = %q, want %q", other.Settings.RemoteAddr, tt.wantRemote)
			}
			if !reflect.DeepEqual(other.Settings.Forwards, end.Settings.Forwards) || !reflect.DeepEqual(other.Settings.ReverseForwards, end.Settings.ReverseForwards) {
				t.Fatalf("ports differ:\n%+v\n%+v", other.Settings, end.Settings)
			}
			back, err := PairingCode(other, "198.51.100.1")
			if err != nil {
				t.Fatalf("the imported end cannot make a code of its own: %v", err)
			}
			again, _ := ParsePairingCode(back)
			if again.Settings.Dialer != end.Settings.Dialer || again.Role != end.Role {
				t.Fatalf("the round trip changed the dialer: %+v", again.Settings)
			}
		})
	}
}

// A panel from before 0.26 reads version 1 only, and drops a reverse tunnel's dialer: a code
// it would misread has to be refused there instead.
func TestPairingCodeVersionFollowsWhatOlderPanelsRead(t *testing.T) {
	plain := normalized(t, Tunnel{Name: "r", Kind: KindReverse, Role: RoleServer, Settings: TunnelSettings{
		Transport: "tcpmux", Port: 8443, Token: testToken, Forwards: []PortForward{{Listen: "443"}},
	}})
	withReturn := normalized(t, reverseEnd(RoleClient, "tcpmux"))
	relayDials := reverseEnd(RoleServer, "tcp")
	relayDials.Settings.ReverseForwards = nil
	for _, tc := range []struct {
		name string
		end  Tunnel
		want int
	}{
		{"a reverse tunnel as before", plain, 1},
		{"client end ports over a reverse tunnel", withReturn, 2},
		{"a reverse tunnel the relay dials", normalized(t, relayDials), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, err := PairingCode(tc.end, "203.0.113.10")
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := decodeBase64URL(strings.TrimPrefix(code, PairingScheme))
			var p struct {
				Version int `json:"v"`
			}
			_ = json.Unmarshal(raw, &p)
			if p.Version != tc.want {
				t.Fatalf("code version %d, want %d", p.Version, tc.want)
			}
		})
	}
	// A code from an older panel names no dialer: its client end dials, as it always did.
	old := pairing{Version: 1, PairID: "abcdef0123456789", Name: "r", Kind: KindReverse, Role: RoleClient, Settings: TunnelSettings{
		Transport: "tcpmux", Port: 8443, Token: testToken, RemoteAddr: "relay.example.com",
	}}
	raw, _ := json.Marshal(old)
	got, err := ParsePairingCode(PairingScheme + base64URL(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got.Settings.Dialer != RoleClient || !strings.Contains(renderBackPack(got), "[client]\n") {
		t.Fatalf("an old code's end: dialer %q\n%s", got.Settings.Dialer, renderBackPack(got))
	}
}

func TestBackPackConfigForEachDirection(t *testing.T) {
	relayClientDials := normalized(t, reverseEnd(RoleClient, "wssmux"))
	originClientDials := Mirror(relayClientDials, "relay.example.com")
	originClientDials.ID = 9
	relayDials := normalized(t, reverseEnd(RoleServer, "stealth"))
	originRelayDials := Mirror(relayDials, "203.0.113.10")
	originRelayDials.ID = 9
	ret := returnToken(testToken)
	tests := []struct {
		name          string
		end           Tunnel
		main, ret     []string
		notMain       []string
		wantNoReturn  bool
		wantNoMainUDP bool
	}{
		{
			name: "relay, the client end dials",
			end:  relayClientDials,
			main: []string{"[server]\n", `bind_addr = "0.0.0.0:8443"`, `transport = "wssmux"`, `ports = ["443=127.0.0.1:443", "2053-2054"]`, "accept_udp = true"},
			ret:  []string{"[direct]\n", `role = "kharej"`, `addr = "0.0.0.0:8444"`, `transport = "wss"`, `token = "` + ret + `"`, "nodelay = true"},
		},
		{
			name: "client end, it dials",
			end:  originClientDials,
			main: []string{"[client]\n", `remote_addr = "relay.example.com:8443"`, `transport = "wssmux"`},
			ret: []string{
				"[direct]\n", `role = "iran"`, `addr = "relay.example.com:8444"`, `transport = "wss"`, `token = "` + ret + `"`,
				`ports = ["9090=127.0.0.1:19090", "5353=127.0.0.1:5353"]`, "accept_udp = true", "nodelay = true",
			},
			notMain: []string{"9090"},
		},
		{
			name: "relay, it dials",
			end:  relayDials,
			main: []string{
				"[direct]\n", `role = "iran"`, `addr = "origin.example.com:8443"`, `transport = "stealth"`, `token = "` + testToken + `"`,
				`ports = ["443=127.0.0.1:443", "2053-2054"]`, "accept_udp = true", "nodelay = true",
			},
			ret:     []string{"[client]\n", `remote_addr = "origin.example.com:8444"`, `transport = "stealth"`, `token = "` + ret + `"`, "skip_optz = true"},
			notMain: []string{"skip_optz", "web_port"},
		},
		{
			name: "client end, the relay dials it",
			end:  originRelayDials,
			main: []string{"[direct]\n", `role = "kharej"`, `addr = "0.0.0.0:8443"`, `transport = "stealth"`},
			ret: []string{
				"[server]\n", `bind_addr = "0.0.0.0:8444"`, `transport = "stealth"`, `token = "` + ret + `"`,
				`ports = ["9090=127.0.0.1:19090", "5353=127.0.0.1:5353"]`, "accept_udp = true", "proxy_protocol = false",
			},
			notMain: []string{"ports ="},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			main, back := renderBackPack(tt.end), renderReturn(tt.end)
			for _, want := range tt.main {
				if !strings.Contains(main, want) {
					t.Errorf("main config lacks %q:\n%s", want, main)
				}
			}
			for _, wantNot := range tt.notMain {
				if strings.Contains(main, wantNot) {
					t.Errorf("main config has %q:\n%s", wantNot, main)
				}
			}
			for _, want := range tt.ret {
				if !strings.Contains(back, want) {
					t.Errorf("return config lacks %q:\n%s", want, back)
				}
			}
		})
	}
	plain := relayClientDials
	plain.Settings.ReverseForwards = nil
	if got := renderReturn(plain); got != "" {
		t.Fatalf("a tunnel without client end ports runs a return tunnel:\n%s", got)
	}
}

func TestEachEndListensOnItsTunnelPorts(t *testing.T) {
	kcp := reverseEnd(RoleClient, "kcp")
	kcp.Settings.ReverseForwards = nil
	relay := normalized(t, kcp)
	// BackPack 1.8 opens all of a tunnel's ports for UDP as soon as one of them needs it.
	if got, want := heldPorts(relay), map[int]string{8443: ProtoUDP, 443: ProtoBoth, 2053: ProtoBoth, 2054: ProtoBoth}; !reflect.DeepEqual(got, want) {
		t.Fatalf("relay listens on %v, want %v", got, want)
	}
	withReturn := normalized(t, reverseEnd(RoleClient, "tcpmux"))
	if got := heldPorts(withReturn); got[8444] != ProtoTCP || got[8443] != ProtoTCP {
		t.Fatalf("the relay does not hold the return tunnel's port 8444: %v", got)
	}
	if got, want := heldPorts(Mirror(withReturn, "r")), map[int]string{9090: ProtoBoth, 5353: ProtoBoth}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the dialling client end listens on %v, want its own ports only", got)
	}
	relayDials := normalized(t, reverseEnd(RoleServer, "ws"))
	if got := heldPorts(relayDials); got[8443] != "" || got[8444] != "" {
		t.Fatalf("the dialling relay holds a tunnel port: %v", got)
	}
	origin := Mirror(relayDials, "r")
	if got, want := heldPorts(origin), map[int]string{8443: ProtoTCP, 8444: ProtoTCP, 9090: ProtoBoth, 5353: ProtoBoth}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the listening client end holds %v, want %v", got, want)
	}
}

func TestNormalizeRefusesWhatEitherDirectionCannotRun(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*TunnelSettings)
		wantErr string
	}{
		{"a transport BackPack's direct tunnel lacks, when the relay dials", func(s *TunnelSettings) {
			s.Dialer, s.Transport = RoleServer, "kcp"
		}, `tunnel: when the relay dials, BackPack carries the tunnel over tcp, stealth, ws or wss, not "kcp"`},
		{"client end ports over a datagram transport the client end dials", func(s *TunnelSettings) {
			s.Transport = "quic"
		}, `tunnel: the client end's ports travel through a second tunnel it dials, which BackPack builds over tcp, stealth, ws or wss; with "quic" let the relay dial, or choose tcp, tcpmux, stealth, ws, wsmux, wss or wssmux`},
		{"the PROXY protocol when the relay dials", func(s *TunnelSettings) {
			s.Dialer, s.Transport, s.ProxyProtocol = RoleServer, "tcp", true
		}, "tunnel: BackPack sends the PROXY protocol only when the client end dials"},
		{"a dialing relay without the client end's address", func(s *TunnelSettings) {
			s.Dialer, s.Transport, s.RemoteAddr = RoleServer, "tcp", ""
		}, `tunnel: the side that dials needs the other server's address, not ""`},
		{"a forward on the relay's tunnel port", func(s *TunnelSettings) {
			s.Forwards = append(s.Forwards, PortForward{Listen: "8440-8450"})
		}, "tunnel: port 8443 carries the tunnel itself on the relay and cannot be forwarded there"},
		{"a forward on the return tunnel's port", func(s *TunnelSettings) {
			s.Forwards = []PortForward{{Listen: "8444"}}
		}, "tunnel: port 8444 carries the tunnel itself on the relay and cannot be forwarded there"},
		{"a client end forward on its tunnel port when the relay dials", func(s *TunnelSettings) {
			s.Dialer, s.Transport = RoleServer, "tcp"
			s.ReverseForwards = []PortForward{{Listen: "8443"}}
		}, "tunnel: port 8443 carries the tunnel itself on the client end and cannot be forwarded there"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tun := reverseEnd(RoleClient, "tcpmux")
			tt.mutate(&tun.Settings)
			_, err := Normalize(tun)
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// BackPack ignores the PROXY protocol on ws, wss and udp; the end must not claim to send it.
func TestProxyProtocolIsOffWhereBackPackIgnoresIt(t *testing.T) {
	tun := reverseEnd(RoleClient, "ws")
	tun.Settings.ReverseForwards, tun.Settings.ProxyProtocol = nil, true
	got := normalized(t, tun)
	if got.Settings.ProxyProtocol || !strings.Contains(renderBackPack(got), "proxy_protocol = false") {
		t.Fatalf("ws kept the PROXY protocol:\n%s", renderBackPack(got))
	}
}

// BackPack's udp transport exposes its ports over UDP alone: a TCP forward would never be
// carried, and a stored TCP-and-UDP one keeps working as the UDP it always was.
func TestUDPTransportForwardsUDPOnly(t *testing.T) {
	tun := reverseEnd(RoleClient, "udp")
	tun.Settings.ReverseForwards = nil
	tun.Settings.Forwards = []PortForward{{Listen: "51820", Proto: ProtoBoth}, {Listen: "1194", Proto: ProtoUDP}}
	got := normalized(t, tun)
	if want := []PortForward{{Listen: "51820", Proto: ProtoUDP}, {Listen: "1194", Proto: ProtoUDP}}; !reflect.DeepEqual(got.Settings.Forwards, want) {
		t.Fatalf("forwards = %+v, want %+v", got.Settings.Forwards, want)
	}
	if text := renderBackPack(got); !strings.Contains(text, "accept_udp = true") {
		t.Fatalf("the relay does not take UDP:\n%s", text)
	}
	tun.Settings.Forwards = []PortForward{{Listen: "443"}}
	_, err := Normalize(tun)
	if want := "tunnel: BackPack's udp transport carries UDP only, so 443 cannot be forwarded as TCP; write 443/udp or choose another transport"; err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}
