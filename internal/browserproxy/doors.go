package browserproxy

import (
	"net/netip"
	"sync"
	"sync/atomic"
)

const (
	// What one account may have open at once. The busiest browser stays far below: it carries all its
	// tunnels, a few dozen, over one or two HTTP/2 connections, each of which can hold 4 MB of uploads.
	connsPerAccount, multiplexedPerBrowser, carriedPerAccount = 256, 32, 2048
	// strangersPerAddress leaves room for everyone behind one mobile operator's address to connect in
	// the same second: a connection counts only until it has signed in.
	strangersPerAddress = 512
)

var carrierShared = netip.MustParsePrefix("100.64.0.0/10")

// infrastructure are the addresses of the panel's own relays, tunnels and nodes, which stand for
// everyone behind them.
var infrastructure atomic.Pointer[[]netip.Prefix]

// SetInfrastructure names the panel's own servers, none of which is a customer's address.
func SetInfrastructure(prefixes []netip.Prefix) { infrastructure.Store(&prefixes) }

// sharedByMany reports an address that says nothing about who is behind it.
func sharedByMany(addr netip.Addr) bool {
	if !addr.IsValid() || !addr.IsGlobalUnicast() || addr.IsPrivate() || carrierShared.Contains(addr) {
		return true
	}
	if own := infrastructure.Load(); own != nil {
		for _, prefix := range *own {
			if prefix.Contains(addr) {
				return true
			}
		}
	}
	return false
}

// elsewhere reports two addresses that one browser does not have at once: a provider may give its
// connections neighbouring ones, and one of each family.
func elsewhere(a, b netip.Addr) bool {
	if sharedByMany(a) || sharedByMany(b) || a.Is4() != b.Is4() {
		return false
	}
	bits := 24
	if a.Is6() {
		bits = 56
	}
	near, err := a.Prefix(bits)
	return err == nil && !near.Contains(b)
}

// near reports whether from may be the network at, or hides who is behind it.
func near(at, from netip.Addr) bool {
	return sharedByMany(from) || at.Is4() == from.Is4() && !elsewhere(at, from)
}

// strangers counts the connections that have not signed in, by where they come from.
type strangers struct {
	mu   sync.Mutex
	from map[netip.Prefix]int
}

// admit counts one more from addr, or refuses it. Only an admitted one with a place is let out again.
func (s *strangers) admit(addr netip.Addr) (place netip.Prefix, ok bool) {
	if sharedByMany(addr) {
		return netip.Prefix{}, true
	}
	bits := 32
	if addr.Is6() {
		bits = 64
	}
	place, _ = addr.Prefix(bits)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.from[place] >= strangersPerAddress {
		return place, false
	}
	s.from[place]++
	return place, true
}

func (s *strangers) leave(place netip.Prefix) {
	if !place.IsValid() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.from[place]--; s.from[place] <= 0 {
		delete(s.from, place)
	}
}
