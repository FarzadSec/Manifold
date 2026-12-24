package xray

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"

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

// CloseConnections resets the TCP connections these listeners accepted from these peers, from
// every peer when peers is nil, and returns how many there were. The listeners stay.
func CloseConnections(listeners []netip.AddrPort, peers map[netip.Addr]bool) (int, error) {
	closed := 0
	err := eachConnection(func(s *netlink.Socket, local, peer netip.AddrPort) error {
		if peers != nil && !peers[peer.Addr()] || !acceptedBy(listeners, local) {
			return nil
		}
		req := nl.NewNetlinkRequest(nl.SOCK_DESTROY, unix.NLM_F_ACK)
		req.AddData(destroyRequest{socket: s})
		switch _, err := req.Execute(unix.NETLINK_INET_DIAG, 0); {
		case err == nil:
			closed++
		case !errors.Is(err, unix.ENOENT):
			return err
		}
		return nil
	})
	return closed, err
}

// ConnectedPeers returns the addresses that have a TCP connection these listeners accepted.
func ConnectedPeers(listeners []netip.AddrPort) (map[netip.Addr]bool, error) {
	peers := map[netip.Addr]bool{}
	err := eachConnection(func(_ *netlink.Socket, local, peer netip.AddrPort) error {
		if acceptedBy(listeners, local) {
			peers[peer.Addr()] = true
		}
		return nil
	})
	return peers, err
}

func acceptedBy(listeners []netip.AddrPort, local netip.AddrPort) bool {
	return slices.ContainsFunc(listeners, func(l netip.AddrPort) bool {
		return local.Port() == l.Port() && (l.Addr().IsUnspecified() || local.Addr() == l.Addr().Unmap())
	})
}

func eachConnection(visit func(s *netlink.Socket, local, peer netip.AddrPort) error) error {
	for _, family := range []uint8{unix.AF_INET, unix.AF_INET6} {
		sockets, err := netlink.SocketDiagTCP(family)
		if errors.Is(err, unix.ENOENT) {
			// A kernel without IPv6 has no sockets of that family to list.
			continue
		}
		if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
			return err
		}
		for _, s := range sockets {
			local, ok := netip.AddrFromSlice(s.ID.Source)
			peer, known := netip.AddrFromSlice(s.ID.Destination)
			if s.ID.DestinationPort == 0 || !ok || !known {
				continue
			}
			if err := visit(s, netip.AddrPortFrom(local.Unmap(), s.ID.SourcePort), netip.AddrPortFrom(peer.Unmap(), s.ID.DestinationPort)); err != nil {
				return err
			}
		}
	}
	return nil
}
