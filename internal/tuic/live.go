package tuic

import (
	"fmt"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
)

// LiveCounters returns what every client moved since its server started: what billing already took
// plus what still waits for it.
func (m *Manager) LiveCounters() []livespeed.Counter {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []livespeed.Counter
	for id, mg := range m.servers {
		if mg.server == nil || !mg.server.IsRunning() {
			continue
		}
		out = mg.server.users.liveCounters(out, id, mg.tag)
	}
	return out
}

// liveCounters holds the lock a collection takes for writing, so no byte is between the two.
func (ur *UserRegistry) liveCounters(out []livespeed.Counter, id int, tag string) []livespeed.Counter {
	ur.mu.RLock()
	defer ur.mu.RUnlock()
	for _, u := range ur.users {
		out = append(out, livespeed.Counter{
			Key: fmt.Sprintf("tuic:%d:%s", id, u.UUIDStr), Inbound: tag, Email: u.Email, At: time.Now(),
			Up: u.Traffic.billedUp + u.Traffic.BytesUp.Load(), Down: u.Traffic.billedDown + u.Traffic.BytesDown.Load(),
		})
	}
	return out
}
