package wgquick

import (
	"encoding/base64"
	"fmt"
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
	atThird  = "198.51.100.7:6262"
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

// shutOut lists the addresses the packet filter was told to drop, and let in those it was told to forget.
func (h *keyHouse) filtered() (shut, let []string) {
	h.t.Helper()
	for _, c := range h.sys.commands {
		if c.argv != "nft -f -" {
			continue
		}
		var added, removed []string
		for line := range strings.Lines(c.stdin) {
			f := strings.Fields(line)
			if len(f) < 12 || f[1] != "element" {
				continue
			}
			address := f[6] + ":" + f[8]
			if f[0] == "add" {
				added = append(added, address)
			} else {
				removed = append(removed, address)
			}
		}
		if len(added) > len(removed) {
			shut = append(shut, removed...)
		} else {
			let = append(let, removed...)
		}
	}
	h.sys.commands = nil
	return shut, let
}

func (h *keyHouse) reasons() []string {
	var out []string
	for _, r := range h.m.seats.Refusals("alice") {
		out = append(out, r.Reason+" "+r.Remote)
	}
	return out
}

func TestSecondDeviceOnAKeyIsShutOutOnceTheFirstIsHeardAgain(t *testing.T) {
	h := newKeyHouse(t)
	h.knockFrom(atOther)
	h.heardFrom(atOther)
	if shut, _ := h.filtered(); len(shut) != 0 {
		t.Fatalf("shut out %v although it may be the first device, started again", shut)
	}
	h.heardFrom(atHome)
	commands := h.sys.commands
	if !slices.ContainsFunc(commands, func(c command) bool { return c.argv == "wg set mfwg3 peer "+h.key+" endpoint "+atHome }) {
		t.Fatalf("commands %v: the holder's replies were not turned back to it", commands)
	}
	if shut, _ := h.filtered(); !slices.Equal(shut, []string{atOther}) {
		t.Fatalf("shut out %v, want the second device", shut)
	}
	if got, want := h.reasons(), []string{"sharedKey 198.51.100.7"}; !slices.Equal(got, want) {
		t.Fatalf("refusals = %v, want %v", got, want)
	}

	// From then on a new address of the key waits for the holder: at once while it is heard,
	h.heardFrom(atHome)
	h.knockFrom(atThird)
	if shut, _ := h.filtered(); !slices.Equal(shut, []string{atThird}) {
		t.Fatalf("shut out %v, want the second device's new address", shut)
	}
	// and let in once it is gone.
	var let []string
	for range 25 {
		h.pass(2 * time.Second)
		h.knockFrom(atThird)
		_, now := h.filtered()
		let = append(let, now...)
	}
	slices.Sort(let)
	if !slices.Equal(let, []string{atOther, atThird}) {
		t.Fatalf("let in %v after the holder fell silent, want both addresses", let)
	}
	h.heardFrom(atThird)
	if held := h.m.seats.Seats("alice"); len(held) != 1 {
		t.Fatalf("seats = %+v, want the second device in the first one's place", held)
	}
}

func TestDeviceThatStartsAgainIsNotAStranger(t *testing.T) {
	h := newKeyHouse(t)
	// Its app opens a socket of its own every time the tunnel is switched on.
	for i, address := range []string{atOther, atThird, atHome} {
		h.knockFrom(address)
		for range 35 {
			h.heardFrom(address)
		}
		if shut, _ := h.filtered(); len(shut) != 0 || len(h.reasons()) != 0 {
			t.Fatalf("start %d: shut out %v, refusals %v", i+1, shut, h.reasons())
		}
	}
}

func TestDeviceThatChangesNetworksIsNotAStranger(t *testing.T) {
	h := newKeyHouse(t)
	// The session moves along; handshakes then come from wherever the device is at the time.
	for range 3 {
		for _, address := range []string{atOther, atHome} {
			h.heardFrom(address)
			h.heardFrom(address)
			h.heardFrom(address)
			h.knockFrom(address)
		}
	}
	if shut, _ := h.filtered(); len(shut) != 0 || len(h.reasons()) != 0 {
		t.Fatalf("shut out %v, refusals %v", shut, h.reasons())
	}
}

func TestPeerWithoutALimitIsLeftToShareItsKey(t *testing.T) {
	h := newKeyHouse(t)
	inst := h.m.ifaces[3].inst
	inst.Peers = []Peer{peer("alice", h.key, aliceIPs)}
	if err := h.m.Ensure(inst); err != nil {
		t.Fatal(err)
	}
	h.knockFrom(atOther)
	h.heardFrom(atOther)
	h.heardFrom(atHome)
	h.knockFrom(atHome)
	if shut, _ := h.filtered(); len(shut) != 0 {
		t.Fatalf("shut out %v of an account without a user limit", shut)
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
	h.clock.at = h.clock.at.Add(time.Second)
	for range knocksPerSecond {
		h.m.knocked(knock{port: 51820})
	}
	h.knockFrom(atOther)
	guests := func() int { return len(h.m.ifaces[3].devices[h.key].guests) }
	if guests() != 0 {
		t.Fatal("a handshake past the second's share was opened")
	}
	h.clock.at = h.clock.at.Add(time.Second)
	for i := range knocksPerSecond {
		h.knockFrom(fmt.Sprintf("198.51.100.7:%d", 10000+i))
	}
	if n := guests(); n != guestsKept {
		t.Fatalf("%d addresses remembered for one key, want %d", n, guestsKept)
	}
}
