package browserproxy

import (
	"io"
	"net"
	"net/http"
	"net/netip"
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

func TestTheIPLimitHoldsTheAddressesOfAnAccountWithoutAUserLimit(t *testing.T) {
	SetInfrastructure([]netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")})
	t.Cleanup(func() { infrastructure.Store(nil) })
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret", MaxAddresses: 1})
	site := echo(t)
	laptop := r.at(t, p, "203.0.113.7", r.signedIn(t, "dana", "secret", "laptop"))
	phone := r.at(t, p, "203.0.113.7", r.signedIn(t, "dana", "secret", "phone"))
	for _, b := range []*browser{laptop, phone} {
		if status, got := b.take(t); status != http.StatusOK {
			t.Fatalf("a browser at the address in use: %d %+v", status, got)
		}
	}
	tunnel := laptop.connect(t, site)
	tablet := r.at(t, p, "198.51.100.9", r.signedIn(t, "dana", "secret", "tablet"))
	if status, got := tablet.take(t); status != http.StatusForbidden || got.Error != seats.ReasonUserLimit {
		t.Fatalf("a browser at a second address: %d %+v", status, got)
	}
	if got := r.m.seats.Refusals("dana"); len(got) != 1 || got[0].Reason != seats.ReasonIPLimit || got[0].Remote != "198.51.100.9" {
		t.Fatalf("refusals %+v", got)
	}
	if s := r.at(t, p, "198.51.100.9", r.browser(t, "dana", "secret")).connect(t, site); s.status != http.StatusForbidden {
		t.Fatalf("the account's login at a second address: %d", s.status)
	}
	moving := r.at(t, p, "198.51.100.9", laptop)
	moving.login = laptop.auth
	if status, body := moving.ask(t, http.MethodPost, SelfPath); status != http.StatusForbidden || body != `{"ok":false,"error":"userLimit"}` {
		t.Fatalf("a browser that moves to a second address: %d %s", status, body)
	}
	if !carries(tunnel) {
		t.Fatal("a refused move cut the browser where it was")
	}
	if status, _ := r.at(t, p, "192.0.2.10", r.signedIn(t, "dana", "secret", "relayed")).take(t); status != http.StatusOK {
		t.Fatalf("a browser behind a relay of the panel, where nobody is told apart: %d", status)
	}
	if status, _ := phone.ask(t, http.MethodDelete, SelfPath); status != http.StatusOK {
		t.Fatal(status)
	}
	if status, got := moving.take(t); status != http.StatusOK || got.Secret == "" {
		t.Fatalf("the move once the address is its own: %d %+v", status, got)
	}
}

func TestLoweringTheIPLimitCutsTheNewestAddress(t *testing.T) {
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret", MaxAddresses: 2})
	site := echo(t)
	home := r.at(t, p, "203.0.113.7", r.signedIn(t, "dana", "secret", "laptop"))
	office := r.at(t, p, "198.51.100.9", r.signedIn(t, "dana", "secret", "desktop"))
	var tunnels []*stream
	for _, b := range []*browser{home, office} {
		if status, _ := b.take(t); status != http.StatusOK {
			t.Fatal(status)
		}
		tunnels = append(tunnels, b.connect(t, site))
	}
	r.inst.Users = []User{{Name: "dana", Password: "secret", MaxAddresses: 1}}
	if err := r.m.Ensure(r.inst); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, tunnels[1])
	if !carries(tunnels[0]) {
		t.Fatal("the older address was cut")
	}
	back := r.at(t, p, "198.51.100.9", office)
	back.login = office.auth
	if status, body := back.ask(t, http.MethodPost, SelfPath); status != http.StatusForbidden || body != `{"ok":false,"error":"userLimit"}` {
		t.Fatalf("the cut browser is told %d %s", status, body)
	}
}

func TestTheIPLimitLeavesOutTheAddressesTheOperatorAllows(t *testing.T) {
	SetIPLimitAllowlist([]netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")})
	t.Cleanup(func() { uncounted.Store(nil) })
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret", MaxAddresses: 1})
	for i, place := range []string{"203.0.113.7", "198.51.100.9", "198.51.100.10"} {
		b := r.at(t, p, place, r.signedIn(t, "dana", "secret", place))
		if status, got := b.take(t); status != http.StatusOK {
			t.Fatalf("browser %d, at %s: %d %+v", i, place, status, got)
		}
	}
}

func TestOfTwoBrowsersAtOnceTheLaterIsOneAddressTooMany(t *testing.T) {
	r := newRig(t)
	s := r.m.servers[r.inst.Id].server
	for _, h := range []seats.Hold{
		{ID: "browser/7#1/1", Account: "dana", Protocol: Protocol, Inbound: 7, Device: "a", Remote: "203.0.113.7", Speaks: true},
		{ID: "browser/7#1/2", Account: "dana", Protocol: Protocol, Inbound: 7, Device: "b", Remote: "198.51.100.9", Speaks: true},
	} {
		if !r.m.seats.Take(h, 0, 0) {
			t.Fatal("no seat")
		}
	}
	user := User{Name: "dana", MaxAddresses: 1}
	if s.crowded(user, "browser/7#1/1", "a", "203.0.113.7", true) || !s.crowded(user, "browser/7#1/2", "b", "198.51.100.9", true) {
		t.Fatal("the earlier browser lost, or the later won")
	}
}

// The speed limit holds on each server: an account's browsers share one budget over all its inbounds.
func TestTheSpeedLimitIsOneBudgetOnAServer(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret", Mbps: 8})
	second := *r
	second.inst.Id, second.inst.Tag, second.inst.Port = 8, "in-8", freePort(t)
	second.addr = net.JoinHostPort("127.0.0.1", itoa(second.inst.Port))
	if err := r.m.Ensure(second.inst); err != nil {
		t.Fatal(err)
	}
	site := echo(t)
	payload := make([]byte, 750_000)
	done := make(chan error, 2)
	start := time.Now()
	for _, place := range []*rig{r, &second} {
		s := place.browser(t, "dana", "secret").connect(t, site)
		go func() {
			go func() {
				_, _ = s.Write(payload)
				_ = s.Close()
			}()
			n, err := io.Copy(io.Discard, s)
			if err == nil && n != int64(len(payload)) {
				err = io.ErrUnexpectedEOF
			}
			done <- err
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	// A megabyte a second in all, less the burst of a tenth of one: two budgets took half of it.
	if took := time.Since(start); took < 1200*time.Millisecond {
		t.Fatalf("1.5 MB each way at 8 Mbps took %v", took)
	}
}
