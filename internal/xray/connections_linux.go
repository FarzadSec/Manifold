package xray

import (
	"encoding/binary"
	"errors"
	"net/netip"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"golang.org/x/sys/unix"
)

// destroyRequest is an inet_diag_req_v2 that names one TCP socket, include/uapi/linux/inet_diag.h.
type destroyRequest struct{ socket *netlink.Socket }

func (destroyRequest) Len() int { return 56 }

func (r destroyRequest) Serialize() []byte {
	id := r.socket.ID
	out := make([]byte, 56)
	out[0], out[1] = r.socket.Family, unix.IPPROTO_TCP
	binary.NativeEndian.PutUint32(out[4:], ^uint32(0))
	binary.BigEndian.PutUint16(out[8:], id.SourcePort)
	binary.BigEndian.PutUint16(out[10:], id.DestinationPort)
	source, destination := id.Source.To16(), id.Destination.To16()
	if r.socket.Family == unix.AF_INET {
		source, destination = id.Source.To4(), id.Destination.To4()
	}
	copy(out[12:28], source)
	copy(out[28:44], destination)
	binary.NativeEndian.PutUint32(out[44:], id.Interface)
	// The cookie makes sure it is still the socket that was listed.
	binary.NativeEndian.PutUint32(out[48:], id.Cookie[0])
	binary.NativeEndian.PutUint32(out[52:], id.Cookie[1])
	return out
}

// CloseConnections resets the TCP connections accepted on these local ports from these peers,
// from every peer when peers is nil, and returns how many there were. The listeners stay.
func CloseConnections(ports map[int]bool, peers map[netip.Addr]bool) (int, error) {
	return closeWhere(func(local, peer netip.AddrPort) bool {
		return ports[int(local.Port())] && (peers == nil || peers[peer.Addr()])
	})
}

// CloseListenerConnections resets every TCP connection accepted on a local port, of one local
// address unless it is the unspecified one.
func CloseListenerConnections(listen netip.AddrPort) (int, error) {
	return closeWhere(func(local, _ netip.AddrPort) bool {
		return local.Port() == listen.Port() && (listen.Addr().IsUnspecified() || local.Addr() == listen.Addr().Unmap())
	})
}

func closeWhere(chosen func(local, peer netip.AddrPort) bool) (int, error) {
	closed := 0
	for _, family := range []uint8{unix.AF_INET, unix.AF_INET6} {
		sockets, err := netlink.SocketDiagTCP(family)
		if errors.Is(err, unix.ENOENT) {
			// A kernel without IPv6 has no sockets of that family to list.
			continue
		}
		if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
			return closed, err
		}
		for _, s := range sockets {
			local, ok := netip.AddrFromSlice(s.ID.Source)
			peer, known := netip.AddrFromSlice(s.ID.Destination)
			if s.ID.DestinationPort == 0 || !ok || !known ||
				!chosen(netip.AddrPortFrom(local.Unmap(), s.ID.SourcePort), netip.AddrPortFrom(peer.Unmap(), s.ID.DestinationPort)) {
				continue
			}
			req := nl.NewNetlinkRequest(nl.SOCK_DESTROY, unix.NLM_F_ACK)
			req.AddData(destroyRequest{socket: s})
			switch _, err := req.Execute(unix.NETLINK_INET_DIAG, 0); {
			case err == nil:
				closed++
			case !errors.Is(err, unix.ENOENT):
				return closed, err
			}
		}
	}
	return closed, nil
}
