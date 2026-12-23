package wgquick

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// change is what a live interface is told about one peer.
type change struct {
	key    string
	remove bool
	// presharedKey is "" for a peer without one.
	presharedKey string
	allowed      []netip.Prefix
}

func setting(p Peer) change {
	return change{key: p.PublicKey, presharedKey: p.PresharedKey, allowed: p.AllowedIPs}
}

// changePeersLocked takes peers off the live interface and sets others, all in one go. A peer
// that is on it already is changed in place, which keeps its session and its counters.
func (m *Manager) changePeersLocked(cur *managed, remove []string, set []Peer) error {
	iface := cur.inst.Interface
	changes := make([]change, 0, len(remove)+len(set))
	var stale, routed []netip.Prefix
	for _, key := range remove {
		changes = append(changes, change{key: key, remove: true})
		stale = append(stale, cur.peers[key].AllowedIPs...)
		delete(cur.peers, key)
		delete(cur.last, key)
	}
	for _, p := range set {
		changes = append(changes, setting(p))
		stale = append(stale, cur.peers[p.PublicKey].AllowedIPs...)
	}
	if len(changes) == 0 {
		return nil
	}
	err := m.sys.setPeers(iface, changes)
	if err != nil && len(changes) > 1 {
		// One peer the interface refuses must not keep the others off it.
		var refused []error
		set = slices.DeleteFunc(slices.Clone(set), func(p Peer) bool {
			err := m.sys.setPeers(iface, []change{setting(p)})
			if err != nil {
				refused = append(refused, fmt.Errorf("adding %s: %w", p.Name, err))
			}
			return err != nil
		})
		for _, key := range remove {
			if err := m.sys.setPeers(iface, []change{{key: key, remove: true}}); err != nil {
				refused = append(refused, fmt.Errorf("removing a peer: %w", err))
			}
		}
		err = errors.Join(refused...)
	} else if err != nil {
		set = nil
	}
	wanted := map[netip.Prefix]bool{}
	for _, p := range set {
		cur.peers[p.PublicKey] = p
		routed = append(routed, p.AllowedIPs...)
		for _, prefix := range p.AllowedIPs {
			wanted[prefix] = true
		}
	}
	stale = slices.DeleteFunc(stale, func(prefix netip.Prefix) bool { return wanted[prefix] })
	m.sys.setRoutes(iface, stale, routed)
	if err != nil {
		return fmt.Errorf("wireguard: changing the peers of %s: %w", iface, err)
	}
	return nil
}

// peersPerCall keeps one wg command line far below the kernel's limit for arguments.
const peersPerCall = 500

// unsetKey stands for no preshared key, and takes away one that was set.
const unsetKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

// setPeersWithTools is for an interface the kernel does not run itself: one wg per direction,
// however many peers, with the preshared keys on stdin and never in the process list.
func setPeersWithTools(run func(stdin, name string, args ...string) (string, error), iface string, changes []change) error {
	for batch := range slices.Chunk(changes, peersPerCall) {
		removal := []string{"set", iface}
		var config strings.Builder
		for _, c := range batch {
			if c.remove {
				removal = append(removal, "peer", c.key, "remove")
				continue
			}
			psk := c.presharedKey
			if psk == "" {
				psk = unsetKey
			}
			fmt.Fprintf(&config, "[Peer]\nPublicKey = %s\nPresharedKey = %s\nAllowedIPs = %s\n", c.key, psk, joinPrefixes(c.allowed))
		}
		if len(removal) > 2 {
			if out, err := run("", "wg", removal...); err != nil {
				return fmt.Errorf("%w: %s", err, out)
			}
		}
		if config.Len() > 0 {
			if out, err := run(config.String(), "wg", "addconf", iface, "/dev/stdin"); err != nil {
				return fmt.Errorf("%w: %s", err, out)
			}
		}
	}
	return nil
}
