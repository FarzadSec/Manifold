package tunnel

import (
	"slices"
	"testing"
)

// Every tunnel of a server on BackPack v1 has a v2 one both of whose ends are valid, dialled by the
// same side as before, since the other direction may be closed.
func TestEveryV1TunnelHasAPlaceOnV2(t *testing.T) {
	want := map[string]string{
		"l3:udp server": "l3:awg", "l3:udp client": "l3:awg", "l3:quic server": "l3:awg", "l3:quic client": "l3:masque",
		"l3:pck server": "l3:pck", "l3:pck client": "reverse:pck",
		"reverse:tcp server": "l3:pck", "reverse:stealth server": "l3:pck", "reverse:ws server": "l3:pck", "reverse:wss server": "l3:pck",
	}
	for _, row := range v1Rows() {
		// pck and AmneziaWG take an IPv4 address; a tunnel to another sort is refused below.
		if row.Settings.RemoteAddr == "2001:db8::7" {
			row.Settings.RemoteAddr = "198.51.100.7"
		}
		old := normalized(t, row)
		key := old.Protocol() + " " + dialerOf(old)
		moved, changes, err := UpgradeV2(old, "203.0.113.10")
		if err != nil {
			t.Errorf("%s (%s end): %v", key, row.Role, err)
			continue
		}
		wanted := want[key]
		if wanted == "" {
			wanted = old.Protocol()
		}
		if moved.Protocol() != wanted || dialerOf(moved) != dialerOf(old) {
			t.Errorf("%s moves to %s dialled by the %s, want %s", key, moved.Protocol(), dialerOf(moved), wanted)
		}
		if got := slices.Contains(changes, UpgradeOtherProtocol); got != (wanted != old.Protocol()) {
			t.Errorf("%s to %s: said to change the protocol: %t", key, wanted, got)
		}
		if got := slices.Contains(changes, UpgradeNoInterface); got != (old.HasInterface() && !moved.HasInterface()) {
			t.Errorf("%s to %s: said to lose its interface: %t", key, wanted, got)
		}
		// Forty phones that stop in a download leave 1.8's relay-dialled tcp running and this one standing still.
		if got := slices.Contains(changes, UpgradeSharedBuffers); got != (wanted == "l3:pck") {
			t.Errorf("%s to %s: said to share its buffers among all users: %t", key, wanted, got)
		}
		if moved.PairID != old.PairID || moved.Settings.Port != old.Settings.Port || moved.Settings.Token != old.Settings.Token ||
			FormatPortList(moved.Settings.Forwards) != FormatPortList(old.Settings.Forwards) ||
			FormatPortList(moved.Settings.ReverseForwards) != FormatPortList(old.Settings.ReverseForwards) {
			t.Errorf("%s lost something on the way: %+v", key, moved.Settings)
		}
	}
}

func TestAMoveToV2ReplacesAGuessableTokenAndSaysWhatItCannotDo(t *testing.T) {
	old := normalized(t, Tunnel{ID: 1, Name: "x", Kind: KindReverse, Role: RoleServer, Settings: TunnelSettings{Transport: "tcp", Port: 8443, Token: "sixteen-letters-"}})
	moved, changes, err := UpgradeV2(old, "203.0.113.10")
	if err != nil || moved.Settings.Token == old.Settings.Token || !slices.Contains(changes, UpgradeNewToken) {
		t.Fatalf("token %q, changes %v, %v", moved.Settings.Token, changes, err)
	}
	named := normalized(t, Tunnel{ID: 1, Name: "x", Kind: KindL3, Role: RoleServer, Settings: TunnelSettings{
		Carrier: "udp", Port: 8443, Token: v2Token, RemoteAddr: "origin.example.com", LocalIP: "10.80.0.1/30", PeerIP: "10.80.0.2",
	}})
	if moved, _, err = UpgradeV2(named, "203.0.113.10"); err != nil || moved.Protocol() != "l3:xdi" {
		t.Fatalf("a tunnel to a host name, which AmneziaWG cannot dial, moves to %s, %v", moved.Protocol(), err)
	}
	six := normalized(t, Tunnel{ID: 1, Name: "x", Kind: KindReverse, Role: RoleServer, Settings: TunnelSettings{
		Transport: "wss", Dialer: RoleServer, Port: 8443, Token: v2Token, RemoteAddr: "2001:db8::7",
	}})
	if _, _, err = UpgradeV2(six, "2001:db8::1"); err == nil {
		t.Fatal("a tunnel over IPv6 moved to pck, which has none")
	}
	if _, _, err = UpgradeV2(moved, ""); err == nil {
		t.Fatal("a tunnel already on v2 was moved")
	}
}
