package service

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/json_util"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

const (
	// How long the core may take to notice that a client's connections were reset.
	cutNoticeTime = 2 * time.Second
	// A connection that was missed shows itself by moving bytes within this time.
	cutWatchTime = 500 * time.Millisecond
)

// droppedClients are clients that left the config and the ports they were served on.
type droppedClients struct {
	emails map[string]bool
	ports  map[int]bool
}

// connectionHost is the running core and the kernel's sockets, as ending a client sees them.
type connectionHost interface {
	// addresses are where the core sees these clients connected from right now.
	addresses(emails map[string]bool) (peers map[netip.Addr]bool, online bool, err error)
	// moving reports whether any of them moved a byte during the next moment.
	moving(emails map[string]bool) (bool, error)
	closeConnections(ports map[int]bool, peers map[netip.Addr]bool) (int, error)
}

// planCut reads from a diff whom it stops serving and where; false when a port of theirs also
// takes UDP, which has no connection to reset, so that only a restart ends them.
func planCut(cfg *xray.Config, diff *xray.HotDiff) (droppedClients, bool) {
	drop := droppedClients{emails: map[string]bool{}, ports: map[int]bool{}}
	for _, email := range diff.DroppedEmails() {
		drop.emails[email] = true
	}
	tags := map[string]bool{}
	for _, op := range slices.Concat(diff.RemovedUsers, diff.DroppedClients) {
		if drop.emails[op.Email] {
			tags[op.Tag] = true
		}
	}
	for i := range cfg.InboundConfigs {
		ib := &cfg.InboundConfigs[i]
		if !tags[ib.Tag] {
			continue
		}
		if ib.Port <= 0 || !takesOnlyTCP(ib) {
			return drop, false
		}
		drop.ports[ib.Port] = true
	}
	return drop, len(drop.ports) > 0
}

func takesOnlyTCP(ib *xray.InboundConfig) bool {
	switch ib.Protocol {
	case "vless", "vmess", "trojan":
	default:
		return false
	}
	var stream struct {
		Network     string `json:"network"`
		TLSSettings struct {
			ALPN json_util.RawMessage `json:"alpn"`
		} `json:"tlsSettings"`
	}
	if len(ib.StreamSettings) > 0 && json.Unmarshal(ib.StreamSettings, &stream) != nil {
		return false
	}
	switch stream.Network {
	case "", "tcp", "raw", "ws", "websocket", "grpc", "httpupgrade":
		return true
	case "xhttp", "splithttp":
		// With h3 on offer the same port is QUIC.
		return !strings.Contains(string(stream.TLSSettings.ALPN), "h3")
	}
	return false
}

// cutClients ends dropped clients' live connections and reports whether none is left: those from
// their own addresses and, where a proxy hides these, all on their ports, instead of everybody's.
func cutClients(host connectionHost, drop droppedClients) bool {
	peers, _, err := host.addresses(drop.emails)
	if err != nil {
		return false
	}
	if len(peers) == 0 {
		// Offline by now, or behind a tunnel that ends on this host: the core keeps no 127.0.0.1.
		peers = map[netip.Addr]bool{netip.AddrFrom4([4]byte{127, 0, 0, 1}): true, netip.IPv6Loopback(): true}
	}
	for _, from := range []map[netip.Addr]bool{peers, nil} {
		closed, err := host.closeConnections(drop.ports, from)
		if err != nil {
			logger.Debug("resetting the connections of dropped clients:", err)
			return false
		}
		if clientsGone(host, drop.emails, closed > 0) {
			return true
		}
	}
	return false
}

// clientsGone waits for the core to let go of the clients and makes sure none moves traffic.
func clientsGone(host connectionHost, emails map[string]bool, wait bool) bool {
	deadline := time.Now().Add(cutNoticeTime)
	for {
		_, online, err := host.addresses(emails)
		if err != nil {
			return false
		}
		if !online {
			break
		}
		if !wait || time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	moving, err := host.moving(emails)
	return err == nil && !moving
}

// coreConnections is the connectionHost of a running core.
type coreConnections struct{ api *xray.XrayAPI }

func (c coreConnections) addresses(emails map[string]bool) (map[netip.Addr]bool, bool, error) {
	users, err := c.api.GetOnlineUsers()
	if err != nil {
		return nil, false, err
	}
	peers, online := map[netip.Addr]bool{}, false
	for _, u := range users {
		if !emails[u.Email] {
			continue
		}
		for _, ip := range u.IPs {
			online = true
			if addr, err := netip.ParseAddr(strings.Trim(ip.IP, "[]")); err == nil {
				peers[addr.Unmap()] = true
			}
		}
	}
	return peers, online, nil
}

func (c coreConnections) moving(emails map[string]bool) (bool, error) {
	if _, _, err := c.api.GetTraffic(); err != nil {
		return false, err
	}
	time.Sleep(cutWatchTime)
	_, clients, err := c.api.GetTraffic()
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(clients, func(t *xray.ClientTraffic) bool { return emails[t.Email] && t.Up+t.Down > 0 }), nil
}

func (coreConnections) closeConnections(ports map[int]bool, peers map[netip.Addr]bool) (int, error) {
	return xray.CloseConnections(ports, peers)
}
