//go:build !linux

package egress

import "net/netip"

func (osSystem) deleteConntrack(bool, func(Flow) bool) (int, error) { return 0, nil }

func (osSystem) conntrack(bool) ([]Flow, error) { return nil, nil }

func (osSystem) localAddrs() ([]netip.Addr, error) { return nil, nil }
