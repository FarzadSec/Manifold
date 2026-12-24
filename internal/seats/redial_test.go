package seats

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// app is a client whose app gives a login up after a while and dials again. As a server sees it, a
// login of an app that is gone looks like any other, and is reported as connected once granted.
type app struct {
	giveUp, handshake time.Duration
	device, remote    string
}

// redial has the app dial until a login is granted that it still waits for, and returns when.
func (a app) redial(l *Ledger, c *clock, limit int, within time.Duration) (time.Duration, bool) {
	start, dialled, n := c.now(), c.now(), 0
	served, in := time.Duration(0), false
	arrived := false
	for c.now().Sub(start) < within && !in {
		if !arrived && c.now().Sub(dialled) >= a.handshake {
			arrived = true
			n++
			id, at := fmt.Sprintf("openvpn/1#2/%d", n), dialled
			h := Hold{ID: id, Account: "alice", Protocol: "openvpn", Speaks: true, Device: a.device, Remote: a.remote}
			l.Request(h, limit, 90*time.Second, 30*time.Second, func(granted bool) {
				if !granted {
					return
				}
				l.Confirm(id, "10.8.0.9")
				if c.now().Sub(at) < a.giveUp {
					served, in = c.now().Sub(start), true
				}
			})
		}
		if in {
			break
		}
		c.add(500 * time.Millisecond)
		l.Judge()
		if c.now().Sub(dialled) >= a.giveUp {
			dialled, arrived = c.now(), false
		}
	}
	return served, in
}

// The connection of a single-user account died. Its app gives a login up before the panel is sure
// of that, and the seat went to the login nobody waited for any more, again and again: a client
// that dials every ten seconds did not get in at all.
func TestAppThatRedialsGetsInOnceItsOldConnectionIsDead(t *testing.T) {
	for _, giveUp := range []time.Duration{5, 7, 8, 10, 11, 12, 15, 20, 22, 25, 60} {
		for _, handshake := range []time.Duration{0, 500 * time.Millisecond, 1500 * time.Millisecond} {
			for name, phone := range map[string]app{
				"unnamed": {remote: "203.0.113.5"},
				"named":   {device: "phone", remote: "203.0.113.5"},
			} {
				t.Run(fmt.Sprintf("%s, every %d s, %s to log in", name, giveUp, handshake), func(t *testing.T) {
					l, c := newTestLedger()
					l.Take(Hold{ID: "openvpn/1#1/1", Account: "alice", Protocol: "openvpn", Speaks: true, Remote: "198.51.100.1"}, 1, 0)
					l.Confirm("openvpn/1#1/1", "10.8.0.6")
					phone.giveUp, phone.handshake = giveUp*time.Second, handshake
					if after, in := phone.redial(l, c, 1, 5*time.Minute); !in || after > 32*time.Second {
						t.Fatalf("in: %v, after %s", in, after)
					}
					if got := l.Refusals("alice"); len(got) != 0 {
						t.Fatalf("refusals = %+v: nobody but the phone itself was there", got)
					}
				})
			}
		}
	}
}

// Everybody behind a relay has its address. Whoever logs in from there may take over a login that
// waits, not the place of somebody who is connected.
func TestSecondPersonBehindTheSameAddressIsRefused(t *testing.T) {
	for _, connected := range []time.Duration{time.Second, 10 * time.Second, time.Minute} {
		l, c := newTestLedger()
		k := &kicks{}
		first := speaking("openvpn/1#1/1", "alice", "openvpn", k)
		first.Remote = "192.0.2.10"
		l.Take(first, 1, 90*time.Second)
		l.Confirm(first.ID, "10.8.0.6")
		// Idle, the first is heard every ten seconds.
		for left := connected; left > 0; left -= 10 * time.Second {
			last := c.now()
			run(l, c, min(left, 10*time.Second), nil)
			l.Heard(first.ID, last)
		}
		second := app{giveUp: 10 * time.Second, handshake: time.Second, remote: "192.0.2.10"}
		alive := c.now()
		l.ask = func(string) bool { return c.now().Sub(alive) > 2*time.Second }
		if after, in := second.redial(l, c, 1, 2*time.Minute); in {
			t.Errorf("the first was connected for %s, and a second person got in after %s", connected, after)
		}
		if held := ids(l.Seats("alice")); !slices.Equal(held, []string{first.ID}) || len(k.cut()) != 0 {
			t.Errorf("seats %v, cut %v after %s", held, k.cut(), connected)
		}
	}
}

// Two people share a plan behind one relay, and both lost their connections with it.
func TestTwoPeopleBehindOneAddressBothGetBackIn(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	for _, id := range []string{"openvpn/1#1/1", "openvpn/1#1/2"} {
		h := speaking(id, "alice", "openvpn", k)
		h.Remote = "192.0.2.10"
		l.Take(h, 2, 0)
	}
	var verdicts []*string
	for _, id := range []string{"openvpn/1#1/3", "openvpn/1#1/4"} {
		h := speaking(id, "alice", "openvpn", k)
		h.Remote = "192.0.2.10"
		verdicts = append(verdicts, login(l, h, 2, 30*time.Second))
		run(l, c, time.Second, nil)
	}
	run(l, c, 28*time.Second, nil)
	if *verdicts[0] != "granted" || *verdicts[1] != "granted" {
		t.Fatalf("verdicts %q and %q, want both in", *verdicts[0], *verdicts[1])
	}
}

func TestLoginWhoseClientHungUpTakesNoSeat(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	l.Take(speaking("openvpn/1#1/1", "alice", "openvpn", k), 1, 0)
	gone := login(l, speaking("openvpn/1#1/2", "alice", "openvpn", k), 1, 30*time.Second)
	stays := login(l, speaking("openvpn/1#1/3", "alice", "openvpn", k), 1, 30*time.Second)
	l.Withdraw("openvpn/1#1/2")
	if *gone != "refused" {
		t.Fatalf("verdict %q: its server still waits for one", *gone)
	}
	run(l, c, 28*time.Second, nil)
	if *stays != "granted" {
		t.Fatalf("verdict %q for the login that stayed", *stays)
	}
	if got := l.Refusals("alice"); len(got) != 0 {
		t.Fatalf("refusals = %+v for a client that hung up", got)
	}
}
