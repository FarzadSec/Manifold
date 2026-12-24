package wgquick

import (
	"net/netip"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

const (
	// A device an admin disconnected is kept off this long, so another one can take its place.
	endedFor = time.Minute
	// Opening a handshake costs a key exchange; more than this many a second are left to WireGuard.
	knocksPerSecond = 200
)

// watchKnocks starts to follow the handshakes that reach this host, once a peer has a limit.
func (m *Manager) watchKnocks() {
	if m.knocking || m.listen == nil {
		return
	}
	m.knocking = true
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

// knocked has the ledger question an account's connections when a peer held off for them asks to
// come in. A peer that is on its interface is WireGuard's alone, from however many places it speaks.
func (m *Manager) knocked(k knock) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, cur := range m.ifaces {
		// Every handshake of the host passes here; most interfaces have nobody held off.
		if cur.inst.ListenPort != k.port || len(cur.parked) == 0 {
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
			m.seats.Claim(m.holdOf(cur, p, k.from), p.Limit)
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
