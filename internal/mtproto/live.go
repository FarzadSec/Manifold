package mtproto

import (
	"fmt"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
)

// LiveCounters asks every running mtg for its clients' totals; the billing baseline stays as it is.
func (m *Manager) LiveCounters() []livespeed.Counter {
	type endpoint struct {
		id, port   int
		tag, token string
	}
	m.mu.Lock()
	endpoints := make([]endpoint, 0, len(m.procs))
	for id, cur := range m.procs {
		if cur.proc != nil && cur.proc.IsRunning() {
			endpoints = append(endpoints, endpoint{id: id, port: cur.apiPort, tag: cur.tag, token: cur.apiToken})
		}
	}
	m.mu.Unlock()
	var out []livespeed.Counter
	for _, e := range endpoints {
		users, ok := scrapeStats(e.port, e.token)
		if !ok {
			continue
		}
		at := time.Now()
		for email, u := range users {
			out = append(out, livespeed.Counter{
				Key: fmt.Sprintf("mtproto:%d:%s", e.id, email), Inbound: e.tag, Email: email, Up: u.BytesIn, Down: u.BytesOut, At: at,
			})
		}
	}
	return out
}
