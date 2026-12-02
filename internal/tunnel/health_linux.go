package tunnel

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// freeBind lets the echo bind a tunnel address before the interface that holds it is up,
// as a layer-3 end's is only once BackPack has made it.
func freeBind(network, _ string, c syscall.RawConn) error {
	var opErr error
	err := c.Control(func(fd uintptr) {
		if network == "tcp6" || network == "udp6" {
			opErr = unix.SetsockoptInt(int(fd), unix.SOL_IPV6, unix.IPV6_FREEBIND, 1)
			return
		}
		opErr = unix.SetsockoptInt(int(fd), unix.SOL_IP, unix.IP_FREEBIND, 1)
	})
	if err != nil {
		return err
	}
	return opErr
}
