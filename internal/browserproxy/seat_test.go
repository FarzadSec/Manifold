package browserproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// from makes the connections a test opens come from addresses of its own, by their local port.
type places struct {
	mu sync.Mutex
	at map[uint16]netip.Addr
}

func newPlaces(t *testing.T) *places {
	t.Helper()
	p := &places{at: map[uint16]netip.Addr{}}
	real := remoteAddress
	remoteAddress = func(conn net.Conn) netip.Addr {
		p.mu.Lock()
		defer p.mu.Unlock()
		if addr, ok := p.at[uint16(conn.RemoteAddr().(*net.TCPAddr).Port)]; ok {
			return addr
		}
		return real(conn)
	}
	t.Cleanup(func() { remoteAddress = real })
	return p
}

func (p *places) dial(address string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, target string) (net.Conn, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
		if err == nil {
			p.at[uint16(conn.LocalAddr().(*net.TCPAddr).Port)] = netip.MustParseAddr(address)
		}
		return conn, err
	}
}

// at is another connection of b's browser, from another address, with the same secret.
func (r *rig) at(t *testing.T, p *places, address string, b *browser) *browser {
	t.Helper()
	only := new(http.Protocols)
	only.SetHTTP2(true)
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, Protocols: only, DialContext: p.dial(address)}
	conn, err := transport.NewClientConn(t.Context(), "https", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &browser{conn: conn, name: b.name, auth: b.auth, login: b.login}
}

// carries reports whether a tunnel still passes what it is given.
func carries(s *stream) bool {
	done := make(chan bool, 1)
	go func() {
		_, _ = io.WriteString(s, "hi")
		_, err := io.ReadFull(s, make([]byte, 2))
		done <- err == nil
	}()
	select {
	case ok := <-done:
		return ok
	case <-time.After(2 * time.Second):
		return false
	}
}

func TestTheLastBrowserToTakeTheSeatHasIt(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	first := r.seated(t, "dana", "secret", "laptop")
	tunnel := first.connect(t, site)
	if !carries(tunnel) {
		t.Fatal("no tunnel to begin with")
	}
	// The same device login, copied to another computer.
	second := r.seated(t, "dana", "secret", "laptop")
	waitClosed(t, tunnel)
	if s := second.connect(t, site); s.status != http.StatusOK || !carries(s) {
		t.Fatalf("the newer browser got %d", s.status)
	}
	if held := r.m.seats.Seats("dana"); len(held) != 1 {
		t.Fatalf("seats %+v", held)
	}
	again := r.browser(t, first.name, "")
	again.auth, again.login = first.auth, first.auth
	if s := again.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("the older browser's secret still passes: %d", s.status)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		if status, body := again.ask(t, method, SelfPath); status != http.StatusUnauthorized || body != `{"ok":false,"error":"replaced"}` {
			t.Fatalf("%s: the older browser is told %d %s", method, status, body)
		}
	}
	if s := second.connect(t, site); s.status != http.StatusOK {
		t.Fatalf("the older browser threw the newer out: %d", s.status)
	}
}

func TestASecretKeepsTheSeatAndIsRenewed(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	b := r.seated(t, "dana", "secret", "laptop")
	b.login = b.auth
	if status, body := b.ask(t, http.MethodPost, SelfPath); status != http.StatusOK || body != `{"ok":true}` {
		t.Fatalf("a fresh secret: %d %s", status, body)
	}
	s := r.m.servers[r.inst.Id].server
	age := func(change func(*device)) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, d := range s.devices["dana"] {
			change(d)
		}
	}
	tunnel := b.connect(t, site)
	age(func(d *device) { d.current.issued = d.current.issued.Add(-renewAfter) })
	old := b.auth
	_, renewed := b.take(t)
	if renewed.Secret == "" || renewed.Knock == "" || b.auth == old {
		t.Fatalf("an old secret was not renewed: %+v", renewed)
	}
	// An answer lost on its way is given again.
	if _, again := b.take(t); again.Secret != renewed.Secret {
		t.Fatalf("asked again with the former secret: %+v", again)
	}
	former := r.browser(t, b.name, "")
	former.auth = old
	if s := former.connect(t, site); s.status != http.StatusOK {
		t.Fatalf("the former secret right after the renewal: %d", s.status)
	}
	age(func(d *device) { d.formerUntil = time.Now() })
	if s := former.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("the former secret a minute later: %d", s.status)
	}
	if status, body := b.ask(t, http.MethodPost, SelfPath); status != http.StatusUnauthorized || body != `{"ok":false,"error":"login"}` {
		t.Fatalf("asked with it: %d %s", status, body)
	}
	if !carries(tunnel) || b.connect(t, site).status != http.StatusOK {
		t.Fatal("the renewal cut the browser off")
	}
	if refusals := r.m.seats.Refusals("dana"); len(refusals) != 0 {
		t.Fatalf("a renewal reads as a wrong password: %+v", refusals)
	}
}

func TestOnlyAMistypedPasswordReadsAsOne(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	b := r.signedIn(t, "dana", "secret", "laptop")
	// The secret of before a restart of the panel.
	b.auth = basic(b.name, newSecret(time.Now()).value)
	if s := b.connect(t, "example.com:443"); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("an unknown secret: %d", s.status)
	}
	if got := r.m.seats.Refusals("dana"); len(got) != 0 {
		t.Fatalf("refusals %+v", got)
	}
	if s := r.browser(t, "dana", "guess").connect(t, "example.com:443"); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("a wrong password: %d", s.status)
	}
	if got := r.m.seats.Refusals("dana"); len(got) != 1 || got[0].Reason != seats.ReasonLogin {
		t.Fatalf("refusals %+v", got)
	}
}

func TestTheSeatFollowsTheBrowserToAnotherNetwork(t *testing.T) {
	for name, tc := range map[string]struct {
		before, after string
		moves         bool
	}{
		"another network":           {"203.0.113.7", "198.51.100.9", true},
		"another IPv6 network":      {"2a01:4f8:1:100::7", "2a01:4f8:2:100::7", true},
		"a neighbour of the pool":   {"203.0.113.7", "203.0.113.200", false},
		"the same IPv6 line":        {"2a01:4f8:1:101::7", "2a01:4f8:1:102::9", false},
		"IPv6 beside IPv4":          {"203.0.113.7", "2a01:4f8:1:100::7", false},
		"a relay of the panel":      {"192.0.2.10", "198.51.100.9", false},
		"a tunnel's inner address":  {"10.8.0.2", "198.51.100.9", false},
		"this machine, by a tunnel": {"127.0.0.1", "198.51.100.9", false},
	} {
		t.Run(name, func(t *testing.T) {
			SetInfrastructure([]netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")})
			t.Cleanup(func() { infrastructure.Store(nil) })
			p := newPlaces(t)
			r := newRig(t, User{Name: "dana", Password: "secret"})
			site := echo(t)
			b := r.seated(t, "dana", "secret", "laptop")
			before, after := r.at(t, p, tc.before, b), r.at(t, p, tc.after, b)
			tunnel := before.connect(t, site)
			if !carries(tunnel) {
				t.Fatal("no tunnel to begin with")
			}
			// Asking the proxy a question is no traffic, and moves nothing.
			after.login = b.auth
			if status, _ := after.ask(t, http.MethodPost, SelfPath); status != http.StatusOK || !carries(tunnel) {
				t.Fatalf("a question from elsewhere: %d", status)
			}
			if s := after.connect(t, site); s.status != http.StatusOK || !carries(s) {
				t.Fatalf("the newer address got %d", s.status)
			}
			if tc.moves {
				waitClosed(t, tunnel)
				if held := r.m.seats.Seats("dana"); len(held) != 1 || held[0].Remote != "127.0.0.1" {
					t.Fatalf("seats %+v", held)
				}
			} else if !carries(tunnel) {
				t.Fatal("the other address was cut off")
			}
		})
	}
}

// A browser whose seat lapsed takes it with its next request, which counts as traffic like any other.
func TestTheFirstRequestAlreadyHoldsThePlace(t *testing.T) {
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	b := r.seated(t, "dana", "secret", "laptop")
	s := r.m.servers[r.inst.Id].server
	b.close()
	eventually(t, "the connection is let go of", func() bool { _, online := s.drain(); return len(online) == 0 })
	s.sweep(time.Now())
	s.sweep(time.Now().Add(quietFor))
	if held := r.m.seats.Seats("dana"); len(held) != 0 {
		t.Fatalf("seats %+v", held)
	}
	tunnel := r.at(t, p, "203.0.113.7", b).connect(t, site)
	if tunnel.status != http.StatusOK || !carries(tunnel) {
		t.Fatalf("the secret takes no seat: %d", tunnel.status)
	}
	if s := r.at(t, p, "198.51.100.9", b).connect(t, site); s.status != http.StatusOK {
		t.Fatalf("the newer address got %d", s.status)
	}
	waitClosed(t, tunnel)
}

func TestABrowserSignedOutLosesItsLogin(t *testing.T) {
	r := newRig(t, User{Name: "Dana", Password: "secret"})
	site := echo(t)
	laptop, phone := r.seated(t, "Dana", "secret", "laptop"), r.seated(t, "Dana", "secret", "phone")
	tunnel, others := laptop.connect(t, site), phone.connect(t, site)
	known := r.m.Known()["Dana"]
	if len(known) != 2 {
		t.Fatalf("known %v", known)
	}
	r.m.SetSignedOut(MasterPanel, Browsers{"Dana": {DeviceTag("laptop")}})
	waitClosed(t, tunnel)
	if !carries(others) {
		t.Fatal("the account's other browser was cut")
	}
	back := r.signedIn(t, "Dana", "secret", "laptop")
	if status, body := back.ask(t, http.MethodPost, SelfPath); status != http.StatusUnauthorized || body != `{"ok":false,"error":"login"}` {
		t.Fatalf("its device login: %d %s", status, body)
	}
	back.auth = laptop.auth
	if s := back.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("its secret: %d", s.status)
	}
	// This panel has nothing against it, which does not overrule the master.
	r.m.SetSignedOut(ThisPanel, nil)
	if status, _ := back.ask(t, http.MethodPost, SelfPath); status != http.StatusUnauthorized {
		t.Fatalf("the other judge let it in: %d", status)
	}
	r.m.SetSignedOut(MasterPanel, nil)
	if status, _ := back.take(t); status != http.StatusOK {
		t.Fatalf("signed in again: %d", status)
	}
}

func TestASignedOutBrowserGetsNoNewSeat(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	SetSignedOutLookup(func(b Browsers) Browsers {
		if b["dana"][0] == DeviceTag("lost") {
			return b
		}
		return nil
	})
	t.Cleanup(func() { signedOutLookup.Store(nil) })
	if status, got := r.signedIn(t, "dana", "secret", "lost").take(t); status != http.StatusUnauthorized || got.Error != "login" {
		t.Fatalf("the lost device got %d %+v", status, got)
	}
	r.seated(t, "dana", "secret", "laptop")
}

func TestAnUpgradedRequestGivesItsSeatBack(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret", MaxSessions: 1})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		site, err := ln.Accept()
		if err != nil {
			return
		}
		_, _ = http.ReadRequest(bufio.NewReader(site))
		_, _ = io.WriteString(site, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: chat\r\n\r\n")
		_, _ = io.Copy(io.Discard, site)
		site.Close()
	}()
	conn, err := tls.Dial("tcp", r.addr, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = fmt.Fprintf(conn, "GET http://%[1]s/ HTTP/1.1\r\nHost: %[1]s\r\nConnection: Upgrade\r\nUpgrade: chat\r\nProxy-Authorization: %[2]s\r\n\r\n", ln.Addr(), basic("dana", "secret"))
	if line, _ := bufio.NewReader(conn).ReadString('\n'); !strings.HasPrefix(line, "HTTP/1.1 101 ") {
		t.Fatalf("answer %q", line)
	}
	s := r.m.servers[r.inst.Id].server
	if held := r.m.seats.Seats("dana"); len(held) != 1 {
		t.Fatalf("seats %+v", held)
	}
	conn.Close()
	eventually(t, "the connection is let go of", func() bool {
		_, online := s.drain()
		return len(online) == 0
	})
	s.sweep(time.Now())
	s.sweep(time.Now().Add(quietFor))
	if held := r.m.seats.Seats("dana"); len(held) != 0 {
		t.Fatalf("the seat is still held: %+v", held)
	}
}

func TestWhatOneAccountHasOpenIsBounded(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	b := r.seated(t, "dana", "secret", "laptop")
	s := r.m.servers[r.inst.Id].server
	s.mu.Lock()
	account := s.limits["dana"]
	s.mu.Unlock()

	account.carried.Store(carriedPerAccount)
	if s := b.connect(t, site); s.status != http.StatusTooManyRequests {
		t.Fatalf("a tunnel past the bound: %d", s.status)
	}
	account.carried.Store(0)
	tunnel := b.connect(t, site)
	if tunnel.status != http.StatusOK || account.carried.Load() != 1 {
		t.Fatalf("status %d with %d open", tunnel.status, account.carried.Load())
	}
	_ = tunnel.Close()
	eventually(t, "the tunnel is let go of", func() bool { return account.carried.Load() == 0 })

	refused := 0
	for range multiplexedPerBrowser + 1 {
		more := r.browser(t, b.name, "")
		more.auth = b.auth
		if more.connect(t, site).status == http.StatusTooManyRequests {
			refused++
		}
	}
	// The one b has counts too.
	if refused != 2 {
		t.Fatalf("%d connections of one browser were refused", refused)
	}
	s.mu.Lock()
	open := account.conns
	s.mu.Unlock()
	if open != multiplexedPerBrowser {
		t.Fatalf("%d connections counted", open)
	}
}

func TestStrangersAreBoundedByAddress(t *testing.T) {
	s := strangers{from: map[netip.Prefix]int{}}
	crowd, relay := netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("10.8.0.2")
	var last netip.Prefix
	for i := range strangersPerAddress {
		place, ok := s.admit(crowd)
		if !ok {
			t.Fatalf("number %d was refused", i)
		}
		last = place
		if _, ok := s.admit(relay); !ok {
			t.Fatalf("number %d behind the relay was refused", i)
		}
	}
	if _, ok := s.admit(crowd); ok {
		t.Fatal("one too many was let in")
	}
	if _, ok := s.admit(netip.MustParseAddr("203.0.113.8")); !ok {
		t.Fatal("another address was refused with it")
	}
	if _, ok := s.admit(relay); !ok {
		t.Fatal("a relay, whom everyone comes through, is bounded")
	}
	s.leave(last)
	if _, ok := s.admit(crowd); !ok {
		t.Fatal("the place given back is not free")
	}
}

func TestSigningInLeavesTheStrangers(t *testing.T) {
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret"})
	s := r.m.servers[r.inst.Id].server
	count := func() int {
		s.strangers.mu.Lock()
		defer s.strangers.mu.Unlock()
		return len(s.strangers.from)
	}
	b := r.at(t, p, "203.0.113.7", r.signedIn(t, "dana", "secret", "laptop"))
	eventually(t, "the connection is counted", func() bool { return count() == 1 })
	if status, _ := b.take(t); status != http.StatusOK {
		t.Fatal(status)
	}
	if n := count(); n != 0 {
		t.Fatalf("%d strangers after the login", n)
	}
	other := r.at(t, p, "203.0.113.8", b)
	eventually(t, "the next one is counted", func() bool { return count() == 1 })
	_ = other.conn.Close()
	eventually(t, "it is let go of", func() bool { return count() == 0 })
}
