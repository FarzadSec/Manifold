package l2tp

import (
	"errors"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/upkeep"
)

// hangUpTimeout is what the sessions of a stopped server get to close and to report their totals.
const hangUpTimeout = 3 * time.Second

// hangUp ends the sessions that outlived xl2tpd and waits for the last word of each pppd.
func (c *control) hangUp(timeout time.Duration) {
	told := map[int]bool{}
	for deadline := time.Now().Add(timeout); ; time.Sleep(20 * time.Millisecond) {
		left := 0
		c.mu.Lock()
		for pid := range c.sessions {
			if !c.alive(pid) {
				continue
			}
			left++
			if !told[pid] {
				told[pid] = true
				c.kill(pid)
			}
		}
		c.mu.Unlock()
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			logger.Warningf("l2tp: %d session(s) did not close with their server", left)
			return
		}
	}
}

type account struct{ tag, email string }

// oweLocked keeps what the server's sessions used for the next collection.
func (m *Manager) oweLocked(r *running) {
	used, _ := r.ctl.drain()
	for email, u := range used {
		key := account{r.inst.Tag, email}
		total := m.owed[key]
		total.up += u.up
		total.down += u.down
		m.owed[key] = total
	}
}

// Failures lists the inbound whose server is down or keeps stopping, and why.
func (m *Manager) Failures() []upkeep.Failure { return m.upkeep.Failures() }

// watch restarts a server whose xl2tpd stops by itself, without waiting for the next reconcile.
func (m *Manager) watch(id int, r *running) {
	<-r.daemon.ended()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.servers[id] != r {
		return
	}
	m.buryLocked(id)
	if !m.upkeep.Due(id, r.structural) {
		return
	}
	if err := m.startLocked(r.inst); err != nil {
		logger.Warningf("l2tp: inbound %d: %v", id, err)
	}
}

// buryLocked clears away a server that stopped by itself and notes why.
func (m *Manager) buryLocked(id int) {
	r := m.servers[id]
	m.stopLocked(id)
	reason := "l2tp: xl2tpd stopped by itself"
	if last := r.daemon.lastWords(); last != "" {
		reason += ": " + last
	}
	m.upkeep.Failed(id, r.structural, errors.New(reason))
}
