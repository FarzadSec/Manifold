package browserproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/util/netsafe"
)

func TestAddressesInsideAreRefused(t *testing.T) {
	netsafe.SetPublicAddress("203.0.113.50")
	t.Cleanup(func() { netsafe.SetPublicAddress("0.0.0.0") })
	for address, want := range map[string]bool{
		"93.184.216.34": true, "2606:2800:220:1::1": true,
		"203.0.113.50": false, "::ffff:203.0.113.50": false,
		"168.63.129.16": false, "192.0.0.192": false, "198.18.0.5": false, "::7f00:1": false,
		"64:ff9b::7f00:1": false, "64:ff9b:1::7f00:1": false, "2002:7f00:1::1": false, "2001:0:4136:e378::1": false,
	} {
		if got := public(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}

// fakeCore is the core's SOCKS inbound; it says where it was sent.
func fakeCore(t *testing.T) (port int, targets <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	out := make(chan string, 8)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			head := make([]byte, 4)
			_, _ = io.ReadFull(conn, head[:3])
			_, _ = conn.Write([]byte{5, 0})
			_, _ = io.ReadFull(conn, head)
			size := map[byte]int{1: 4, 4: 16}[head[3]]
			if head[3] == 3 {
				_, _ = io.ReadFull(conn, head[:1])
				size = int(head[0])
			}
			rest := make([]byte, size+2)
			_, _ = io.ReadFull(conn, rest)
			host := string(rest[:size])
			if addr, ok := netip.AddrFromSlice(rest[:size]); ok && head[3] != 3 {
				host = addr.String()
			}
			out <- fmt.Sprintf("%s:%d", host, int(rest[size])<<8|int(rest[size+1]))
			_, _ = conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
			conn.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, out
}

func TestTheCoreIsGivenTheAddressThatWasChecked(t *testing.T) {
	names := map[string][]netip.Addr{
		"site.example":   {netip.MustParseAddr("2606:2800:220:1::1"), netip.MustParseAddr("93.184.216.34")},
		"six.example":    {netip.MustParseAddr("2606:2800:220:1::1")},
		"inside.example": {netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("127.0.0.1")},
	}
	real := lookupIP
	lookupIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if addrs := names[host]; addrs != nil {
			return addrs, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	t.Cleanup(func() { lookupIP = real })
	port, targets := fakeCore(t)

	for target, want := range map[string]string{
		"site.example:443": "93.184.216.34:443", "six.example:443": "2606:2800:220:1::1:443", "93.184.216.34:80": "93.184.216.34:80",
	} {
		conn, err := dialTarget(t.Context(), target, port)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		conn.Close()
		if got := <-targets; got != want {
			t.Errorf("%s was handed over as %s, want %s", target, got, want)
		}
	}
	if _, err := dialTarget(t.Context(), "inside.example:443", port); !errors.Is(err, errRefusedAddress) {
		t.Errorf("a name that leads inside: %v", err)
	}
	// A name its owner's server answers only the second time must not reach the core unchecked.
	_, err := dialTarget(t.Context(), "unknown.example:62789", port)
	if err == nil || failureStatus(err) != http.StatusBadGateway {
		t.Errorf("a name that cannot be looked up: %v", err)
	}
	select {
	case got := <-targets:
		t.Errorf("the core was sent to %s", got)
	default:
	}
}
