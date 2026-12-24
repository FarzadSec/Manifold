//go:build !linux

package xray

import (
	"errors"
	"net/netip"
)

// CloseConnections is only possible on Linux.
func CloseConnections([]netip.AddrPort, map[netip.Addr]bool) (int, error) {
	return 0, errors.ErrUnsupported
}
