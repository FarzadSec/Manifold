package browserproxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/net/proxy"
)

var errRefusedAddress = errors.New("the proxy does not go there")

// carrierShared are the addresses providers use inside their own networks (RFC 6598), and nat64
// the prefix that can wrap any IPv4 address.
var (
	carrierShared = netip.MustParsePrefix("100.64.0.0/10")
	nat64         = netip.MustParsePrefix("64:ff9b::/96")
	thisNetwork   = netip.MustParsePrefix("0.0.0.0/8")
)

// public reports an address on the internet: a user must not reach the server's own services, its
// provider's metadata address or the networks behind it.
func public(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !carrierShared.Contains(addr) && !nat64.Contains(addr) && !thisNetwork.Contains(addr)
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
	// The core looks the name up itself, so what it points to is checked here too.
	if err := checkName(ctx, host); err != nil {
		return nil, err
	}
	dialer, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort)), nil, &net.Dialer{Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	return dialer.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
}

func checkName(ctx context.Context, host string) error {
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		// A name this server cannot look up may still open at the outbound the rule sends it to.
		return nil
	}
	for _, addr := range addrs {
		if !allowed(addr) {
			return errRefusedAddress
		}
	}
	return nil
}
