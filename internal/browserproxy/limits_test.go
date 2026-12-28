package browserproxy

import (
	"net/http"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// otherEngine holds a seat of account as an OpenVPN connection would, beside the browsers.
func (r *rig) otherEngine(t *testing.T, account string, limit int) string {
	t.Helper()
	id := "openvpn/1#1/1"
	if !r.m.seats.Take(seats.Hold{ID: id, Account: account, Protocol: "openvpn", Inbound: 1, Remote: "198.51.100.1"}, limit, 0) {
		t.Fatal("the OpenVPN connection got no seat")
	}
	return id
}

// anew is b's browser on a new connection, as it opens one after the proxy closed its last.
func (r *rig) anew(t *testing.T, b *browser) *browser {
	t.Helper()
	next := r.browser(t, b.name, "")
	next.auth, next.login = b.auth, b.auth
	return next
}

func TestTheUserLimitCountsTheSeatsOfOtherProtocols(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret", MaxSessions: 2})
	openvpn := r.otherEngine(t, "dana", 2)
	r.seated(t, "dana", "secret", "laptop")
	phone := r.signedIn(t, "dana", "secret", "phone")
	if status, got := phone.take(t); status != http.StatusForbidden || got.Error != seats.ReasonUserLimit {
		t.Fatalf("a third device beside OpenVPN and a browser got %d %+v", status, got)
	}
	if r.m.seats.Take(seats.Hold{ID: "openvpn/1#1/2", Account: "dana", Protocol: "openvpn", Inbound: 1}, 2, 0) {
		t.Fatal("OpenVPN got a seat the browser holds")
	}
	r.m.seats.Release(openvpn)
	if status, got := phone.take(t); status != http.StatusOK {
		t.Fatalf("the seat OpenVPN left: %d %+v", status, got)
	}
}

func TestLoweringTheUserLimitCutsTheNewestBrowser(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret", MaxSessions: 2})
	site := echo(t)
	laptop := r.seated(t, "dana", "secret", "laptop")
	older := laptop.connect(t, site)
	phone := r.seated(t, "dana", "secret", "phone")
	newer := phone.connect(t, site)
	if !carries(older) || !carries(newer) {
		t.Fatal("two browsers of a two-user account")
	}
	r.inst.Users = []User{{Name: "dana", Password: "secret", MaxSessions: 1}}
	if err := r.m.Ensure(r.inst); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, newer)
	if !carries(older) {
		t.Fatal("the older browser was cut")
	}
	phone = r.anew(t, phone)
	if s := phone.connect(t, site); s.status != http.StatusForbidden {
		t.Fatalf("the cut browser's traffic: %d", s.status)
	}
	if status, body := phone.ask(t, http.MethodPost, SelfPath); status != http.StatusForbidden || body != `{"ok":false,"error":"userLimit"}` {
		t.Fatalf("the cut browser is told %d %s", status, body)
	}
}

func TestTheAccountLoginTakesASeatForEachAddress(t *testing.T) {
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret", MaxSessions: 1})
	site := echo(t)
	proxy := r.browser(t, "dana", "secret")
	home := r.at(t, p, "203.0.113.7", proxy).connect(t, site)
	if home.status != http.StatusOK || !carries(home) {
		t.Fatalf("the first address: %d", home.status)
	}
	if s := r.at(t, p, "198.51.100.9", proxy).connect(t, site); s.status != http.StatusForbidden {
		t.Fatalf("a second address of a one-user account: %d", s.status)
	}
	if !carries(home) {
		t.Fatal("the first address was cut")
	}
}

func TestASwitchedOffAccountIsCutAndToldWhy(t *testing.T) {
	reason := seats.ReasonExpired
	SetUnserved(func(name string) (string, string) {
		if name == "dana" {
			return "secret", reason
		}
		return "", ""
	})
	t.Cleanup(func() { unserved.Store(nil) })
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	b := r.seated(t, "dana", "secret", "laptop")
	tunnel := b.connect(t, site)
	r.inst.Users = []User{}
	if err := r.m.Ensure(r.inst); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, tunnel)
	b = r.anew(t, b)
	if s := b.connect(t, site); s.status != http.StatusForbidden {
		t.Fatalf("its traffic: %d", s.status)
	}
	if status, body := b.ask(t, http.MethodPost, SelfPath); status != http.StatusForbidden || body != `{"ok":false,"error":"expired"}` {
		t.Fatalf("its browser is told %d %s", status, body)
	}
	// Renewed: the browser goes on with what it has.
	reason = ""
	r.inst.Users = []User{{Name: "dana", Password: "secret"}}
	if err := r.m.Ensure(r.inst); err != nil {
		t.Fatal(err)
	}
	if status, body := b.ask(t, http.MethodPost, SelfPath); status != http.StatusOK {
		t.Fatalf("renewed, it is told %d %s", status, body)
	}
	if s := b.connect(t, site); s.status != http.StatusOK || !carries(s) {
		t.Fatalf("renewed, its traffic: %d", s.status)
	}
}

func TestAClosedBrowserGivesItsSeatToTheNext(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret", MaxSessions: 1})
	laptop := r.seated(t, "dana", "secret", "laptop")
	laptop.connect(t, echo(t))
	phone := r.signedIn(t, "dana", "secret", "phone")
	if status, _ := phone.take(t); status != http.StatusForbidden {
		t.Fatalf("a second device while the first is open: %d", status)
	}
	s := r.m.servers[r.inst.Id].server
	laptop.close()
	eventually(t, "the connection is let go of", func() bool { _, online := s.drain(); return len(online) == 0 })
	now := time.Now()
	s.sweep(now)
	s.sweep(now.Add(quietFor - sweepEvery))
	if status, _ := phone.take(t); status != http.StatusForbidden {
		t.Fatalf("before the documented time: %d", status)
	}
	s.sweep(now.Add(quietFor))
	if status, got := phone.take(t); status != http.StatusOK {
		t.Fatalf("after it: %d %+v", status, got)
	}
}
