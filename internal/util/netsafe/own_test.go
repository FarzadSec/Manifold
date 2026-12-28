package netsafe

import (
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestIsOwnAddress(t *testing.T) {
	forget := func() {
		own.Lock()
		own.interfaces, own.readAt, own.public = nil, time.Time{}, netip.Addr{}
		own.Unlock()
	}
	forget()
	t.Cleanup(func() { interfaceAddrs = net.InterfaceAddrs; forget() })
	network := func(cidr string) net.Addr {
		ip, n, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		return &net.IPNet{IP: ip, Mask: n.Mask}
	}
	interfaceAddrs = func() ([]net.Addr, error) {
		return []net.Addr{network("203.0.113.7/24"), network("2a01:4f8:1::7/64"), network("10.0.0.5/8")}, nil
	}
	check := func(address string, want bool) {
		t.Helper()
		if got := IsOwnAddress(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
	check("203.0.113.7", true)
	check("::ffff:203.0.113.7", true)
	check("2a01:4f8:1::7", true)
	check("10.0.0.5", true)
	check("203.0.113.8", false)
	check("198.51.100.3", false)
	SetPublicAddress("198.51.100.3")
	check("198.51.100.3", true)
	SetPublicAddress("N/A")
	check("198.51.100.3", true)

	// What was read once stands while the system cannot say.
	interfaceAddrs = func() ([]net.Addr, error) { return nil, errors.New("no netlink") }
	own.Lock()
	own.readAt = time.Now().Add(-ownAddressesFor)
	own.Unlock()
	check("203.0.113.7", true)
	interfaceAddrs = func() ([]net.Addr, error) { return []net.Addr{network("192.0.2.4/24")}, nil }
	check("192.0.2.4", true)
	check("203.0.113.7", false)
}
