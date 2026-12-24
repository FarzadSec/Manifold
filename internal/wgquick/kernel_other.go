//go:build !linux

package wgquick

import "net/netip"

func (s osSystem) dump(iface string) (string, error) { return s.run("", "wg", "show", iface, "dump") }

func (s osSystem) setPeers(iface string, changes []change) error {
	return setPeersWithTools(s.run, iface, changes)
}

func (osSystem) setRoutes(string, []netip.Prefix, []netip.Prefix) {}
