package browserproxy

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
	"github.com/mhsanaei/3x-ui/v3/internal/upkeep"
)

// Traffic is what one account used on one inbound since the previous collection.
type Traffic struct {
	Tag   string
	Email string
	Up    int64
	Down  int64
}

type running struct {
	*server
	structure string
	users     []User
}

type account struct{ tag, email string }

// Manager owns the running proxies, keyed by inbound id.
type Manager struct {
	mu      sync.Mutex
	servers map[int]*running
	// owed is what the sessions of stopped proxies used and the next collection hands over.
	owed   map[account]usage
	routes map[string]int
	upkeep *upkeep.Tracker
	seats  *seats.Ledger
	speeds *speeds
	// signedOut are the browsers whose login no longer counts, by who said so.
	signedOut map[Judge]Browsers
}

// Browsers are signed-in browsers, by account and device tag.
type Browsers map[string][]string

// Judge is who says that a browser is no longer signed in: the panel that gave it its login.
type Judge int

const (
	ThisPanel Judge = iota
	MasterPanel
)

var manager = newManager(seats.Local())

// GetManager returns the process-wide manager.
func GetManager() *Manager { return manager }

func newManager(ledger *seats.Ledger) *Manager {
	return &Manager{
		servers: map[int]*running{}, owed: map[account]usage{}, upkeep: upkeep.New(), seats: ledger, signedOut: map[Judge]Browsers{},
		speeds: &speeds{by: map[string]*speed{}},
	}
}

// Ensure makes the inbound's proxy run with this configuration. A changed account set is applied
// to the live one; anything else starts it anew.
func (m *Manager) Ensure(inst Instance) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.updateLocked(inst) {
		return nil
	}
	return m.startLocked(inst)
}

func (m *Manager) updateLocked(inst Instance) bool {
	cur := m.servers[inst.Id]
	if cur == nil || !cur.alive() || cur.structure != inst.structure() {
		return false
	}
	if !slices.Equal(cur.users, inst.Users) {
		cur.setUsers(inst.Users)
		cur.users = inst.Users
	}
	cur.tag = inst.Tag
	return true
}

func (m *Manager) startLocked(inst Instance) error {
	m.stopLocked(inst.Id)
	s, err := start(inst, m.seats, m.speeds)
	if err != nil {
		m.upkeep.Failed(inst.Id, inst.structure(), err)
		return err
	}
	s.socksPort.Store(int64(m.routes[inst.Tag]))
	s.setSignedOut(m.signedOut)
	m.servers[inst.Id] = &running{server: s, structure: inst.structure(), users: inst.Users}
	m.upkeep.Started(inst.Id, inst.structure())
	logger.Infof("browser: inbound %d is serving port %d", inst.Id, inst.Port)
	return nil
}

func (m *Manager) stopLocked(id int) bool {
	cur, ok := m.servers[id]
	if !ok {
		return false
	}
	delete(m.servers, id)
	cur.stop()
	used, _ := cur.drain()
	for email, u := range used {
		key := account{cur.tag, email}
		m.owed[key] = usage{m.owed[key].up + u.up, m.owed[key].down + u.down}
	}
	return true
}

// Remove stops and forgets the proxy of an inbound.
func (m *Manager) Remove(id int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.upkeep.Forget(id)
	if m.stopLocked(id) {
		logger.Infof("browser: stopped the proxy of inbound %d", id)
	}
}

// Reconcile drives the running set toward desired, which also revives a proxy that stopped by itself.
func (m *Manager) Reconcile(desired []Instance) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := make(map[int]bool, len(desired))
	for _, inst := range desired {
		want[inst.Id] = true
	}
	for id := range m.servers {
		if !want[id] {
			m.stopLocked(id)
		}
	}
	for _, f := range m.upkeep.Failures() {
		if !want[f.InboundID] {
			m.upkeep.Forget(f.InboundID)
		}
	}
	for _, inst := range desired {
		if m.updateLocked(inst) {
			continue
		}
		if cur := m.servers[inst.Id]; cur != nil && !cur.alive() {
			failure := cur.failure
			if failure == nil {
				failure = errors.New("the proxy stopped by itself")
			}
			m.stopLocked(inst.Id)
			m.upkeep.Failed(inst.Id, inst.structure(), failure)
		}
		if m.upkeep.Due(inst.Id, inst.structure()) {
			if err := m.startLocked(inst); err != nil {
				logger.Warningf("browser: inbound %d: %v", inst.Id, err)
			}
		}
	}
	served := map[string]bool{}
	for _, inst := range desired {
		for _, u := range inst.Users {
			served[strings.ToLower(u.Name)] = true
		}
	}
	m.speeds.keep(served)
}

// Known returns the browsers that used a login here lately, to ask the panel that gave it.
func (m *Manager) Known() Browsers {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := Browsers{}
	for _, cur := range m.servers {
		cur.mu.Lock()
		for _, of := range cur.devices {
			for tag, d := range of {
				if !slices.Contains(out[d.user], tag) {
					out[d.user] = append(out[d.user], tag)
				}
			}
		}
		cur.mu.Unlock()
	}
	return out
}

// SetSignedOut replaces what judge says of the known browsers: the logins of those named end now.
func (m *Manager) SetSignedOut(judge Judge, browsers Browsers) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(browsers) == 0 && len(m.signedOut[judge]) == 0 {
		return
	}
	m.signedOut[judge] = browsers
	for _, cur := range m.servers {
		cur.setSignedOut(m.signedOut)
	}
}

// SetRoutes says, by inbound tag, at which loopback port the core takes the traffic of the inbounds
// its routing rules name; the others go out from this server directly.
func (m *Manager) SetRoutes(ports map[string]int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.routes = ports
	for _, cur := range m.servers {
		cur.socksPort.Store(int64(ports[cur.tag]))
	}
}

// StopAll stops every proxy; what the sessions used is there for one more CollectTraffic.
func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.servers {
		m.stopLocked(id)
	}
}

// Failures lists the inbounds whose proxy is down, and why.
func (m *Manager) Failures() []upkeep.Failure { return m.upkeep.Failures() }

// CollectTraffic returns each account's usage since the previous call and who is connected now.
func (m *Manager) CollectTraffic() ([]Traffic, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Traffic
	var online []string
	for key, u := range m.owed {
		out = append(out, Traffic{Tag: key.tag, Email: key.email, Up: u.up, Down: u.down})
	}
	clear(m.owed)
	for _, cur := range m.servers {
		used, connected := cur.drain()
		for email, u := range used {
			out = append(out, Traffic{Tag: cur.tag, Email: email, Up: u.up, Down: u.down})
		}
		online = append(online, connected...)
	}
	return out, online
}

// Unbilled returns the bytes each account used since the last collection.
func (m *Manager) Unbilled() map[string]int64 {
	out := map[string]int64{}
	m.each(func(_ string, sess *session) {
		if n := sess.up.Load() + sess.down.Load() - sess.billedUp - sess.billedDown; n > 0 {
			out[sess.user] += n
		}
	})
	return out
}

// LiveCounters returns every session's byte counts, without taking anything from billing.
func (m *Manager) LiveCounters() []livespeed.Counter {
	var out []livespeed.Counter
	now := time.Now()
	m.each(func(tag string, sess *session) {
		out = append(out, livespeed.Counter{Key: sess.seat, Inbound: tag, Email: sess.user, Up: sess.up.Load(), Down: sess.down.Load(), At: now})
	})
	return out
}

func (m *Manager) each(visit func(tag string, sess *session)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, cur := range m.servers {
		cur.mu.Lock()
		for _, sess := range cur.sessions {
			visit(cur.tag, sess)
		}
		cur.mu.Unlock()
	}
}
