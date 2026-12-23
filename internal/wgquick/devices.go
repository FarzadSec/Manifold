package wgquick

import (
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// A peer is one key, and WireGuard answers whoever used it last: two devices on one key take
// the peer from each other every few seconds. The first one keeps it here. A device that moves
// carries its session along; one that opens a handshake of its own from elsewhere is a guest,
// and once the holder is heard after it the two are told apart and the guest is shut out.

const (
	guardTable = "manifold_seats"
	// A guest whose holder says nothing for this long is the holder, back after a new start.
	guestIsHolder = time.Minute
	// Once a key was caught in two places, every new address of it has to wait for the holder.
	sharingRemembered = 10 * time.Minute
	shutOutFor        = 5 * time.Minute
	shutOutAgain      = time.Minute
	// A device an admin disconnected is kept off this long, so another one can take its place.
	endedFor = time.Minute
	// Opening a handshake costs a key exchange; more than this many a second are left to WireGuard.
	knocksPerSecond = 200
	guestsKept      = 16
)

// devices is what is known of who is behind one peer that holds a seat.
type devices struct {
	// home are the addresses the holder was seen at, last the latest of them.
	home map[netip.AddrPort]bool
	last netip.AddrPort
	// roaming is an address the peer was read at once, without a handshake from there so far.
	roaming netip.AddrPort
	guests  map[netip.AddrPort]time.Time
	shut    map[netip.AddrPort]time.Time
	shared  time.Time
}

func newDevices(home netip.AddrPort) *devices {
	return &devices{
		home: map[netip.AddrPort]bool{home: true}, last: home,
		guests: map[netip.AddrPort]time.Time{}, shut: map[netip.AddrPort]time.Time{},
	}
}

// watchKnocks starts to follow the handshakes that reach this host, once a peer has a limit.
func (m *Manager) watchKnocks() {
	if m.knocking || m.listen == nil {
		return
	}
	m.knocking = true
	_, _ = m.sys.run(fmt.Sprintf("add table inet %[1]s\ndelete table inet %[1]s\n", guardTable), "nft", "-f", "-")
	if err := m.listen(m.knocked); err != nil {
		logger.Warningf("wireguard: devices of full accounts are not noticed when they knock: %v", err)
	}
}

func (cur *managed) limited() bool {
	for _, peers := range []map[string]Peer{cur.peers, cur.parked} {
		for _, p := range peers {
			if p.Limit > 0 {
				return true
			}
		}
	}
	return false
}

func (m *Manager) knocked(k knock) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, cur := range m.ifaces {
		if cur.inst.ListenPort != k.port || !cur.limited() {
			continue
		}
		now := m.now()
		if now.Sub(m.knockSecond) >= time.Second {
			m.knockSecond, m.knockCount = now, 0
		}
		if m.knockCount++; m.knockCount > knocksPerSecond {
			return
		}
		key, ok := senderOf(cur.inst.PrivateKey, k.packet[:])
		if !ok {
			continue
		}
		if p, off := cur.parked[key]; off && !m.kept(cur, key) {
			m.seats.Claim(m.holdOf(cur, p, k.from), p.Limit, seats.ReasonUserLimit)
		} else if p, on := cur.peers[key]; on && p.Limit > 0 {
			m.deviceKnocked(cur, p, k.from)
		}
		return
	}
}

func (m *Manager) kept(cur *managed, key string) bool { return m.now().Before(cur.ended[key]) }

func (m *Manager) holdOf(cur *managed, p Peer, from netip.AddrPort) seats.Hold {
	id := cur.owner + p.PublicKey
	h := seats.Hold{
		ID: id, Account: p.Name, Protocol: "wireguard", Inbound: cur.inst.Id,
		Kick: func() { m.markDeparted(id, false) }, End: func() { m.markDeparted(id, true) },
	}
	if from.IsValid() {
		h.Remote = from.Addr().String()
	}
	return h
}

// deviceKnocked follows a handshake opened with the key of a peer that is let in.
func (m *Manager) deviceKnocked(cur *managed, p Peer, from netip.AddrPort) {
	key, now := p.PublicKey, m.now()
	d := cur.devices[key]
	if d == nil || !m.seats.Holds(cur.owner+key) {
		m.letIn(cur, key)
		cur.devices[key] = newDevices(from)
		return
	}
	if _, out := d.shut[from]; out {
		m.shutOut(cur, d, from)
		m.seats.Claim(m.holdOf(cur, p, from), p.Limit, seats.ReasonSharedKey)
		return
	}
	if d.home[from] {
		if len(d.guests) > 0 {
			m.tellApart(cur, p, d)
		}
		return
	}
	if len(d.guests) >= guestsKept {
		return
	}
	d.guests[from] = now
	if now.Before(d.shared) {
		m.shutOut(cur, d, from)
		// Its first handshake was answered, and took the holder's replies along.
		m.sendTo(cur, p, d.last)
		m.seats.Claim(m.holdOf(cur, p, from), p.Limit, seats.ReasonSharedKey)
	}
}

// deviceSeen follows where a peer that holds a seat was read to be; spoke says it sent something
// since the reading at before.
func (m *Manager) deviceSeen(cur *managed, p Peer, at netip.AddrPort, spoke bool, before time.Time) {
	key := p.PublicKey
	d := cur.devices[key]
	if !at.IsValid() {
		return
	}
	if d == nil {
		cur.devices[key] = newDevices(at)
		return
	}
	for from, since := range d.shut {
		if m.now().Sub(since) > shutOutFor {
			delete(d.shut, from)
		}
	}
	if !spoke {
		return
	}
	_, guest := d.guests[at]
	switch {
	case d.home[at]:
		d.last, d.roaming = at, netip.AddrPort{}
		for _, since := range d.guests {
			if since.Before(before) {
				m.tellApart(cur, p, d)
				return
			}
		}
	case guest:
		if m.now().Sub(d.guests[at]) > guestIsHolder {
			shared := d.shared
			cur.devices[key] = newDevices(at)
			cur.devices[key].shared = shared
		}
	case d.roaming == at:
		// Still there without a handshake of its own: it came with the holder's session.
		d.home[at], d.last, d.roaming = true, at, netip.AddrPort{}
	default:
		d.roaming = at
	}
}

// tellApart shuts out the guests of a key whose holder was heard after them, and has the
// server open a session with the holder again, whose last one a guest's handshake replaced.
func (m *Manager) tellApart(cur *managed, p Peer, d *devices) {
	for from := range d.guests {
		logger.Infof("wireguard: %s's key is in use on a second device at %s; the first one at %s keeps it", p.Name, from, d.last)
		m.seats.Refuse(seats.Refusal{Account: p.Name, Protocol: "wireguard", Inbound: cur.inst.Id, Remote: from.Addr().String(), Reason: seats.ReasonSharedKey})
		m.shutOut(cur, d, from)
	}
	d.shared = m.now().Add(sharingRemembered)
	m.billLocked(cur)
	m.removePeerLocked(cur, p.PublicKey)
	if err := m.addPeerLocked(cur, p); err != nil {
		logger.Warningf("wireguard: %v", err)
		return
	}
	m.sendTo(cur, p, d.last)
	if len(p.AllowedIPs) > 0 {
		go m.ask(p.AllowedIPs[0].Addr().String())
	}
}

// sendTo has WireGuard answer a peer at an address until the peer is heard from another.
func (m *Manager) sendTo(cur *managed, p Peer, to netip.AddrPort) {
	if out, err := m.sys.run("", "wg", "set", cur.inst.Interface, "peer", p.PublicKey, "endpoint", to.String()); err != nil {
		logger.Warningf("wireguard: sending %s's replies to %s: %v: %s", p.Name, to, err, out)
	}
}

// shutOut drops what an address sends to the interface's port, renewed while it keeps trying.
func (m *Manager) shutOut(cur *managed, d *devices, from netip.AddrPort) {
	delete(d.guests, from)
	if m.now().Sub(d.shut[from]) < shutOutAgain {
		return
	}
	d.shut[from] = m.now()
	set, element := guardElement(from, cur.inst.ListenPort)
	add := fmt.Sprintf("add element inet %s %s { %s timeout %ds }\n", guardTable, set, element, int(shutOutFor.Seconds()))
	remove := fmt.Sprintf("delete element inet %s %s { %s }\n", guardTable, set, element)
	// An element that is there keeps its old timeout, so it is replaced.
	if out, err := m.sys.run(guardRules+add+remove+add, "nft", "-f", "-"); err != nil {
		logger.Warningf("wireguard: shutting out %s: %v: %s", from, err, out)
	}
}

// letIn forgets who is behind a peer and opens the way to the addresses shut out for it.
func (m *Manager) letIn(cur *managed, key string) {
	d := cur.devices[key]
	delete(cur.devices, key)
	if d == nil || len(d.shut) == 0 {
		return
	}
	var tx strings.Builder
	tx.WriteString(guardRules)
	for from := range d.shut {
		set, element := guardElement(from, cur.inst.ListenPort)
		fmt.Fprintf(&tx, "add element inet %[1]s %[2]s { %[3]s }\ndelete element inet %[1]s %[2]s { %[3]s }\n", guardTable, set, element)
	}
	if out, err := m.sys.run(tx.String(), "nft", "-f", "-"); err != nil {
		logger.Warningf("wireguard: letting an address in again: %v: %s", err, out)
	}
}

func guardElement(from netip.AddrPort, port int) (set, element string) {
	set = "shut4"
	if from.Addr().Is6() {
		set = "shut6"
	}
	return set, fmt.Sprintf("%s . %d . %d", from.Addr(), from.Port(), port)
}

// Adding what is there changes nothing, so every transaction starts with the table.
const guardRules = `add table inet ` + guardTable + `
add set inet ` + guardTable + ` shut4 { type ipv4_addr . inet_service . inet_service; flags timeout; }
add set inet ` + guardTable + ` shut6 { type ipv6_addr . inet_service . inet_service; flags timeout; }
add chain inet ` + guardTable + ` input { type filter hook input priority mangle; policy accept; }
flush chain inet ` + guardTable + ` input
add rule inet ` + guardTable + ` input ip saddr . udp sport . udp dport @shut4 drop
add rule inet ` + guardTable + ` input ip6 saddr . udp sport . udp dport @shut6 drop
`
