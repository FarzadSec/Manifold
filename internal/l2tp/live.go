package l2tp

import "github.com/mhsanaei/3x-ui/v3/internal/livespeed"

// LiveCounters reads the ppp interface of every session, without taking anything from billing.
// What the server received from the peer is the account's upload.
func (m *Manager) LiveCounters() []livespeed.Counter {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []livespeed.Counter
	for _, r := range m.servers {
		out = r.ctl.liveCounters(out, r.inst.Tag)
	}
	return out
}

func (c *control) liveCounters(out []livespeed.Counter, tag string) []livespeed.Counter {
	c.mu.Lock()
	defer c.mu.Unlock()
	for pid, s := range c.sessions {
		if s.ifname == "" || !c.alive(pid) {
			continue
		}
		rx, tx, ok := c.counters(s.ifname)
		if !ok {
			continue
		}
		out = append(out, livespeed.Counter{
			Key: c.sessionSeat(pid).ID, Inbound: tag, Email: c.displayNameLocked(s.user), Up: rx, Down: tx, At: c.now(),
		})
	}
	return out
}
