package service

import (
	"net"
	"net/netip"
	"net/url"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
)

// Tokens of nodes and relays are write-only: whoever may edit one never sees it, so a stored one
// goes nowhere but to the server it was stored for.
var (
	errNodeTokenAgain  = common.NewError("the stored API token is sent only to the server it was entered for; the node's scheme, address, port or proxy changed, or its certificate would no longer be checked, so enter the token again")
	errRelayTokenAgain = common.NewError("the stored API token is sent only to the server it was entered for; the relay's address changed, so enter the token again")
	errPlainHTTP       = common.NewError("http:// sends the API token, and with it everything this server holds, unencrypted across the network; use https://, or confirm that this connection is not encrypted")
)

// checkStoredTokenKept refuses to use the stored token on a changed connection that could end elsewhere.
func checkStoredTokenKept(stored, next *model.Node) error {
	if stored.ApiToken == "" {
		return nil
	}
	moved := schemeOf(stored) != schemeOf(next) || !strings.EqualFold(stored.Address, next.Address) || stored.Port != next.Port
	newProxy := next.ProxyURL != "" && next.ProxyURL != stored.ProxyURL
	unchecked := next.TlsVerifyMode == "skip" && stored.TlsVerifyMode != "skip"
	if moved || newProxy || unchecked {
		return errNodeTokenAgain
	}
	return nil
}

func schemeOf(n *model.Node) string {
	if n.Scheme == "http" {
		return "http"
	}
	return "https"
}

// checkNodeEncrypted refuses http:// to a public address, except for a node that is already stored that way.
func checkNodeEncrypted(stored, next *model.Node, allowed bool) error {
	if schemeOf(next) != "http" || allowed || privateHost(next.Address) {
		return nil
	}
	if stored != nil && schemeOf(stored) == "http" && strings.EqualFold(stored.Address, next.Address) && stored.Port == next.Port {
		return nil
	}
	return errPlainHTTP
}

// checkRelayURL holds a relay's address to the same two rules: next comes from normalizeRelayURL.
func checkRelayURL(stored, next string, newToken, allowed bool) error {
	to, err := url.Parse(next)
	if err != nil {
		return err
	}
	from, err := url.Parse(stored)
	same := err == nil && from.Scheme == to.Scheme && strings.EqualFold(from.Host, to.Host)
	if !same && !newToken {
		return errRelayTokenAgain
	}
	if to.Scheme == "http" && !same && !allowed && !privateHost(to.Hostname()) {
		return errPlainHTTP
	}
	return nil
}

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

// privateHost reports a host that is this server or a machine of its own network. A name is resolved
// by others and may move, so only localhost counts.
func privateHost(host string) bool {
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || sharedAddressSpace.Contains(addr)
}
