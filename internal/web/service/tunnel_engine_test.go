package service

import (
	"context"
	"io"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

const v2TestToken = "0123456789abcdef0123456789abcdef0123456789abcdef"

func relayNamed(t *testing.T, s *TunnelService, relay *fakeRelay) *model.TunnelRelay {
	t.Helper()
	srv := httptest.NewServer(relay.handler())
	t.Cleanup(srv.Close)
	row, err := s.SaveRelay(0, "uk", srv.URL+"/secret", "relay-secret", false)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func clientEnd(name string, port, relayID int, s tunnel.TunnelSettings) TunnelRequest {
	s.Port, s.Token, s.PublicAddr = port, v2TestToken, "203.0.113.10"
	kind := tunnel.KindReverse
	if s.Carrier != "" {
		kind = tunnel.KindL3
	}
	return TunnelRequest{Name: name, Kind: kind, Role: tunnel.RoleClient, Enable: true, RelayId: relayID, Settings: s}
}

func storedTunnel(t *testing.T, id int) tunnel.Tunnel {
	t.Helper()
	var row model.TunnelEnd
	if err := database.GetDB().First(&row, id).Error; err != nil {
		t.Fatal(err)
	}
	end, err := tunnelFromRow(&row)
	if err != nil {
		t.Fatal(err)
	}
	return end
}

// An older relay would refuse the code after this panel had saved its own end, and leave a tunnel with
// one end; nothing may be saved or sent.
func TestAV2TunnelIsRefusedBeforeSavingWhenItsRelayCannotRunIt(t *testing.T) {
	v2 := tunnel.TunnelSettings{Engine: tunnel.EngineV2, Transport: "tcpmux", RemoteAddr: "198.51.100.7"}
	for name, c := range map[string]struct {
		relay *fakeRelay
		want  string
	}{
		"a relay from before 0.28":       {&fakeRelay{}, "runs Manifold 0.13.0, which has no BackPack 2"},
		"a relay that lacks the program": {&fakeRelay{engines: &TunnelEngines{V1: true}}, "no BackPack 2 program"},
	} {
		t.Run(name, func(t *testing.T) {
			s := initTunnelDB(t)
			relay := relayNamed(t, s, c.relay)
			if _, err := s.Add(clientEnd("new", 8443, relay.Id, v2)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error that says %q", err, c.want)
			}
			var rows int64
			database.GetDB().Model(&model.TunnelEnd{}).Count(&rows)
			if rows != 0 || len(c.relay.codes) != 0 {
				t.Fatalf("%d ends saved and %d sent", rows, len(c.relay.codes))
			}
			old := tunnel.TunnelSettings{Transport: "tcpmux", RemoteAddr: "198.51.100.7"}
			if _, err := s.Add(clientEnd("old", 8443, relay.Id, old)); err != nil {
				t.Fatalf("a BackPack 1 tunnel, which that relay runs, was refused: %v", err)
			}
		})
	}
}

// The two releases do not speak to each other, so a tunnel with one end moved is a tunnel that is down.
func TestMovingToV2ChangesBothEndsOrNeither(t *testing.T) {
	s := initTunnelDB(t)
	relay := &fakeRelay{engines: &TunnelEngines{V1: true, V2: true}}
	row := relayNamed(t, s, relay)
	v, err := s.Add(clientEnd("quic", 8443, row.Id, tunnel.TunnelSettings{Carrier: "udp", LocalIP: "10.80.0.2/30", PeerIP: "10.80.0.1", Forwards: []tunnel.PortForward{{Listen: "443"}}}))
	if err != nil {
		t.Fatal(err)
	}
	relay.codes, relay.refuses = nil, "port 443 is used by an inbound on this server"
	results, err := s.Upgrade([]int{v.Id})
	if err != nil || len(results) != 1 || !strings.Contains(results[0].Error, "nothing was changed") {
		t.Fatalf("a relay that refuses: %+v %v", results, err)
	}
	if end := storedTunnel(t, v.Id); !end.OnV1() || end.Settings.Carrier != "udp" {
		t.Fatalf("this end moved although the relay's did not: %+v", end.Settings)
	}
	relay.refuses = ""
	if results, err = s.Upgrade(nil); err != nil || len(results) != 1 || results[0].Error != "" || results[0].Code != "" {
		t.Fatalf("got %+v %v", results, err)
	}
	here := storedTunnel(t, v.Id)
	there, err := tunnel.ParsePairingCode(relay.codes[len(relay.codes)-1])
	if err != nil {
		t.Fatal(err)
	}
	if !here.OnV2() || !there.OnV2() || here.Protocol() != "l3:awg" || there.Protocol() != "l3:awg" || here.PairID != there.PairID || here.Settings.Token != there.Settings.Token {
		t.Fatalf("this end %+v\nthe relay's %+v", here, there)
	}
	if results, err = s.Upgrade(nil); err != nil || len(results) != 0 {
		t.Fatalf("a tunnel on v2 was moved again: %+v %v", results, err)
	}
}

// A relay that took its new end and whose answer was lost runs BackPack 2 while this end stays on 1.8,
// which do not speak to each other: the panel has to send the old end back, or say it does not know.
func TestALostAnswerToAMoveDoesNotLeaveTheTwoEndsOnTwoReleases(t *testing.T) {
	for name, c := range map[string]struct {
		silent int
		// says is in the first tunnel's error, relayV2 whether the relay is left on the new end.
		says    []string
		imports int
	}{
		"one lost answer":       {1, []string{"its old end was sent back", "nothing was changed"}, 3},
		"two lost answers":      {2, []string{"its old end was sent back", "nothing was changed"}, 4},
		"a relay gone for good": {99, []string{"not known", "relay \"uk\"", "save this tunnel"}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			s := initTunnelDB(t)
			pause := relayRetryPause
			relayRetryPause = time.Millisecond
			t.Cleanup(func() { relayRetryPause = pause })
			relay := &fakeRelay{engines: &TunnelEngines{V1: true, V2: true}}
			row := relayNamed(t, s, relay)
			var ids []int
			for i, name := range []string{"first", "second"} {
				v, err := s.Add(clientEnd(name, 8443+i, row.Id, tunnel.TunnelSettings{Transport: "tcpmux", RemoteAddr: "198.51.100.7"}))
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, v.Id)
			}
			relay.codes, relay.silent = nil, c.silent
			results, err := s.Upgrade(ids)
			if err != nil || len(results) != 2 {
				t.Fatalf("%+v %v", results, err)
			}
			for _, want := range c.says {
				if !strings.Contains(results[0].Error, want) {
					t.Errorf("%q does not say %q", results[0].Error, want)
				}
			}
			if !storedTunnel(t, ids[0]).OnV1() {
				t.Error("this server's end moved without knowing the relay's")
			}
			// A request that was dropped has no answer to wait for: its handler may still be at it.
			relay.mu.Lock()
			codes := slices.Clone(relay.codes)
			relay.mu.Unlock()
			if len(codes) != c.imports {
				t.Fatalf("the relay was sent %d ends, want %d", len(codes), c.imports)
			}
			// What the relay holds of a tunnel is the last end it was sent, answered or not.
			held := map[string]tunnel.Tunnel{}
			for _, code := range codes {
				end, err := tunnel.ParsePairingCode(code)
				if err != nil {
					t.Fatal(err)
				}
				held[end.PairID] = end
			}
			for _, id := range ids {
				here := storedTunnel(t, id)
				if there, sent := held[here.PairID]; sent && there.OnV2() != here.OnV2() {
					t.Errorf("tunnel %d: this end on 2.1 is %t, the relay's %t", id, here.OnV2(), there.OnV2())
				}
			}
			if gone := c.silent > 10; gone == (results[1].Error == "") {
				t.Errorf("the second tunnel after the first: %+v", results[1])
			}
		})
	}
}

// The move is a change of the program, so what the admin wrote on the ports has to come out of it as it went in.
func TestMovingToV2KeepsWhatTheAdminWroteOnThePorts(t *testing.T) {
	for name, settings := range map[string]tunnel.TunnelSettings{
		"reverse":                 {Transport: "tcpmux", RemoteAddr: "198.51.100.7"},
		"reverse the relay dials": {Transport: "tcp", Dialer: tunnel.RoleServer},
		"layer 3":                 {Carrier: "udp", LocalIP: "10.80.0.2/30", PeerIP: "10.80.0.1"},
		"layer 3 over pck":        {Carrier: "pck", LocalIP: "10.80.0.2/30", PeerIP: "10.80.0.1"},
	} {
		t.Run(name, func(t *testing.T) {
			s := initTunnelDB(t)
			settings.Forwards = []tunnel.PortForward{
				{Listen: "443", Proto: tunnel.ProtoTCP, Note: "the shop"},
				{Listen: "8443", Target: "443", Proto: tunnel.ProtoTCP, Host: "192.168.10.5", Note: "the office"},
				{Listen: "2053-2060", Target: "3053-3060", Proto: tunnel.ProtoBoth, Off: true, Note: "later"},
			}
			settings.ReverseForwards = []tunnel.PortForward{{Listen: "9090", Proto: tunnel.ProtoTCP, Off: true}}
			v, err := s.Add(clientEnd("moved", 8445, 0, settings))
			if err != nil {
				t.Fatal(err)
			}
			results, err := s.Upgrade([]int{v.Id})
			if err != nil || len(results) != 1 || results[0].Error != "" {
				t.Fatalf("%+v %v", results, err)
			}
			end := storedTunnel(t, v.Id)
			if !end.OnV2() || !slices.Equal(end.Settings.Forwards, settings.Forwards) || !slices.Equal(end.Settings.ReverseForwards, settings.ReverseForwards) {
				t.Fatalf("on v2 %t with\n%+v\n%+v", end.OnV2(), end.Settings.Forwards, end.Settings.ReverseForwards)
			}
			there, err := tunnel.ParsePairingCode(results[0].Code)
			if err != nil || !slices.Equal(there.Settings.Forwards, settings.Forwards) {
				t.Fatalf("the relay's end is given %+v, %v", there.Settings.Forwards, err)
			}
		})
	}
}

func TestMovingAPairedTunnelToV2GivesTheOtherServersCode(t *testing.T) {
	s := initTunnelDB(t)
	v, err := s.Add(clientEnd("mux", 8443, 0, tunnel.TunnelSettings{Transport: "tcpmux", RemoteAddr: "198.51.100.7"}))
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.Upgrades()
	if err != nil || len(list) != 1 || list[0].From != "reverse:tcpmux" || list[0].To != "reverse:tcpmux" || list[0].Error != "" {
		t.Fatalf("offered %+v %v", list, err)
	}
	if end := storedTunnel(t, v.Id); !end.OnV1() {
		t.Fatal("asking moved the tunnel")
	}
	results, err := s.Upgrade([]int{v.Id})
	if err != nil || len(results) != 1 {
		t.Fatalf("%+v %v", results, err)
	}
	there, err := tunnel.ParsePairingCode(results[0].Code)
	if err != nil || !there.OnV2() || there.Role != tunnel.RoleServer || there.PairID != v.PairId || !storedTunnel(t, v.Id).OnV2() {
		t.Fatalf("the other server's end %+v, %v", there, err)
	}
}

// The relay end makes its certificate before it knows how it is dialled, so its panel must fill that in.
func TestARelayFillsTheAddressANativeTunnelsCertificateNames(t *testing.T) {
	s := initTunnelDB(t)
	req := clientEnd("native", 8443, 0, tunnel.TunnelSettings{Engine: tunnel.EngineV2, Transport: tunnel.TransportNative})
	req.Role = tunnel.RoleServer
	v, err := s.Add(req)
	if err != nil {
		t.Fatal(err)
	}
	pairing, err := s.Pairing(v.Id, "198.51.100.99")
	if err != nil {
		t.Fatal(err)
	}
	there, err := tunnel.ParsePairingCode(pairing.Code)
	if err != nil || v.Settings.SNI != "203.0.113.10" || there.Settings.RemoteAddr != v.Settings.SNI {
		t.Fatalf("the certificate names %q, the client end dials %q, %v", v.Settings.SNI, there.Settings.RemoteAddr, err)
	}
}

func TestRelaysAreHandedTheHelpersTheirEndsRun(t *testing.T) {
	s := initTunnelDB(t)
	relay := &fakeRelay{helpers: map[string]string{}, engines: &TunnelEngines{Arch: "arm64", V2: true, Helpers: []tunnel.HelperStatus{
		{Tool: tunnel.HelperXray, Installed: true}, {Tool: tunnel.HelperSingBox}, {Tool: tunnel.HelperNaive},
	}}}
	row := relayNamed(t, s, relay)
	was := helperArchive
	t.Cleanup(func() { helperArchive = was })
	helperArchive = func(_ context.Context, tool, arch string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(tool + " for " + arch)), nil
	}
	for i, tr := range []string{tunnel.TransportNative, tunnel.TransportXHTTP, "tcpmux"} {
		if _, err := s.Add(clientEnd(tr, 8443+i, row.Id, tunnel.TunnelSettings{Engine: tunnel.EngineV2, Transport: tr, RemoteAddr: "198.51.100.7"})); err != nil {
			t.Fatal(err)
		}
	}
	settled := map[string]time.Time{}
	s.supplyRelays(t.Context(), settled)
	if len(relay.helpers) != 1 || relay.helpers[tunnel.HelperSingBox] != "sing-box for arm64" {
		t.Fatalf("the relay was sent %v; its native end runs sing-box, and it has xray", relay.helpers)
	}
	relay.calls = nil
	s.supplyRelays(t.Context(), settled)
	if slices.ContainsFunc(relay.calls, func(call string) bool { return strings.Contains(call, "/tunnels/") }) {
		t.Fatalf("a supplied relay is asked again every round: %v", relay.calls)
	}
}

// A panel that could not find its own public address could set up no tunnel on its relay, not even one
// its own end dials; and each tunnel of the list looked again, until the request ran out of time.
func TestAServerThatCannotFindItsAddressStillMovesTunnelsItDials(t *testing.T) {
	s := initTunnelDB(t)
	defer stubPublicIPv4(t, "")()
	looked := 0
	found := lookupPublicIPv4
	lookupPublicIPv4 = func() string { looked++; return found() }
	relay := &fakeRelay{engines: &TunnelEngines{V1: true, V2: true}}
	row := relayNamed(t, s, relay)
	for i, st := range []tunnel.TunnelSettings{
		{Transport: "tcpmux", RemoteAddr: "198.51.100.7"},
		{Carrier: "udp", Dialer: tunnel.RoleServer, LocalIP: "10.80.0.2/30", PeerIP: "10.80.0.1"},
		{Carrier: "xdi", Dialer: tunnel.RoleServer, LocalIP: "10.80.0.6/30", PeerIP: "10.80.0.5"},
	} {
		if _, err := s.Add(clientEnd("t"+strconv.Itoa(i), 8443+i*2, row.Id, st)); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.GetDB().Exec(`UPDATE tunnel_ends SET settings = REPLACE(settings, '203.0.113.10', '')`).Error; err != nil {
		t.Fatal(err)
	}
	list, err := s.Upgrades()
	if err != nil || len(list) != 3 || list[0].Error != "" || list[1].Error == "" || list[2].Error == "" {
		t.Fatalf("offered %+v %v", list, err)
	}
	if looked != 1 {
		t.Fatalf("looked for the address %d times", looked)
	}
	results, err := s.Upgrade([]int{list[0].Id})
	if err != nil || len(results) != 1 || results[0].Error != "" {
		t.Fatalf("the tunnel this server dials: %+v %v", results, err)
	}
}

// On a server that reaches none of the services telling its address, as many relays in Iran, the form
// stood without a port and a secret until every one of them had timed out.
func TestTheFormGetsItsPortAndSecretWithoutWaitingForTheAddress(t *testing.T) {
	s := initTunnelDB(t)
	defer stubPublicIPv4(t, "")()
	hung, asked := make(chan struct{}), make(chan struct{}, 1)
	lookupPublicIPv4 = func() string { asked <- struct{}{}; <-hung; return "" }
	got := make(chan *TunnelSuggestion, 1)
	go func() {
		suggestion, _ := s.Suggest()
		got <- suggestion
	}()
	select {
	case suggestion := <-got:
		if suggestion == nil || suggestion.Port == 0 || len(suggestion.Token) < 32 {
			t.Errorf("suggested %+v", suggestion)
		}
	case <-time.After(5 * time.Second):
		t.Error("the form waited for the address")
	}
	<-asked
	close(hung)
}

// A group was checked when it was made alone: a member changed later to a protocol without UDP, or to
// one without an interface, stayed in it and was still sent what it could not carry.
func TestATunnelInAGroupKeepsToWhatTheGroupForwards(t *testing.T) {
	s := initTunnelDB(t)
	relayEnd := func(name string, port int, st tunnel.TunnelSettings) TunnelRequest {
		req := clientEnd(name, port, 0, st)
		req.Role = tunnel.RoleServer
		return req
	}
	mux, err := s.Add(relayEnd("mux", 8443, tunnel.TunnelSettings{Engine: tunnel.EngineV2, Transport: "tcpmux"}))
	if err != nil {
		t.Fatal(err)
	}
	pck, err := s.Add(relayEnd("pck", 8445, tunnel.TunnelSettings{Carrier: "pck", Dialer: tunnel.RoleClient, LocalIP: "10.80.0.1/30", PeerIP: "10.80.0.2"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []TunnelGroupRequest{
		{Name: "web", Members: []int{mux.Id, pck.Id}, Forwards: []tunnel.PortForward{{Listen: "443", Proto: tunnel.ProtoBoth}}, Enable: true},
		{Name: "ipsec", Members: []int{pck.Id, pck.Id + 1}, Forwards: []tunnel.PortForward{{Proto: tunnel.ProtoESP}}, Enable: true},
	} {
		if g.Name == "ipsec" {
			if _, err := s.Add(relayEnd("sni", 8447, tunnel.TunnelSettings{Carrier: "sni", Dialer: tunnel.RoleClient, LocalIP: "10.80.0.5/30", PeerIP: "10.80.0.6"})); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.SaveGroup(0, g); err != nil {
			t.Fatal(err)
		}
	}
	vision := relayEnd("mux", 8443, tunnel.TunnelSettings{Engine: tunnel.EngineV2, Transport: "vision"})
	if _, err := s.Update(mux.Id, vision); err == nil || !strings.Contains(err.Error(), `group "web"`) {
		t.Fatalf("a TCP-only protocol for a group that forwards UDP: %v", err)
	}
	if end := storedTunnel(t, mux.Id); end.Settings.Transport != "tcpmux" {
		t.Fatalf("the refused change was saved: %s", end.Settings.Transport)
	}
	list, err := s.Upgrades()
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	if !strings.Contains(list[0].Error, `group "ipsec"`) || list[1].Error != "" {
		t.Fatalf("pck, which loses its interface, and sni, which keeps it: %+v", list)
	}
}
