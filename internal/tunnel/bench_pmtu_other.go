//go:build !linux

package tunnel

import "net"

func dontFragment(net.PacketConn) {}
