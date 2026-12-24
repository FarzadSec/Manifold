//go:build linux

package tunnel

import (
	"context"
	"net"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// PortIdle reports whether nothing on this host has the port, not even a connection closed
// a moment ago: BackPack's raw-socket listeners wait a minute for those to expire.
func PortIdle(port int) bool {
	alone := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var set error
		err := c.Control(func(fd uintptr) { set = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 0) })
		if err != nil {
			return err
		}
		return set
	}}
	addr := ":" + strconv.Itoa(port)
	l, err := alone.Listen(context.Background(), "tcp", addr)
	if err != nil {
		return false
	}
	defer l.Close()
	c, err := alone.ListenPacket(context.Background(), "udp", addr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
