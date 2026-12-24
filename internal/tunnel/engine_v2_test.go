package tunnel

import (
	"bytes"
	"cmp"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"maps"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const v2Token = "0123456789abcdef0123456789abcdef0123456789abcdef"

// tomlKeys reads a configuration as "table.key" to the value as written, lists closed up on one line.
func tomlKeys(text string) map[string]string {
	out := map[string]string{}
	table := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "["):
			table = strings.Trim(line, "[]")
		default:
			key, value, _ := strings.Cut(line, "=")
			out[table+"."+strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return out
}

// Where the files differ on purpose: keys Setup leaves out or gives one end only, then two it writes
// that both ends here make from the token without being told.
var beyondSetup = []string{"peer_auth", "skip_optz", "web_port", "id", "peer_setup_key"}

// Setup's numbers for these do not survive a crowd on slow lines: TestAMuxedTunnelSurvivesACrowdOnSlowLines
// says what the panel's have to hold.
var fittedMux = []string{"mux_version", "mux_con", "mux_recievebuffer", "mux_streambuffer"}

// BackPack's engine reads the numbers in a file and never the preset's name, so a number missing or
// wrong here runs a tunnel on another profile than the one it names. testdata/backpack-v2-setup.json
// is what v2.1.0's own Setup wrote for each transport and preset, addresses and secrets masked.
func TestV2FilesCarryWhatBackPacksOwnSetupWrites(t *testing.T) {
	raw, err := os.ReadFile("testdata/backpack-v2-setup.json")
	if err != nil {
		t.Fatal(err)
	}
	var setup map[string]map[string]string
	if err := json.Unmarshal(raw, &setup); err != nil {
		t.Fatal(err)
	}
	for _, name := range slices.Sorted(maps.Keys(setup)) {
		if strings.HasPrefix(name, "udp.") && strings.HasSuffix(name, ".iran") {
			// Setup writes "tcp" for a transport that forwards UDP whatever this says.
			setup[name]["server.port_protocol"], setup[name]["server.accept_udp"] = `"udp"`, "true"
		}
		t.Run(name, func(t *testing.T) {
			relay := setupTwin(t, name)
			end := relay
			if strings.HasSuffix(name, ".kharej") {
				end = normalized(t, Mirror(relay, "203.0.113.10"))
			}
			end.Settings.LocalAddr = "203.0.113.10"
			got := tomlKeys(renderBackPackWith(end, extraPorts{}, endFiles{base: "/run/t1"}))
			for key, want := range setup[name] {
				table, short, _ := strings.Cut(key, ".")
				have, ok := got[key]
				switch {
				case slices.Contains(beyondSetup, short):
				case ok && slices.Contains(fittedMux, short):
				case !ok && (want == `""` || want == "0" || table == "kernel" && want == "false"):
					// Tables written by an encoder name what is not set as well.
				case !ok:
					t.Errorf("%s = %s is missing", key, want)
				case want != "*" && have != want:
					t.Errorf("%s = %s, Setup writes %s", key, have, want)
				}
			}
			for key, have := range got {
				_, short, _ := strings.Cut(key, ".")
				if _, ok := setup[name][key]; !ok && !slices.Contains(beyondSetup, short) {
					t.Errorf("%s = %s is not in Setup's file", key, have)
				}
			}
		})
	}
}

// setupTwin is the relay's end of the tunnel a name such as "kcp.turbo.iran" or "l3-xdi-fec.turbo.kharej" stands for.
func setupTwin(t *testing.T, name string) Tunnel {
	t.Helper()
	kind, rest, _ := strings.Cut(name, ".")
	preset, _, _ := strings.Cut(rest, ".")
	s := TunnelSettings{Engine: EngineV2, Port: 20443, Token: v2Token, RemoteAddr: "198.51.100.7", Forwards: []PortForward{{Listen: "8443", Target: "2096"}}}
	carrier, direct := strings.CutPrefix(kind, "l3-")
	carrier, fec := strings.CutSuffix(carrier, "-fec")
	native := slices.Contains([]string{CarrierAWG, CarrierFOUGRE, CarrierGUEIPIP, CarrierXGRE}, kind)
	if direct || native {
		s.Carrier, s.LocalIP, s.PeerIP = carrier, "10.10.0.1/30", "10.10.0.2"
		// The panel's form for pck, which the files were made with, asks for UDP in another key.
		if carrier != CarrierPCK {
			s.Forwards[0].Proto = ProtoBoth
		}
	} else {
		s.Transport = kind
	}
	if kind == "naive" {
		s.Transport, s.SNI = TransportNative, "203.0.113.10"
	}
	if s.Transport == "udp" {
		s.Forwards[0].Proto = ProtoUDP
	}
	if fec {
		s.FECData, s.FECParity = 10, 3
	}
	if !native {
		s.Preset = preset
	}
	return normalized(t, Tunnel{ID: 1, PairID: "aabbccddeeff", Name: name, Kind: kindOf(s), Role: RoleServer, Enabled: true, Settings: s})
}

func normalized2(s TunnelSettings, role string) (Tunnel, error) {
	s.Engine, s.Port, s.Token = EngineV2, cmp.Or(s.Port, 8443), v2Token
	return Normalize(Tunnel{ID: 3, PairID: "aabbccddeeff", Name: "x", Kind: kindOf(s), Role: role, Enabled: true, Settings: s})
}

// Both ends make the certificate for themselves and the one that dials trusts its own copy, so a byte
// that differs between two runs, or two servers, is a tunnel that never comes up.
func TestTheDerivedCertificateIsTheSameEveryTimeAndServes(t *testing.T) {
	for _, name := range []string{"cdn-example.com", "192.0.2.7"} {
		cert, key, err := derivedCertificate(v2Token, name)
		if err != nil {
			t.Fatal(err)
		}
		again, _, _ := derivedCertificate(v2Token, name)
		if !bytes.Equal(cert, again) {
			t.Fatalf("%s: two certificates from one token differ", name)
		}
		other, _, _ := derivedCertificate(v2Token+"x", name)
		if bytes.Equal(cert, other) {
			t.Fatalf("%s: another token made the same certificate", name)
		}
		pair, err := tls.X509KeyPair(cert, key)
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM(cert)
		a, b := net.Pipe()
		server := tls.Server(a, &tls.Config{Certificates: []tls.Certificate{pair}})
		go func() { _ = server.Handshake() }()
		if err := tls.Client(b, &tls.Config{RootCAs: roots, ServerName: name}).Handshake(); err != nil {
			t.Fatalf("%s: a client that trusts the copy refuses the server: %v", name, err)
		}
		if block, _ := pem.Decode(cert); block == nil || block.Type != "CERTIFICATE" {
			t.Fatal("not a PEM certificate")
		}
	}
}

// The relay's end alone may hold what lets a server pass for it.
func TestOnlyTheEndThatServesHoldsThePrivateKey(t *testing.T) {
	for _, s := range []TunnelSettings{
		{Transport: "wss"},
		{Transport: TransportNative, SNI: "203.0.113.10"},
		{Transport: TransportXHTTP},
		{Transport: TransportVision},
		{Carrier: CarrierMASQUE, LocalIP: "10.80.0.1/30", PeerIP: "10.80.0.2"},
	} {
		relay, err := normalized2(s, RoleServer)
		if err != nil {
			t.Fatal(err)
		}
		client := normalized(t, Mirror(relay, "203.0.113.10"))
		relayFiles, err := certificateFiles(relay)
		if err != nil {
			t.Fatal(err)
		}
		clientFiles, _ := certificateFiles(client)
		at := endFiles{base: "/run/t3"}
		relayText, clientText := renderBackPackWith(relay, extraPorts{}, at), renderBackPackWith(client, extraPorts{}, at)
		name := s.Transport + s.Carrier
		if s.Transport == TransportVision {
			if !strings.Contains(relayText, "private_key") || strings.Contains(clientText, "private_key") || !strings.Contains(clientText, "public_key") {
				t.Errorf("vision: the relay needs the private key and the client the public one\n%s\n%s", relayText, clientText)
			}
			continue
		}
		if relayFiles[".key"] == nil || clientFiles[".key"] != nil {
			t.Errorf("%s: the key is with the relay %t, with the client %t", name, relayFiles[".key"] != nil, clientFiles[".key"] != nil)
		}
		if s.Transport != "wss" && !bytes.Equal(relayFiles[".crt"], clientFiles[".crt"]) {
			t.Errorf("%s: the two ends made different certificates", name)
		}
	}
}

// A pairing code or a push of a v2 end must never run on the v1 release an older panel has.
func TestAnOlderPanelRefusesTheCodeOfAV2End(t *testing.T) {
	relay, err := normalized2(TunnelSettings{Transport: "tcpmux"}, RoleServer)
	if err != nil {
		t.Fatal(err)
	}
	code, err := PairingCode(relay, "203.0.113.10")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := decodeBase64URL(strings.TrimPrefix(code, PairingScheme))
	var p struct {
		Version int `json:"v"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Version <= 2 {
		t.Fatalf("the code is version %d, which panels up to 0.27 take", p.Version)
	}
	back, err := ParsePairingCode(code)
	if err != nil || back.Settings.Engine != EngineV2 || back.Role != RoleClient {
		t.Fatalf("this panel read the code as %+v, %v", back, err)
	}
}

func TestV2RefusesWhatItsEngineCannotRun(t *testing.T) {
	inner := TunnelSettings{LocalIP: "10.80.0.1/30", PeerIP: "10.80.0.2"}
	direct := func(carrier string, edit func(*TunnelSettings)) TunnelSettings {
		s := inner
		s.Carrier, s.RemoteAddr = carrier, "198.51.100.7"
		edit(&s)
		return s
	}
	none := func(*TunnelSettings) {}
	udp := []PortForward{{Listen: "51820", Proto: ProtoUDP}}
	cases := []struct {
		name, role, want string
		s                TunnelSettings
	}{
		{"a relay that dials a reverse tunnel", RoleServer, "no reverse tunnel the relay dials", TunnelSettings{Transport: "tcp", Dialer: RoleServer, RemoteAddr: "198.51.100.7"}},
		{"the udp carrier", RoleServer, "awg is the nearest", direct("udp", none)},
		{"udp through an HTTPS helper", RoleServer, "carries TCP only", TunnelSettings{Transport: TransportXHTTP, Forwards: udp}},
		{"scrap on a websocket", RoleServer, "can be wrapped in", TunnelSettings{Transport: "ws", Encryption: EncryptionScrap}},
		{"splash in the clear", RoleServer, "splash", TunnelSettings{Transport: "tcp", Splash: true}},
		{"stripe under tide", RoleServer, "several sockets", TunnelSettings{Transport: "tide", Stripe: 4}},
		{"throughput off kcp", RoleServer, "for kcp alone", TunnelSettings{Transport: "quic", Preset: PresetThroughput}},
		{"a pck the client end dials", RoleClient, "it is the relay that dials", direct(CarrierPCK, func(s *TunnelSettings) { s.Dialer = RoleClient })},
		{"a masque the relay dials", RoleServer, "it is the client end that dials", direct(CarrierMASQUE, func(s *TunnelSettings) { s.Dialer = RoleServer })},
		{"a name where AmneziaWG needs an address", RoleClient, "dials an IP address", direct(CarrierAWG, func(s *TunnelSettings) { s.RemoteAddr = "relay.example.com" })},
		{"spoof without the relay's address", RoleClient, "on both ends", direct(CarrierSpoof, func(s *TunnelSettings) { s.RemoteAddr = "" })},
		{"UDP alone through AmneziaWG", RoleServer, "not UDP alone", direct(CarrierAWG, func(s *TunnelSettings) { s.Forwards = udp })},
		{"more parity than data", RoleServer, "error correction", direct(CarrierXDI, func(s *TunnelSettings) { s.FECData, s.FECParity = 3, 3 })},
		{"a chameleon port that is the tunnel's", RoleServer, "a port of its own", TunnelSettings{Transport: TransportChameleon, CoverPorts: []int{8443, 2, 3}}},
		{"a forward on a chameleon port", RoleServer, "carries the tunnel itself", TunnelSettings{Transport: TransportChameleon, CoverPorts: []int{2083, 2087, 2096}, Forwards: []PortForward{{Listen: "2087"}}}},
		{"native without the name its certificate carries", RoleServer, "native needs the relay's address", TunnelSettings{Transport: TransportNative}},
		{"the client end's ports over IPv6", RoleClient, "IPv4 only", TunnelSettings{Transport: "tcp", RemoteAddr: "2001:db8::7", ReverseForwards: []PortForward{{Listen: "9090"}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := normalized2(c.s, c.role); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error that says %q", err, c.want)
			}
		})
	}
	weak := TunnelSettings{Engine: EngineV2, Transport: "tcp", Port: 8443, Token: "sixteen-letters-"}
	if _, err := Normalize(Tunnel{Name: "x", Kind: KindReverse, Role: RoleServer, Settings: weak}); err == nil || !strings.Contains(err.Error(), "at least 32") {
		t.Fatalf("a token short enough to guess from a certificate was taken: %v", err)
	}
}

// Every answer the rest of the panel takes from an end's kind: whether it has a device, which ports
// it holds, and whether the other server must know this one's address.
func TestV2EndsReportTheirDevicePortsAndAddresses(t *testing.T) {
	inner := func(carrier string) TunnelSettings {
		return TunnelSettings{Carrier: carrier, RemoteAddr: "198.51.100.7", LocalIP: "10.80.0.1/30", PeerIP: "10.80.0.2"}
	}
	back := []PortForward{{Listen: "9090"}}
	pckBack := inner(CarrierPCK)
	pckBack.ReverseForwards = back
	cases := []struct {
		name          string
		s             TunnelSettings
		device        bool
		relay, client map[int]string
		// needed says which ends' addresses the other one is set up with.
		relayNeeded, clientNeeded bool
	}{
		{"kcp", TunnelSettings{Transport: "kcp"}, false, map[int]string{8443: ProtoUDP}, map[int]string{}, true, false},
		{"udp", TunnelSettings{Transport: "udp"}, false, map[int]string{8443: ProtoBoth}, map[int]string{}, true, false},
		{
			"chameleon with ports",
			TunnelSettings{Transport: TransportChameleon, CoverPorts: []int{2083, 2087, 2096}},
			false,
			map[int]string{8443: ProtoTCP, 2083: ProtoTCP, 2087: ProtoTCP, 2096: ProtoTCP},
			map[int]string{},
			true, false,
		},
		{
			"tcp with the client end's ports",
			TunnelSettings{Transport: "tcp", ReverseForwards: back},
			false,
			map[int]string{8443: ProtoTCP, 8444: ProtoTCP},
			map[int]string{9090: ProtoTCP},
			true, false,
		},
		{"pck", pckBack, false, map[int]string{}, map[int]string{8443: ProtoTCP, 8444: ProtoTCP, 9090: ProtoTCP}, false, true},
		{"xdi", inner(CarrierXDI), true, map[int]string{}, map[int]string{8443: ProtoUDP}, false, true},
		{"spoof", inner(CarrierSpoof), true, map[int]string{8443: ProtoUDP}, map[int]string{8443: ProtoUDP}, true, true},
		{"masque", inner(CarrierMASQUE), true, map[int]string{8443: ProtoUDP}, map[int]string{}, true, false},
		{"awg", inner(CarrierAWG), true, map[int]string{8443: ProtoUDP}, map[int]string{}, true, false},
		{"fou-gre", inner(CarrierFOUGRE), true, map[int]string{8443: ProtoUDP}, map[int]string{8443: ProtoUDP}, true, true},
		{"xgre", inner(CarrierXGRE), true, map[int]string{}, map[int]string{}, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			relay, err := normalized2(c.s, RoleServer)
			if err != nil {
				t.Fatal(err)
			}
			client := normalized(t, Mirror(relay, "203.0.113.10"))
			if relay.HasInterface() != c.device || client.HasInterface() != c.device || relay.MapsPorts() == c.device {
				t.Errorf("device %t and %t, maps ports %t", relay.HasInterface(), client.HasInterface(), relay.MapsPorts())
			}
			if got := heldPorts(relay); !maps.Equal(got, c.relay) {
				t.Errorf("the relay holds %v, want %v", got, c.relay)
			}
			if got := heldPorts(client); !maps.Equal(got, c.client) {
				t.Errorf("the client end holds %v, want %v", got, c.client)
			}
			if relay.ReachedByOther() != c.relayNeeded || client.ReachedByOther() != c.clientNeeded {
				t.Errorf("address needed of the relay %t and of the client end %t", relay.ReachedByOther(), client.ReachedByOther())
			}
			if (client.Settings.RemoteAddr == "203.0.113.10") != c.relayNeeded {
				t.Errorf("the client end is set up with %q for the relay", client.Settings.RemoteAddr)
			}
			twice := normalized(t, Mirror(client, relay.Settings.RemoteAddr))
			if a, b := mustJSON(t, twice.Settings), mustJSON(t, relay.Settings); a != b {
				t.Errorf("mirrored twice the relay's end is\n%s\nnot\n%s", a, b)
			}
			if len(relay.Device()) > 15 || c.s.Carrier == CarrierAWG && !strings.HasPrefix(relay.Device(), "bpawg") {
				t.Errorf("device %q", relay.Device())
			}
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// BackPack v2 has one key for what all of a tunnel's ports carry.
func TestV2OpensPortsForTheProtocolsTheForwardsName(t *testing.T) {
	port := func(proto string) PortForward { return PortForward{Listen: "443", Proto: proto} }
	group := extraPorts{mappings: []string{"169.254.64.3:993=127.0.0.1:993"}, tcp: true}
	for _, c := range []struct {
		name     string
		forwards []PortForward
		extra    extraPorts
		want     string
	}{
		{"nothing", nil, extraPorts{}, `"tcp"`},
		{"tcp", []PortForward{port(ProtoTCP)}, extraPorts{}, `"tcp"`},
		{"udp alone", []PortForward{port(ProtoUDP)}, extraPorts{}, `"udp"`},
		{"udp beside tcp", []PortForward{port(ProtoTCP), {Listen: "51820", Proto: ProtoUDP}}, extraPorts{}, `"both"`},
		{"udp alone beside a group's", []PortForward{port(ProtoUDP)}, group, `"both"`},
		{"udp alone beside a group's udp", []PortForward{port(ProtoUDP)}, extraPorts{mappings: group.mappings, udp: true}, `"udp"`},
		{"tcp that is off beside udp", []PortForward{port(ProtoUDP), {Listen: "8443", Proto: ProtoTCP, Off: true}}, extraPorts{}, `"udp"`},
	} {
		end, err := normalized2(TunnelSettings{Transport: "tcpmux", Forwards: c.forwards}, RoleServer)
		if err != nil {
			t.Fatal(err)
		}
		if got := tomlKeys(renderBackPackWith(end, c.extra, endFiles{}))["server.port_protocol"]; got != c.want {
			t.Errorf("%s: port_protocol = %s, want %s", c.name, got, c.want)
		}
	}
}

// BackPack takes sni's segments on the default route's interface alone, so a server reached at an address
// of another interface never saw the other server; and a kernel carrier's file must name its address.
func TestAV2EndIsBoundToTheAddressItIsReachedAt(t *testing.T) {
	useHost(t, &fakeHost{outputs: map[string]string{
		"ip -4 route get 198.51.100.7":       "198.51.100.7 via 10.0.0.1 dev eth1 src 10.0.0.5 uid 0",
		"ip -4 -o addr show to 203.0.113.10": "3: eth2    inet 203.0.113.10/24 brd 203.0.113.255 scope global eth2",
	}})
	carrier := func(name, remote, local string) TunnelSettings {
		return TunnelSettings{Carrier: name, RemoteAddr: remote, LocalAddr: local, LocalIP: "10.80.0.2/30", PeerIP: "10.80.0.1"}
	}
	for _, c := range []struct {
		name, key, want string
		s               TunnelSettings
	}{
		{"an sni listener told its address", "l3.pck_interface", `"eth2"`, carrier(CarrierSNI, "", "203.0.113.10")},
		{"an sni listener that is not", "l3.pck_interface", "", carrier(CarrierSNI, "", "")},
		{"a kernel carrier", "kernel.local_addr", `"10.0.0.5"`, carrier(CarrierXGRE, "198.51.100.7", "")},
	} {
		end, err := normalized2(c.s, RoleClient)
		if err != nil {
			t.Fatal(err)
		}
		if end, err = onThisServer(end); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := tomlKeys(renderBackPack(end))[c.key]; got != c.want {
			t.Errorf("%s: %s = %s, want %s", c.name, c.key, got, c.want)
		}
	}
	for _, s := range []TunnelSettings{carrier(CarrierXGRE, "203.0.113.99", ""), carrier(CarrierSNI, "", "192.0.2.200")} {
		end, err := normalized2(s, RoleClient)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := onThisServer(end); err == nil {
			t.Errorf("%s on a server without the route or address it needs was given a file", s.Carrier)
		}
	}
}

// formProtocol is one row of testdata/protocols-v2.json, which the form's own table in
// frontend/src/pages/tunnels/protocols.ts is held to as well.
type formProtocol struct {
	ID          string   `json:"id"`
	Dialer      string   `json:"dialer"`
	Usual       string   `json:"usual"`
	BothAddrs   bool     `json:"bothAddrs"`
	Listens     string   `json:"listens"`
	Encryptions []string `json:"encryptions"`
	Splash      bool     `json:"splash"`
	TLS         bool     `json:"tls"`
	Stripe      bool     `json:"stripe"`
	Proxy       bool     `json:"proxy"`
	FEC         bool     `json:"fec"`
	TCPOnly     bool     `json:"tcpOnly"`
	Helpers     []string `json:"helpers"`
	Interface   bool     `json:"interface"`
	MTU         []int    `json:"mtu"`
}

// The form offers a protocol and its options from a table of its own: one that named an option the
// server refuses, or left a protocol out, would only show when an admin saved it.
func TestTheFormsProtocolTableIsTheEngines(t *testing.T) {
	raw, err := os.ReadFile("testdata/protocols-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []formProtocol
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	var got []formProtocol
	for _, tr := range transportsV2 {
		p := formProtocol{
			ID: KindReverse + ":" + tr.name, Dialer: RoleClient, Listens: tr.listens, Encryptions: tr.encryptions,
			Splash: tr.splash, TLS: tr.tls, Stripe: tr.stripe, Proxy: tr.proxy, FEC: tr.name == "kcp",
			TCPOnly: (Tunnel{Kind: KindReverse, Settings: TunnelSettings{Engine: EngineV2, Transport: tr.name}}).TCPOnly(),
		}
		if tr.managed() {
			p.Helpers = tr.helpers[:]
		}
		got = append(got, p)
	}
	for _, c := range carriersV2 {
		p := formProtocol{
			ID: KindL3 + ":" + c.name, Dialer: c.dialer, Usual: c.usual, BothAddrs: c.bothAddrs, Listens: c.listens, FEC: c.datagram,
			Interface: (Tunnel{Kind: KindL3, Settings: TunnelSettings{Engine: EngineV2, Carrier: c.name}}).HasInterface(),
		}
		if p.Interface {
			p.MTU = c.mtuRange[:]
		}
		got = append(got, p)
	}
	if len(got) != len(want) {
		t.Fatalf("%d protocols, the table has %d", len(got), len(want))
	}
	for i := range got {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("%s: %+v, the form's table says %+v", got[i].ID, got[i], want[i])
		}
	}
}

// Two HTTPS tunnels an admin gave one secret met on one loopback address: the relay's second one could
// not listen and stayed down, while the client end said it was up.
func TestTunnelsWithOneSecretKeepTheirInnerAddressesApart(t *testing.T) {
	ends := func(transport string, port int) (relay, client string) {
		mine, err := normalized2(TunnelSettings{Transport: transport, Port: port, RemoteAddr: "198.51.100.7"}, RoleClient)
		if err != nil {
			t.Fatal(err)
		}
		other, err := Normalize(Mirror(mine, "203.0.113.10"))
		if err != nil {
			t.Fatal(err)
		}
		return tomlKeys(renderBackPack(other))["server.bind_addr"], tomlKeys(renderBackPack(mine))["client.remote_addr"]
	}
	relayA, clientA := ends(TransportXHTTP, 443)
	relayB, clientB := ends(TransportVision, 8443)
	if relayA == "" || relayA != clientA || relayB != clientB {
		t.Fatalf("the ends differ: %s and %s, %s and %s", relayA, clientA, relayB, clientB)
	}
	if relayA == relayB {
		t.Fatalf("both tunnels meet their helper at %s", relayA)
	}
}
