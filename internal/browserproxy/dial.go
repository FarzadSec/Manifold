package browserproxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/net/proxy"

	"github.com/mhsanaei/3x-ui/v3/internal/util/netsafe"
)

var errRefusedAddress = errors.New("the proxy does not go there")

// insidePrefixes are the ranges beside the private ones that lead into a provider's network, or wrap
// an IPv4 address that is checked nowhere: NAT64, 6to4, Teredo and the like.
var insidePrefixes = func() (out []netip.Prefix) {
	for _, text := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "168.63.129.16/32", "192.0.0.0/24", "198.18.0.0/15",
		"::/96", "64:ff9b::/96", "64:ff9b:1::/48", "2001::/32", "2002::/16", "fec0::/10",
	} {
		out = append(out, netip.MustParsePrefix(text))
	}
	return out
}()

// public reports an address on the internet: a user must not reach the server's own services, also
// not at its public address, its provider's metadata address or the networks behind it.
func public(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || netsafe.IsOwnAddress(addr) {
		return false
	}
	return !slices.ContainsFunc(insidePrefixes, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// allowed lets tests reach a server on their own machine.
var allowed = public

var direct = &net.Dialer{
	Timeout: 15 * time.Second,
	// Checked on the address dialed, after the name was looked up, so a name cannot point inside.
	Control: func(_, address string, _ syscall.RawConn) error {
		at, err := netip.ParseAddrPort(address)
		if err != nil || !allowed(at.Addr()) {
			return errRefusedAddress
		}
		return nil
	},
}

// dialTarget opens a connection for a user, through the core's loopback proxy at socksPort when a
// routing rule names the inbound, and straight from this server otherwise.
func dialTarget(ctx context.Context, target string, socksPort int) (net.Conn, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, errRefusedAddress
	}
	// Mail servers take spam for the server's own; no browser goes to that port.
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 || n == 25 {
		return nil, errRefusedAddress
	}
	if addr, err := netip.ParseAddr(host); err == nil && !allowed(addr) {
		return nil, errRefusedAddress
	}
	if socksPort == 0 {
		return direct.DialContext(ctx, "tcp", target)
	}
	// The core gets the address that was checked: looking the name up once more, it could find another.
	// Rules by domain go on matching, from what the browser sends.
	addr, err := lookUp(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort)), nil, &net.Dialer{Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	return dialer.(proxy.ContextDialer).DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), port))
}

// lookupIP is the server's resolver; tests answer for it.
var lookupIP = net.DefaultResolver.LookupNetIP

// lookUp returns the address of a host for the core to dial, IPv4 first: every outbound has that.
func lookUp(ctx context.Context, host string) (netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := lookupIP(ctx, "ip", host)
	if err != nil {
		return netip.Addr{}, err
	}
	var found netip.Addr
	for _, addr := range addrs {
		addr = addr.Unmap()
		if !allowed(addr) {
			return netip.Addr{}, errRefusedAddress
		}
		if !found.IsValid() || addr.Is4() && !found.Is4() {
			found = addr
		}
	}
	if !found.IsValid() {
		return netip.Addr{}, errRefusedAddress
	}
	return found, nil
}
