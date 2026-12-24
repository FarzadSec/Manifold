package wgquick

import "github.com/mhsanaei/3x-ui/v3/internal/livespeed"

// LiveCounters returns every peer's counters from the interface's last reading, which the seat
// watch repeats every two seconds. What the server received is the account's upload.
func (m *Manager) LiveCounters() []livespeed.Counter {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []livespeed.Counter
	for _, cur := range m.ifaces {
		if cur.readAt.IsZero() {
			continue
		}
		for key, c := range cur.last {
			p, known := cur.peers[key]
			if !known {
				continue
			}
			out = append(out, livespeed.Counter{
				Key: cur.owner + key, Inbound: cur.inst.Tag, Email: p.Name, Up: c.rx, Down: c.tx, At: cur.readAt,
			})
		}
	}
	return out
}
