package wgquick

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// tlv is one netlink attribute, laid out by hand so that the code under test is not its own judge.
func tlv(kind uint16, value ...[]byte) []byte {
	body := bytes.Join(value, nil)
	out := binary.NativeEndian.AppendUint16(nil, uint16(4+len(body)))
	out = binary.NativeEndian.AppendUint16(out, kind)
	out = append(out, body...)
	for len(out)%4 != 0 {
		out = append(out, 0)
	}
	return out
}

func n16(v uint16) []byte { return binary.NativeEndian.AppendUint16(nil, v) }
func n32(v uint32) []byte { return binary.NativeEndian.AppendUint32(nil, v) }
func n64(v uint64) []byte { return binary.NativeEndian.AppendUint64(nil, v) }

func rawKey(t *testing.T, key string) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

const nested = 0x8000

// The numbers are those of include/uapi/linux/wireguard.h: a wrong one makes the kernel refuse
// the change or, worse, apply another.
func TestPeerChangesAreEncodedAsTheKernelReadsThem(t *testing.T) {
	psk := peer("bob", bobKey, "10.0.0.3/32")
	psk.PresharedKey = sharedKey
	psk.AllowedIPs = append(psk.AllowedIPs, netip.MustParsePrefix("fd42::3/128"))
	attr, err := peersAttribute([]change{{key: aliceKey, remove: true}, setting(psk), setting(peer("carol", carolKey, "10.0.0.4/32"))})
	if err != nil {
		t.Fatal(err)
	}
	v6 := netip.MustParseAddr("fd42::3").As16()
	want := tlv(8|nested,
		tlv(0|nested, tlv(1, rawKey(t, aliceKey)), tlv(3, n32(1))),
		tlv(0|nested, tlv(1, rawKey(t, bobKey)), tlv(3, n32(2)), tlv(2, rawKey(t, sharedKey)), tlv(9|nested,
			tlv(0|nested, tlv(1, n16(2)), tlv(2, []byte{10, 0, 0, 3}), tlv(3, []byte{32})),
			tlv(0|nested, tlv(1, n16(10)), tlv(2, v6[:]), tlv(3, []byte{128})))),
		// Without the zeros a peer that lost its preshared key would keep the old one.
		tlv(0|nested, tlv(1, rawKey(t, carolKey)), tlv(3, n32(2)), tlv(2, make([]byte, 32)), tlv(9|nested,
			tlv(0|nested, tlv(1, n16(2)), tlv(2, []byte{10, 0, 0, 4}), tlv(3, []byte{32})))),
	)
	if got := attr.Serialize(); !bytes.Equal(got, want) {
		t.Fatalf("encoded\n%x\nwant\n%x", got, want)
	}
	for _, bad := range []change{{key: "not a key"}, {key: aliceKey[:9] + "\n" + aliceKey[9:]}, {key: bobKey, presharedKey: sharedKey[:9] + "\n" + sharedKey[9:]}} {
		if _, err := peersAttribute([]change{bad}); err == nil {
			t.Fatalf("the key %q / %q was sent to the kernel", bad.key, bad.presharedKey)
		}
	}
}

func TestKernelDumpReadsLikeTheToolsOne(t *testing.T) {
	v6 := netip.MustParseAddr("2001:db8::9").As16()
	port := []byte{0xc7, 0x38} // 51000
	msg := bytes.Join([][]byte{
		{0, 1, 0, 0},
		tlv(1, n32(7)), tlv(2, []byte("mfwg3\x00")), tlv(6, n16(51820)),
		tlv(8|nested,
			tlv(0|nested, tlv(1, rawKey(t, aliceKey)), tlv(2, make([]byte, 32)), tlv(4, n16(2), port, []byte{203, 0, 113, 9}, make([]byte, 8)),
				tlv(5, n16(25)), tlv(6, n64(1_800_000_000), n64(5)), tlv(7, n64(1000)), tlv(8, n64(5000)), tlv(9|nested)),
			tlv(0|nested, tlv(1, rawKey(t, bobKey)), tlv(4, n16(10), port, n32(0), v6[:], n32(0)),
				tlv(6, n64(0), n64(0)), tlv(7, n64(0)), tlv(8, n64(1<<40))),
			tlv(0|nested, tlv(1, rawKey(t, serverKey)), tlv(6, n64(0), n64(0)), tlv(7, n64(0)), tlv(8, n64(0))),
			// The rest of a peer whose addresses did not fit: counting it again as zero would bill it twice.
			tlv(0|nested, tlv(1, rawKey(t, carolKey)), tlv(9|nested)),
		),
	}, nil)
	got, err := peerRows(msg)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		aliceKey + "\t(none)\t203.0.113.9:51000\t(none)\t1800000000\t1000\t5000\toff",
		bobKey + "\t(none)\t[2001:db8::9]:51000\t(none)\t0\t0\t1099511627776\toff",
		serverKey + "\t(none)\t(none)\t(none)\t0\t0\t0\toff",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rows\n%q\nwant\n%q", got, want)
	}

	// The first and the last peer are the ones a trimmed or misread text loses.
	m, sys, _ := testManager()
	if err := m.Ensure(testInstance(peer("alice", aliceKey, "10.0.0.2/32"), peer("bob", bobKey, "10.0.0.3/32"))); err != nil {
		t.Fatal(err)
	}
	sys.dumps["mfwg3"] = dumpText(got[:2])
	traffic, _ := m.CollectTraffic()
	slices.SortFunc(traffic, func(a, b Traffic) int { return strings.Compare(a.Email, b.Email) })
	billed := []Traffic{{Tag: "inbound-51820", Email: "alice", Up: 1000, Down: 5000}, {Tag: "inbound-51820", Email: "bob", Down: 1 << 40}}
	if !slices.Equal(traffic, billed) {
		t.Fatalf("billed %+v, want %+v", traffic, billed)
	}
}

// TestRealInterfaceTakesAThousandPeers drives a real interface through the kernel's own
// interface where there is one, and checks what it did with the standard tools.
func TestRealInterfaceTakesAThousandPeers(t *testing.T) {
	if os.Getenv("XUI_WIREGUARD_E2E") == "" {
		t.Skip("set XUI_WIREGUARD_E2E=1 and run as root to drive a real WireGuard interface")
	}
	if os.Geteuid() != 0 {
		t.Fatal("XUI_WIREGUARD_E2E is set but the test is not running as root")
	}
	const count = 1000
	private, _ := keypair(t)
	inst := Instance{
		Id: e2eInboundID + 1, Tag: "inbound-e2e-many", Interface: "mfwge2em", ListenPort: 51899, PrivateKey: private,
		Addresses: []netip.Prefix{netip.MustParsePrefix("10.96.0.1/16")}, MTU: 1280,
	}
	_, statErr := os.Stat("/proc/net/if_inet6")
	hasIPv6 := statErr == nil
	want6 := 0
	if hasIPv6 {
		inst.Addresses = append(inst.Addresses, netip.MustParsePrefix("fd96::1/64"))
		want6 = count
	}
	v4, v6 := netip.MustParseAddr("10.96.0.2"), netip.MustParseAddr("fd96::2")
	for i := range count {
		// Any 32 bytes are a public key to the interface.
		key := make([]byte, 32)
		binary.BigEndian.PutUint32(key, uint32(i+1))
		p := Peer{Name: "peer", PublicKey: base64.StdEncoding.EncodeToString(key), AllowedIPs: []netip.Prefix{netip.PrefixFrom(v4, 32)}}
		if hasIPv6 {
			p.AllowedIPs = append(p.AllowedIPs, netip.PrefixFrom(v6, 128))
		}
		if i%2 == 0 {
			p.PresharedKey = sharedKey
		}
		inst.Peers = append(inst.Peers, p)
		v4, v6 = v4.Next(), v6.Next()
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mgr := newManager(configDir, osSystem{})
	t.Cleanup(mgr.StopAll)
	timed := func(what string, want Instance) {
		t.Helper()
		began := time.Now()
		if err := mgr.Ensure(want); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		t.Logf("%s: %s", what, time.Since(began).Round(time.Millisecond))
	}
	onInterface := func() (peers, routes4, routes6 int) {
		t.Helper()
		routes := func(family string) int {
			if family == "-6" && !hasIPv6 {
				return 0
			}
			return strings.Count(sh(t, "ip", family, "route", "show", "dev", inst.Interface, "proto", "boot")+"\n", "\n")
		}
		return strings.Count(sh(t, "wg", "show", inst.Interface, "peers")+"\n", "\n"), routes("-4"), routes("-6")
	}

	empty := inst
	empty.Peers = nil
	timed("up without peers", empty)
	timed("a thousand peers added", inst)
	if p, r4, r6 := onInterface(); p != count || r4 != count || r6 != want6 {
		t.Fatalf("%d peers, %d IPv4 and %d IPv6 routes on the interface, want %d, %d and %d", p, r4, r6, count, count, want6)
	}
	out, err := kernelDump(inst.Interface)
	if _, statErr := os.Stat("/sys/module/wireguard"); statErr == nil {
		if err != nil {
			t.Fatalf("the kernel runs this interface and did not answer for it: %v", err)
		}
		if got := strings.Count(out, "\n"); got != count {
			t.Fatalf("the kernel's dump has %d peers, want %d", got, count)
		}
	} else {
		t.Logf("no kernel module here, the tools did it: %v", err)
	}

	// A change in place: another address for the first peer, no preshared key any more for the third.
	changed := inst
	changed.Peers = slices.Clone(inst.Peers)
	changed.Peers[0].AllowedIPs = []netip.Prefix{netip.MustParsePrefix("10.96.200.1/32")}
	changed.Peers[2].PresharedKey = ""
	changed.Peers = changed.Peers[:count-10]
	timed("two peers changed and ten removed", changed)
	if hasIPv6 {
		// The ten that went and the first peer's, which is given only an IPv4 address now.
		want6 -= 11
	}
	if p, r4, r6 := onInterface(); p != count-10 || r4 != count-10 || r6 != want6 {
		t.Fatalf("%d peers, %d IPv4 and %d IPv6 routes, want %d, %d and %d", p, r4, r6, count-10, count-10, want6)
	}
	rows := strings.Split(sh(t, "wg", "show", inst.Interface, "dump"), "\n")
	fields := map[string][]string{}
	for _, row := range rows[1:] {
		f := strings.Split(row, "\t")
		fields[f[0]] = f
	}
	if got := fields[inst.Peers[0].PublicKey][3]; got != "10.96.200.1/32" {
		t.Fatalf("the first peer's addresses are %q", got)
	}
	if got := fields[inst.Peers[2].PublicKey][1]; got != "(none)" {
		t.Fatal("the third peer kept the preshared key it no longer has")
	}
	if got := fields[inst.Peers[4].PublicKey][1]; got != sharedKey {
		t.Fatal("the fifth peer has not the preshared key it was given")
	}
	timed("every peer removed", empty)
	if got := sh(t, "wg", "show", inst.Interface, "peers"); got != "" {
		t.Fatalf("peers left on the interface:\n%s", got)
	}
}
