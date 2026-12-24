//go:build !linux

package xray

import (
	"errors"
	"net/netip"
)

// CloseConnections is only possible on Linux.
func CloseConnections(map[int]bool, map[netip.Addr]bool) (int, error) {
	return 0, errors.ErrUnsupported
}

// CloseListenerConnections is only possible on Linux.
func CloseListenerConnections(netip.AddrPort) (int, error) {
	return 0, errors.ErrUnsupported
}
