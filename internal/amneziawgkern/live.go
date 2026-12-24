package amneziawgkern

import (
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
)

// readEvery is how often the panel's job reads a kernel interface's counters.
const readEvery = 10 * time.Second

// LiveCounters returns every peer's counters from the job's last reading of its interface; tagOf
// names the inbound behind an interface.
func (m *Manager) LiveCounters(collector *Collector, tagOf func(id int) string) []livespeed.Counter {
	var out []livespeed.Counter
	for _, id := range m.ManagedIDs() {
		state, ok := m.TrafficStateFor(id)
		if !ok {
			continue
		}
		out = collector.liveCounters(out, state.Name, tagOf(id))
	}
	return out
}

func (c *Collector) liveCounters(out []livespeed.Counter, iface, tag string) []livespeed.Counter {
	c.mu.Lock()
	defer c.mu.Unlock()
	at := c.readAt[iface]
	if at.IsZero() {
		return out
	}
	prefix := key(iface, "")
	for k, last := range c.last {
		if !strings.HasPrefix(k, prefix) || c.emails[k] == "" {
			continue
		}
		out = append(out, livespeed.Counter{
			Key: "awg:" + k, Inbound: tag, Email: c.emails[k], Up: last.rx, Down: last.tx, At: at, Every: readEvery,
		})
	}
	return out
}
