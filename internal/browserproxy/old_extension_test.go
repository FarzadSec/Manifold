package browserproxy

import (
	"net/http"
	"net/netip"
	"testing"
)

// oldExtension is DT Connect's extension before 2.3 at address: it takes its seat with the device
// login on a connection of its own and leaves the secret in the answer unread.
func (r *rig) oldExtension(t *testing.T, p *places, address string) *browser {
	t.Helper()
	ext := r.at(t, p, address, r.signedIn(t, "dana", "secret", "laptop"))
	if status, body := ext.ask(t, http.MethodPost, SelfPath); status != http.StatusOK {
		t.Fatalf("taking the seat: %d %s", status, body)
	}
	return ext
}

// chrome is the browser's own connection to the proxy at address: it offers the login it is given
// only after a 407, and then with every request.
func (r *rig) chrome(t *testing.T, p *places, address string, ext *browser) *browser {
	t.Helper()
	b := r.at(t, p, address, ext)
	b.auth = ""
	return b
}

// H2: a 2.2.0 extension keeps working on a 0.30.0 panel, at its seat's network alone.
func TestAnExtensionBefore23BrowsesWithItsDeviceLoginFromItsSeatsNetwork(t *testing.T) {
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	ext := r.oldExtension(t, p, "203.0.113.7")

	chrome := r.chrome(t, p, "203.0.113.7", ext)
	if s := chrome.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("Chrome's first request, without a login, got %d: it never offers one", s.status)
	}
	chrome.auth = ext.login
	tunnel := chrome.connect(t, site)
	if tunnel.status != http.StatusOK || !carries(tunnel) {
		t.Fatalf("the device login from the seat's network got %d", tunnel.status)
	}
	// Twice a minute the extension asks again with the device login: the browser is not cut for it.
	if status, body := ext.ask(t, http.MethodPost, SelfPath); status != http.StatusOK || !carries(tunnel) {
		t.Fatalf("asking again: %d %s, tunnel carries: %v", status, body, carries(tunnel))
	}
	if s := chrome.connect(t, site); s.status != http.StatusOK || !carries(s) {
		t.Fatalf("after asking again: %d", s.status)
	}

	elsewhere := r.chrome(t, p, "198.51.100.9", ext)
	if s := elsewhere.connect(t, site); s.status != http.StatusMethodNotAllowed {
		t.Fatalf("a stranger at another network learned of the proxy: %d", s.status)
	}
	elsewhere.auth = ext.login
	if s := elsewhere.connect(t, site); s.status != http.StatusProxyAuthRequired || !carries(tunnel) {
		t.Fatalf("the device login from a second network got %d", s.status)
	}
	if held := r.m.seats.Seats("dana"); len(held) != 1 || held[0].Remote != "203.0.113.7" {
		t.Fatalf("seats %+v", held)
	}

	// Taken at the other network, the seat leaves the first, which is asked for its login again.
	moved := r.oldExtension(t, p, "198.51.100.9")
	waitClosed(t, tunnel)
	left := r.chrome(t, p, "203.0.113.7", ext)
	left.auth = ext.login
	if s := left.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("the network the seat left got %d", s.status)
	}
	if s := r.chrome(t, p, "198.51.100.9", moved).connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("Chrome at the seat's new network got %d", s.status)
	}

	if status, _ := moved.ask(t, http.MethodDelete, SelfPath); status != http.StatusOK {
		t.Fatal(status)
	}
	again := r.chrome(t, p, "198.51.100.9", moved)
	if s := again.connect(t, site); s.status != http.StatusMethodNotAllowed {
		t.Fatalf("without a seat, a request without a login got %d", s.status)
	}
	again.auth = moved.login
	if s := again.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("without a seat, the device login got %d", s.status)
	}
}

// The device login of a browser that has used a secret passes nothing: it runs extension 2.3.
func TestTheDeviceLoginPassesNothingOnceItsBrowserUsedASecret(t *testing.T) {
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	b := r.at(t, p, "203.0.113.7", r.signedIn(t, "dana", "secret", "laptop"))
	if status, got := b.take(t); status != http.StatusOK || got.Secret == "" {
		t.Fatalf("taking the seat: %d %+v", status, got)
	}
	tunnel := b.connect(t, site)
	if tunnel.status != http.StatusOK || !carries(tunnel) {
		t.Fatalf("the secret got %d", tunnel.status)
	}
	b.auth = b.login
	if s := b.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("the device login after the secret got %d", s.status)
	}
	if status, got := b.take(t); status != http.StatusOK || got.Secret == "" {
		t.Fatalf("taking the seat again: %d %+v", status, got)
	}
	b.auth = b.login
	if s := b.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("the device login after a new secret got %d", s.status)
	}
}

// With old extensions switched off, a 2.2.0 extension is held as any other copied device login.
func TestWithOldExtensionsRefusedTheDeviceLoginPassesNothing(t *testing.T) {
	AllowOldExtensions(false)
	t.Cleanup(func() { AllowOldExtensions(true) })
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	ext := r.oldExtension(t, p, "203.0.113.7")
	chrome := r.chrome(t, p, "203.0.113.7", ext)
	if s := chrome.connect(t, site); s.status != http.StatusMethodNotAllowed {
		t.Fatalf("a request without a login got %d", s.status)
	}
	chrome.auth = ext.login
	if s := chrome.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("the device login got %d", s.status)
	}
}

// Behind a relay of the panel all browsers share its address: only that address is asked.
func TestAnExtensionBefore23BehindARelayIsAskedForItsLoginThere(t *testing.T) {
	SetInfrastructure([]netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")})
	t.Cleanup(func() { infrastructure.Store(nil) })
	p := newPlaces(t)
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	ext := r.oldExtension(t, p, "192.0.2.10")
	chrome := r.chrome(t, p, "192.0.2.10", ext)
	if s := chrome.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("through the relay, a request without a login got %d", s.status)
	}
	chrome.auth = ext.login
	if s := chrome.connect(t, site); s.status != http.StatusOK || !carries(s) {
		t.Fatalf("through the relay, the device login got %d", s.status)
	}
	if s := r.chrome(t, p, "10.8.0.2", ext).connect(t, site); s.status != http.StatusMethodNotAllowed {
		t.Fatalf("a stranger behind another shared address learned of the proxy: %d", s.status)
	}
}
