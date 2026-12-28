package egress

import (
	"net/netip"
	"strings"
	"testing"
)

func forgetGuards(t *testing.T) {
	t.Helper()
	reset := func() { guards.tunnels, guards.allowPrivate, guards.stale = map[string]traffic{}, false, false }
	reset()
	t.Cleanup(reset)
}

// The admin's choice reaches the tunnels that are up, those that come up later, and no tunnel that is gone.
func TestAllowPrivateRewritesEveryRunningTunnel(t *testing.T) {
	forgetGuards(t)
	f := &fakeSystem{commands: map[string]bool{"nft": true}}
	useFake(t, f)
	if err := ApplyDevice("wg7", "mfwg7", nil); err != nil {
		t.Fatal(err)
	}
	if err := Apply("ovpn3", netip.MustParsePrefix("10.8.0.0/24"), nil); err != nil {
		t.Fatal(err)
	}
	Remove("ovpn3")
	f.calls = nil

	const opened = "ip daddr { 10.0.0.0/8, 100.64.0.0/10, 172.16.0.0/12, 192.168.0.0/16 } accept"
	if err := AllowPrivate(true); err != nil {
		t.Fatal(err)
	}
	tx := f.written()
	if len(tx) != 1 || !strings.Contains(tx[0], "table inet manifold_wg7 {") || !strings.Contains(tx[0], opened) {
		t.Fatalf("written for the switch: %q, want the guard of wg7 alone, opened", tx)
	}
	if !strings.Contains(tx[0], "169.254.0.0/16 } drop") || !strings.Contains(tx[0], "tcp dport 25 drop") {
		t.Fatalf("private networks opened the metadata service or mail too:\n%s", tx[0])
	}
	nftCheck(t, tx[0])
	f.calls = nil
	if err := AllowPrivate(true); err != nil || len(f.calls) != 0 {
		t.Fatalf("the same choice again ran %q (%v)", f.argvs(), err)
	}
	if err := Apply("ovpn3", netip.MustParsePrefix("10.8.0.0/24"), nil); err != nil {
		t.Fatal(err)
	}
	if tx := f.written(); !strings.Contains(tx[0], opened) {
		t.Fatalf("a tunnel that came up later does not follow the choice:\n%s", tx[0])
	}
}

// A rewrite nft refused once must not leave a tunnel open for good.
func TestAllowPrivateTriesAgainWhatFailed(t *testing.T) {
	forgetGuards(t)
	f := &fakeSystem{commands: map[string]bool{"nft": true}}
	useFake(t, f)
	if err := AllowPrivate(true); err != nil {
		t.Fatal(err)
	}
	if err := ApplyDevice("wg7", "mfwg7", nil); err != nil {
		t.Fatal(err)
	}
	f.refuse = "manifold_wg7"
	if err := AllowPrivate(false); err == nil || !strings.Contains(err.Error(), "egress: guarding wg7") {
		t.Fatalf("error = %v, want the tunnel that stayed open named", err)
	}
	f.refuse, f.calls = "", nil
	if err := AllowPrivate(false); err != nil {
		t.Fatal(err)
	}
	if tx := f.written(); len(tx) != 1 || !strings.Contains(tx[0], "192.168.0.0/16 } drop") {
		t.Fatalf("written on the next try: %q, want the guard of wg7 closed", tx)
	}
}

// NAT without its guard is the hole itself, so a host that takes one and not the other gets neither.
func TestNoNATWithoutItsGuard(t *testing.T) {
	forgetGuards(t)
	f := &fakeSystem{commands: map[string]bool{"nft": true, "iptables": true}, refuse: "table inet"}
	useFake(t, f)
	if err := ApplyDevice("wg7", "mfwg7", nil); err == nil || !strings.Contains(err.Error(), "applying NAT for wg7") {
		t.Fatalf("error = %v, want the NAT refused", err)
	}
	if len(f.calls) != 1 || f.forwarding {
		t.Fatalf("the tunnel was let through without its guard: %q", f.argvs())
	}
}

func TestGuardRefusesWhatWouldEnterTheRuleset(t *testing.T) {
	for _, tc := range [][2]string{{"awg1; flush ruleset", "xui-awg1"}, {"awg1", `x" accept; "`}} {
		if text, err := Guard(tc[0], tc[1], nil); err == nil {
			t.Errorf("owner %q on device %q was written as\n%s", tc[0], tc[1], text)
		}
	}
	text, err := Guard("awg1", "xui-awg1", []string{" 10.53.0.5 ", "lan.example", "fd00::53", "10.53.0.5", "fe80::1%eth0"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\t\tip daddr { 10.53.0.5 } meta l4proto", "\t\tip6 daddr { fd00::53 } meta l4proto"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	nftCheck(t, text)
}
