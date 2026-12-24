package tunnel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A panel before 0.28 ignores the switch and opens the port: a code carries what is off apart from the settings.
func TestAPairingCodeKeepsSwitchedOffPortsOutOfAnOlderPanelsSight(t *testing.T) {
	end := greClient()
	end.Settings.Forwards = []PortForward{{Listen: "443", Note: "web"}, {Listen: "8443", Target: "2096", Off: true, Note: "for later"}}
	end = normalized(t, end)
	code, err := PairingCode(end, "203.0.113.10")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := decodeBase64URL(strings.TrimPrefix(code, PairingScheme))
	if err != nil {
		t.Fatal(err)
	}
	// What 0.27 reads of a code: rows of listen, target and proto, in versions 1 and 2.
	var older struct {
		Version  int `json:"v"`
		Settings struct {
			Forwards []struct {
				Listen, Target, Proto string
			} `json:"forwards"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(raw, &older); err != nil {
		t.Fatal(err)
	}
	if older.Version != 1 || len(older.Settings.Forwards) != 1 || older.Settings.Forwards[0].Listen != "443" {
		t.Fatalf("an older panel reads %+v, want version 1 with port 443 alone", older)
	}
	got, err := ParsePairingCode(code)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Settings.Forwards, end.Settings.Forwards) {
		t.Fatalf("this panel reads %+v, want %+v", got.Settings.Forwards, end.Settings.Forwards)
	}
}

// Sent to an older relay, a port for another machine would end at the far end itself.
func TestACodeWithAMachineBehindTheFarEndIsRefusedByOlderPanels(t *testing.T) {
	end := greClient()
	end.Settings.Forwards = []PortForward{{Listen: "443", Host: "192.168.1.5"}}
	end = normalized(t, end)
	if v := pairingVersion(end); v != 3 {
		t.Fatalf("pairing version %d, which 0.27 reads", v)
	}
	end.Settings.Forwards[0].Off = true
	if v := pairingVersion(end); v != 1 {
		t.Fatalf("pairing version %d for a port that is off", v)
	}
}

// An entry that is off holds no port, opens none and is no reason for UDP.
func TestASwitchedOffPortDoesNothing(t *testing.T) {
	relay := normalized(t, Tunnel{ID: 1, Name: "r", Kind: KindReverse, Role: RoleServer, Settings: TunnelSettings{
		Transport: "tcpmux", Port: 8443, Token: "0123456789abcdef0123",
		Forwards: []PortForward{{Listen: "443"}, {Listen: "53", Proto: ProtoBoth, Off: true}, {Listen: "444", Host: "10.0.0.5", Target: "80"}},
	}})
	config := renderBackPack(relay)
	if !strings.Contains(config, `ports = ["443=127.0.0.1:443", "444=10.0.0.5:80"]`) || !strings.Contains(config, "accept_udp = false") {
		t.Fatalf("BackPack is told to serve:\n%s", config)
	}
	if got, want := relay.Holds(), []PortHold{{8443, 8443, ProtoTCP}, {443, 443, ProtoTCP}, {444, 444, ProtoTCP}}; !slices.Equal(got, want) {
		t.Fatalf("holds %+v, want %+v", got, want)
	}
	relay.Settings.Forwards[1].Off = false
	if got := relay.Holds()[1]; got.Proto != ProtoBoth {
		t.Fatalf("port 443 is held for %s; BackPack opens it for UDP too once port 53 needs that", got.Proto)
	}
	v2 := relay
	v2.Settings.Engine, v2.Settings.Forwards = EngineV2, []PortForward{{Listen: "53", Proto: ProtoUDP}}
	if got := v2.Holds()[1]; got.Proto != ProtoUDP {
		t.Fatalf("on engine 2 a UDP port alone is held for %s", got.Proto)
	}
}

func TestListenersAreReadFromProc(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "tcp", "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"+
		"   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 11 1 0 100 0 0 10 0\n"+
		"   1: 00000000:01BB 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12 1 0 100 0 0 10 0\n"+
		"   2: 0A00000A:01BB 0A00000B:C350 01 00000000:00000000 00:00000000 00000000     0        0 13 1 0 100 0 0 10 0\n")
	write(t, dir, "udp6", "  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"+
		"   0: 00000000000000000000000000000000:C9F4 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 21 2 0 0\n")
	var got []string
	for _, l := range listenersIn(dir) {
		got = append(got, l.Proto+" "+l.Addr.String()+" "+l.inode+" "+strconv.Itoa(l.Port))
	}
	if want := []string{"tcp 127.0.0.1 11 8080", "tcp 0.0.0.0 12 443", "udp :: 21 51700"}; !slices.Equal(got, want) {
		t.Fatalf("listeners %q, want %q", got, want)
	}
}

// A new name on the certificate changes no line of the file that names it, but BackPack starts anew all the same.
func TestWhatRestartsBackPack(t *testing.T) {
	end := func(edit func(*TunnelSettings)) Tunnel {
		s := TunnelSettings{Transport: TransportNative, SNI: "192.0.2.7", Forwards: []PortForward{{Listen: "443"}}}
		edit(&s)
		out, err := normalized2(s, RoleServer)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	was := end(func(*TunnelSettings) {})
	for name, c := range map[string]struct {
		to   Tunnel
		want bool
	}{
		"another certificate": {end(func(s *TunnelSettings) { s.SNI = "relay.example.com" }), true},
		"another port":        {end(func(s *TunnelSettings) { s.Forwards[0].Listen = "9443" }), true},
		"a note":              {end(func(s *TunnelSettings) { s.Forwards[0].Note = "the shop" }), false},
		"a port that is off":  {end(func(s *TunnelSettings) { s.Forwards = append(s.Forwards, PortForward{Listen: "80", Off: true}) }), false},
	} {
		if got := RestartsBackPack(was, c.to); got != c.want {
			t.Errorf("%s: restarts = %t, want %t", name, got, c.want)
		}
	}
}

// heldPorts spells out the ports an end holds, one by one.
func heldPorts(t Tunnel) map[int]string {
	ports := map[int]string{}
	for _, h := range t.Holds() {
		for p := h.Low; p <= h.High; p++ {
			ports[p] = h.Proto
		}
	}
	return ports
}
