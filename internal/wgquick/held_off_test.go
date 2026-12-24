package wgquick

import (
	"encoding/base64"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// keyHouse is an interface with alice's single-user peer on it, and the handshake her key opens.
type keyHouse struct {
	t     *testing.T
	m     *Manager
	sys   *fakeSystem
	clock *seatClock
	key   string
	first knock
	rx    int64
	at    string
}

const (
	atHome   = "203.0.113.5:4242"
	atOther  = "198.51.100.7:5151"
	aliceIPs = "10.0.0.2/32"
)

func newKeyHouse(t *testing.T) *keyHouse {
	t.Helper()
	m, sys, clock := seatManager(t)
	m.listen = func(func(knock)) error { return nil }
	m.ask = func(string) bool { return false }
	private, public := newKeypair(t)
	raw, _ := base64.StdEncoding.DecodeString(public)
	packet, key := realInitiation(t, raw)
	h := &keyHouse{t: t, m: m, sys: sys, clock: clock, key: key}
	h.first.port = 51820
	copy(h.first.packet[:], packet)
	inst := testInstance(limited(peer("alice", key, aliceIPs), 1))
	inst.PrivateKey = base64.StdEncoding.EncodeToString(private)
	if err := m.Ensure(inst); err != nil {
		t.Fatal(err)
	}
	h.knockFrom(atHome)
	h.heardFrom(atHome)
	if held := m.seats.Seats("alice"); len(held) != 1 {
		t.Fatalf("seats = %+v, want the peer that connected", held)
	}
	sys.taken()
	return h
}

func (h *keyHouse) knockFrom(address string) {
	k := h.first
	k.from = netip.MustParseAddrPort(address)
	h.m.knocked(k)
}

// heardFrom is a reading two seconds on, with something new from address.
func (h *keyHouse) heardFrom(address string) {
	h.rx += 100
	h.at = address
	h.pass(2 * time.Second)
}

func (h *keyHouse) pass(d time.Duration) {
	h.clock.at = h.clock.at.Add(d)
	dump := dumpOf(peerState{key: h.key, handshake: h.clock.at.Add(-time.Second), rx: h.rx})
	h.sys.dumps["mfwg3"] = strings.ReplaceAll(dump, atHome, h.at)
	h.m.WatchSeats()
	h.m.seats.Judge()
}

func (h *keyHouse) reasons() []string {
	var out []string
	for _, r := range h.m.seats.Refusals("alice") {
		out = append(out, r.Reason+" "+r.Remote)
	}
	return out
}

// The owner's rule: a key in use on two devices is theirs to share, as WireGuard has it.
func TestSecondDeviceOnAKeyIsNotTurnedAway(t *testing.T) {
	h := newKeyHouse(t)
	for range 40 {
		for _, address := range []string{atOther, atHome} {
			h.knockFrom(address)
			h.heardFrom(address)
		}
	}
	for _, c := range h.sys.commands {
		if c.argv == "nft -f -" || strings.HasPrefix(c.argv, "wg set") {
			t.Fatalf("%q %s: the panel stepped in between two devices on one key", c.argv, c.stdin)
		}
	}
	if got := h.reasons(); len(got) != 0 {
		t.Fatalf("refusals = %v, want none", got)
	}
	if held := h.m.seats.Seats("alice"); len(held) != 1 {
		t.Fatalf("seats = %+v, want the key to hold one", held)
	}
}

func TestKnockOfAHeldOffPeerQuestionsTheHolder(t *testing.T) {
	h := newKeyHouse(t)
	h.pass(2 * time.Minute)
	openvpn := seats.Hold{ID: "openvpn/1#1/7", Account: "alice", Protocol: "openvpn", Speaks: true}
	h.m.seats.Take(openvpn, 1, 0)
	h.pass(2 * time.Second)
	if got := h.sys.taken(); !has(got, removed("mfwg3", h.key)) {
		t.Fatalf("commands %q: want the peer held off while OpenVPN has the seat", got)
	}

	h.knockFrom(atOther)
	h.pass(2 * time.Second)
	last := h.clock.at
	h.pass(2 * time.Second)
	h.m.seats.Heard(openvpn.ID, last)
	h.m.seats.Judge()
	if got, want := h.reasons(), []string{"userLimit 198.51.100.7"}; !slices.Equal(got, want) {
		t.Fatalf("refusals = %v, want %v", got, want)
	}

	// OpenVPN's device drops off without a goodbye: the peer is back long before that server notices.
	h.sys.taken()
	for waited := time.Duration(0); ; waited += 2 * time.Second {
		h.knockFrom(atOther)
		h.pass(2 * time.Second)
		if has(h.sys.taken(), added("mfwg3", h.key, aliceIPs)) {
			break
		}
		if waited > 30*time.Second {
			t.Fatal("the peer is still held off by a dead OpenVPN session")
		}
	}
}

func TestDeviceAnAdminDisconnectedStaysOffForAMinute(t *testing.T) {
	h := newKeyHouse(t)
	if !h.m.seats.End(h.m.seats.Seats("alice")[0].ID) {
		t.Fatal("the seat could not be ended")
	}
	h.heardFrom(atHome)
	if got := h.sys.taken(); !has(got, removed("mfwg3", h.key)) {
		t.Fatalf("commands %q: want the peer off its interface", got)
	}
	if !h.m.seats.Take(seats.Hold{ID: "openvpn/1#1/7", Account: "alice"}, 1, 0) {
		t.Fatal("another device could not take the seat")
	}
	h.m.seats.Release("openvpn/1#1/7")
	h.pass(endedFor - 4*time.Second)
	if got := h.sys.taken(); has(got, added("mfwg3", h.key, aliceIPs)) {
		t.Fatal("the peer was back within the minute")
	}
	h.pass(6 * time.Second)
	if got := h.sys.taken(); !has(got, added("mfwg3", h.key, aliceIPs)) {
		t.Fatalf("commands %q: want the peer back after a minute", got)
	}
}

func TestFloodOfHandshakesIsNotOpenedOneByOne(t *testing.T) {
	h := newKeyHouse(t)
	h.pass(2 * time.Minute)
	h.m.seats.Take(seats.Hold{ID: "openvpn/1#1/7", Account: "alice", Protocol: "openvpn", Speaks: true}, 1, 0)
	h.pass(2 * time.Second)
	heard := func() []string {
		h.clock.at = h.clock.at.Add(time.Second)
		h.m.seats.Heard("openvpn/1#1/7", h.clock.at)
		h.m.seats.Judge()
		return h.reasons()
	}
	h.clock.at = h.clock.at.Add(time.Second)
	for range knocksPerSecond {
		h.m.knocked(knock{port: 51820})
	}
	h.knockFrom(atOther)
	if got := heard(); len(got) != 0 {
		t.Fatalf("refusals = %v: a handshake past the second's share was opened", got)
	}
	h.knockFrom(atOther)
	if got, want := heard(), []string{"userLimit 198.51.100.7"}; !slices.Equal(got, want) {
		t.Fatalf("refusals = %v a second later, want %v", got, want)
	}
}

// Every handshake that reaches the host passes the manager's lock. Where nobody is held off there
// is nothing to find out, and an interface of 5,000 peers was read through for each of them.
func TestHandshakeCostsNothingWhereNobodyIsHeldOff(t *testing.T) {
	h := newKeyHouse(t)
	h.clock.at = h.clock.at.Add(time.Minute)
	for range 50 {
		h.knockFrom(atOther)
	}
	if h.m.knockSecond.Equal(h.clock.at) {
		t.Fatalf("%d handshakes were opened with nobody held off", h.m.knockCount)
	}
}
