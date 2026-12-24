package wgquick

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"golang.org/x/sys/unix"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// The generic netlink interface of the kernel's WireGuard, include/uapi/linux/wireguard.h.
const (
	wgFamily  = "wireguard"
	wgVersion = 1

	wgCmdGetDevice = 0
	wgCmdSetDevice = 1

	wgDeviceIfname = 2
	wgDevicePeers  = 8

	wgPeerPublicKey     = 1
	wgPeerPresharedKey  = 2
	wgPeerFlags         = 3
	wgPeerEndpoint      = 4
	wgPeerLastHandshake = 6
	wgPeerRxBytes       = 7
	wgPeerTxBytes       = 8
	wgPeerAllowedIPs    = 9

	wgPeerRemoveMe          = 1 << 0
	wgPeerReplaceAllowedIPs = 1 << 1

	wgAllowedIPFamily = 1
	wgAllowedIPAddr   = 2
	wgAllowedIPMask   = 3

	// The peers travel in one attribute, whose length is a 16-bit number.
	wgPeersPerMessage = 100
)

// errNotKernel says the interface is not one of the kernel's own WireGuard.
var errNotKernel = errors.New("wireguard: not a kernel interface")

type genlHeader struct{ command uint8 }

func (h genlHeader) Len() int          { return 4 }
func (h genlHeader) Serialize() []byte { return []byte{h.command, wgVersion, 0, 0} }

func wgRequest(command uint8, flags int, iface string) (*nl.NetlinkRequest, error) {
	family, err := netlink.GenlFamilyGet(wgFamily)
	if err != nil {
		return nil, errNotKernel
	}
	req := nl.NewNetlinkRequest(int(family.ID), flags)
	req.AddData(genlHeader{command: command})
	req.AddData(nl.NewRtAttr(wgDeviceIfname, nl.ZeroTerminated(iface)))
	return req, nil
}

func kernelError(err error) error {
	if errors.Is(err, unix.ENODEV) || errors.Is(err, unix.EOPNOTSUPP) {
		return errNotKernel
	}
	return err
}

func (s osSystem) dump(iface string) (string, error) {
	out, err := kernelDump(iface)
	if errors.Is(err, errNotKernel) {
		return s.run("", "wg", "show", iface, "dump")
	}
	return out, err
}

// kernelDump asks the kernel for what "wg show <iface> dump" prints, without its keys and allowed addresses.
func kernelDump(iface string) (string, error) {
	req, err := wgRequest(wgCmdGetDevice, unix.NLM_F_DUMP, iface)
	if err != nil {
		return "", err
	}
	var rows []string
	err = req.ExecuteIter(unix.NETLINK_GENERIC, 0, func(msg []byte) bool {
		var parsed []string
		if parsed, err = peerRows(msg); err != nil {
			return false
		}
		rows = append(rows, parsed...)
		return true
	})
	if err != nil {
		return "", kernelError(err)
	}
	return dumpText(rows), nil
}

// dumpText puts the interface's own line before the peers'. No field at an end of the text may
// be empty: the reader trims it.
func dumpText(rows []string) string {
	return "interface\n" + strings.Join(rows, "\n")
}

func attributes(raw []byte) (map[uint16][]byte, error) {
	list, err := nl.ParseRouteAttr(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[uint16][]byte, len(list))
	for _, a := range list {
		out[a.Attr.Type&^(unix.NLA_F_NESTED|unix.NLA_F_NET_BYTEORDER)] = a.Value
	}
	return out, nil
}

// peerRows reads one message of a dump into rows of eight tab-separated fields.
func peerRows(msg []byte) ([]string, error) {
	if len(msg) < 4 {
		return nil, errors.New("wireguard: short netlink message")
	}
	device, err := attributes(msg[4:])
	if err != nil {
		return nil, err
	}
	peers, err := nl.ParseRouteAttr(device[wgDevicePeers])
	if err != nil {
		return nil, err
	}
	var rows []string
	for _, raw := range peers {
		peer, err := attributes(raw.Value)
		if err != nil {
			return nil, err
		}
		rx, tx, handshake := peer[wgPeerRxBytes], peer[wgPeerTxBytes], peer[wgPeerLastHandshake]
		// A peer whose addresses did not fit goes on in the next message, with nothing but its key and the rest of them.
		if len(rx) < 8 || len(tx) < 8 || len(handshake) < 8 {
			continue
		}
		rows = append(rows, fmt.Sprintf("%s\t(none)\t%s\t(none)\t%d\t%d\t%d\toff",
			base64.StdEncoding.EncodeToString(peer[wgPeerPublicKey]), endpointText(peer[wgPeerEndpoint]),
			nativeInt64(handshake), nativeInt64(rx), nativeInt64(tx)))
	}
	return rows, nil
}

func nativeInt64(raw []byte) int64 { return int64(binary.NativeEndian.Uint64(raw)) }

// endpointText reads a sockaddr_in or sockaddr_in6 the way wg prints it.
func endpointText(raw []byte) string {
	if len(raw) < 16 {
		return "(none)"
	}
	port := binary.BigEndian.Uint16(raw[2:])
	switch binary.NativeEndian.Uint16(raw) {
	case unix.AF_INET:
		return netip.AddrPortFrom(netip.AddrFrom4([4]byte(raw[4:8])), port).String()
	case unix.AF_INET6:
		if len(raw) >= 24 {
			return netip.AddrPortFrom(netip.AddrFrom16([16]byte(raw[8:24])), port).String()
		}
	}
	return "(none)"
}

func (s osSystem) setPeers(iface string, changes []change) error {
	for batch := range slices.Chunk(changes, wgPeersPerMessage) {
		err := kernelSetPeers(iface, batch)
		if errors.Is(err, errNotKernel) {
			return setPeersWithTools(s.run, iface, changes)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func kernelSetPeers(iface string, changes []change) error {
	req, err := wgRequest(wgCmdSetDevice, unix.NLM_F_ACK, iface)
	if err != nil {
		return err
	}
	peers, err := peersAttribute(changes)
	if err != nil {
		return err
	}
	req.AddData(peers)
	_, err = req.Execute(unix.NETLINK_GENERIC, 0)
	return kernelError(err)
}

func peersAttribute(changes []change) (*nl.RtAttr, error) {
	peers := nl.NewRtAttr(wgDevicePeers|unix.NLA_F_NESTED, nil)
	for _, c := range changes {
		key, err := base64.StdEncoding.DecodeString(c.key)
		if err != nil || len(key) != 32 {
			return nil, errors.New("wireguard: a peer's key is not a key")
		}
		peer := peers.AddRtAttr(unix.NLA_F_NESTED, nil)
		peer.AddRtAttr(wgPeerPublicKey, key)
		if c.remove {
			peer.AddRtAttr(wgPeerFlags, nl.Uint32Attr(wgPeerRemoveMe))
			continue
		}
		peer.AddRtAttr(wgPeerFlags, nl.Uint32Attr(wgPeerReplaceAllowedIPs))
		// All zeros is no preshared key, and takes away one that was set.
		psk := make([]byte, 32)
		if c.presharedKey != "" {
			if psk, err = base64.StdEncoding.DecodeString(c.presharedKey); err != nil || len(psk) != 32 {
				return nil, errors.New("wireguard: a peer's preshared key is not a key")
			}
		}
		peer.AddRtAttr(wgPeerPresharedKey, psk)
		allowed := peer.AddRtAttr(wgPeerAllowedIPs|unix.NLA_F_NESTED, nil)
		for _, prefix := range c.allowed {
			family := uint16(unix.AF_INET)
			if prefix.Addr().Is6() {
				family = unix.AF_INET6
			}
			entry := allowed.AddRtAttr(unix.NLA_F_NESTED, nil)
			entry.AddRtAttr(wgAllowedIPFamily, nl.Uint16Attr(family))
			entry.AddRtAttr(wgAllowedIPAddr, prefix.Addr().AsSlice())
			entry.AddRtAttr(wgAllowedIPMask, nl.Uint8Attr(uint8(prefix.Bits())))
		}
	}
	return peers, nil
}

func (osSystem) setRoutes(iface string, remove, add []netip.Prefix) {
	if len(remove)+len(add) == 0 {
		return
	}
	raw, err := os.ReadFile("/sys/class/net/" + iface + "/ifindex")
	if err != nil {
		logger.Warningf("wireguard: routes of %s: %v", iface, err)
		return
	}
	index, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	handle, err := netlink.NewHandle(unix.NETLINK_ROUTE)
	if err != nil {
		logger.Warningf("wireguard: routes of %s: %v", iface, err)
		return
	}
	defer handle.Close()
	for _, prefix := range remove {
		route := deviceRoute(index, prefix)
		route.Scope = netlink.SCOPE_NOWHERE
		// A route that is gone already is what was wanted.
		_ = handle.RouteDel(route)
	}
	for _, prefix := range add {
		if err := handle.RouteReplace(deviceRoute(index, prefix)); err != nil {
			logger.Warningf("wireguard: route %s for %s: %v", prefix, iface, err)
		}
	}
}

// deviceRoute is what "ip route replace <prefix> dev <iface>" installs.
func deviceRoute(index int, prefix netip.Prefix) *netlink.Route {
	route := &netlink.Route{
		LinkIndex: index,
		Dst:       &net.IPNet{IP: prefix.Addr().AsSlice(), Mask: net.CIDRMask(prefix.Bits(), prefix.Addr().BitLen())},
		Protocol:  unix.RTPROT_BOOT,
	}
	if prefix.Addr().Is4() {
		route.Scope = netlink.SCOPE_LINK
	}
	return route
}
