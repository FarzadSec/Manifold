package openvpn

import (
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
)

// LiveCounters returns the byte counters of every session as OpenVPN last reported them, without
// taking anything from billing. What the server received is the account's upload.
func (m *Manager) LiveCounters() []livespeed.Counter {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []livespeed.Counter
	for _, cur := range m.servers {
		out = cur.ctl.liveCounters(out, cur.tag)
	}
	return out
}

func (c *control) liveCounters(out []livespeed.Counter, tag string) []livespeed.Counter {
	c.mu.Lock()
	defer c.mu.Unlock()
	for cid, s := range c.sessions {
		if s.readAt.IsZero() {
			continue
		}
		out = append(out, livespeed.Counter{
			Key: c.seatID(cid), Inbound: tag, Email: s.user, Up: s.in, Down: s.out,
			At: s.readAt, Every: byteCountInterval * time.Second,
		})
	}
	return out
}
