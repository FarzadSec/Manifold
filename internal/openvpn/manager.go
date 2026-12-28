package openvpn

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/egress"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/upkeep"
)

const (
	attachTimeout = 5 * time.Second
	readyTimeout  = 15 * time.Second
	// How long a stopped server's last words, its sessions' totals, may take to be read.
	farewellTimeout = time.Second
)

// Traffic is what one account used on one inbound since the previous collection.
type Traffic struct {
	Tag   string
	Email string
	Up    int64
	Down  int64
}

type managed struct {
	proc         *process
	ctl          *control
	files        files
	inst         Instance
	tag          string
	structuralFP string
	usersFP      string
}

func (m *managed) alive() bool {
	if !m.proc.running() {
		return false
	}
	select {
	case <-m.ctl.done:
		return false
	default:
		return true
	}
}

type account struct{ tag, email string }

// Manager owns the running OpenVPN servers, keyed by inbound id.
type Manager struct {
	mu      sync.Mutex
	servers map[int]*managed
	// owed is what stopped servers' sessions used and the next collection hands over.
	owed    map[account]usage
	upkeep  *upkeep.Tracker
	baseDir string
	// swept records that servers left behind by a previous panel run were cleaned up.
	swept bool

	applyEgress  func(owner string, subnet netip.Prefix, dns []string) error
	removeEgress func(owner string)
}

var (
	managerOnce sync.Once
	manager     *Manager
)

// GetManager returns the process-wide OpenVPN manager.
func GetManager() *Manager {
	managerOnce.Do(func() {
		manager = newManager(config.GetBinFolderPath() + "/openvpn")
	})
	return manager
}

func newManager(baseDir string) *Manager {
	return &Manager{
		servers:      map[int]*managed{},
		owed:         map[account]usage{},
		upkeep:       upkeep.New(),
		baseDir:      baseDir,
		applyEgress:  egress.Apply,
		removeEgress: egress.Remove,
	}
}

// Ensure makes the inbound's server run with this configuration: a changed
// account set is applied to the live server, anything else restarts it.
func (m *Manager) Ensure(inst Instance) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	if m.updateLocked(inst) {
		return nil
	}
	m.stopLocked(inst.Id)
	return m.startLocked([]Instance{inst})[inst.Id]
}

func (m *Manager) sweepLocked() {
	if m.swept {
		return
	}
	m.swept = true
	if n := reapOrphans(m.baseDir); n > 0 {
		logger.Warningf("openvpn: stopped %d server(s) left by a previous run", n)
	}
}

// updateLocked applies inst to its live server; false means only a start can.
func (m *Manager) updateLocked(inst Instance) bool {
	cur := m.servers[inst.Id]
	if cur == nil || !cur.alive() || cur.structuralFP != inst.structuralFingerprint() {
		return false
	}
	if usersFP := inst.usersFingerprint(); cur.usersFP != usersFP {
		cur.ctl.setUsers(inst.Users)
		cur.usersFP = usersFP
	}
	cur.inst, cur.tag = inst, inst.Tag
	return true
}

// startLocked starts the servers together, since each spends most of its start waiting.
func (m *Manager) startLocked(insts []Instance) map[int]error {
	started, errs := make([]*managed, len(insts)), make([]error, len(insts))
	var wg sync.WaitGroup
	for i, inst := range insts {
		wg.Go(func() { started[i], errs[i] = m.start(inst) })
	}
	wg.Wait()
	failed := map[int]error{}
	for i, inst := range insts {
		fp := inst.structuralFingerprint()
		if errs[i] != nil {
			m.upkeep.Failed(inst.Id, fp, errs[i])
			failed[inst.Id] = errs[i]
			continue
		}
		cur := started[i]
		cur.inst, cur.tag, cur.structuralFP, cur.usersFP = inst, inst.Tag, fp, inst.usersFingerprint()
		m.servers[inst.Id] = cur
		m.upkeep.Started(inst.Id, fp)
		go m.watch(inst.Id, cur)
		logger.Infof("openvpn: inbound %d is serving %s port %d", inst.Id, inst.Proto, inst.Port)
	}
	return failed
}

// watch restarts a server that stops by itself, without waiting for the next reconcile.
func (m *Manager) watch(id int, cur *managed) {
	select {
	case <-cur.proc.done:
	case <-cur.ctl.done:
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.servers[id] != cur {
		return
	}
	m.buryLocked(id)
	if !m.upkeep.Due(id, cur.structuralFP) {
		return
	}
	if err := m.startLocked([]Instance{cur.inst})[id]; err != nil {
		logger.Warningf("openvpn: inbound %d: %v", id, err)
	}
}

// buryLocked clears away a server that stopped by itself and notes why.
func (m *Manager) buryLocked(id int) {
	cur := m.servers[id]
	m.stopLocked(id)
	m.upkeep.Failed(id, cur.structuralFP, cur.proc.failure("the server stopped by itself"))
}

func (m *Manager) start(inst Instance) (*managed, error) {
	binary, err := FindBinary()
	if err != nil {
		return nil, err
	}
	f := filesIn(m.baseDir, inst.Id)
	if err := f.write(inst); err != nil {
		return nil, err
	}
	if err := m.applyEgress(egressOwner(inst.Id), inst.Subnet, inst.DNS); err != nil {
		f.remove()
		return nil, err
	}
	proc, err := startProcess(binary, f.config, deviceName(inst.Id))
	if err != nil {
		m.removeEgress(egressOwner(inst.Id))
		f.remove()
		return nil, err
	}
	abort := func(err error) (*managed, error) {
		proc.stop()
		m.removeEgress(egressOwner(inst.Id))
		f.remove()
		return nil, err
	}
	conn, ok := attach(f.socket, proc)
	if !ok {
		return abort(proc.failure("the server did not open its management socket"))
	}
	ctl := newControl(conn, inst.Id, inst.Users)
	ctl.proto = inst.Proto
	go ctl.serve()
	select {
	case <-ctl.ready:
	case <-proc.done:
		ctl.close()
		return abort(proc.failure("the server exited while starting"))
	case <-time.After(readyTimeout):
		ctl.close()
		return abort(proc.failure("the server did not come up in time"))
	}
	return &managed{proc: proc, ctl: ctl, files: f}, nil
}

// attach connects to a starting server's management socket.
func attach(socket string, proc *process) (net.Conn, bool) {
	deadline := time.Now().Add(attachTimeout)
	for time.Now().Before(deadline) && proc.running() {
		conn, err := (&net.Dialer{}).DialContext(context.Background(), "unix", socket)
		if err == nil {
			return conn, true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, false
}

// stopLocked stops the servers together and keeps what their sessions still owe.
func (m *Manager) stopLocked(ids ...int) {
	var stopped []*managed
	var wg sync.WaitGroup
	for _, id := range ids {
		cur, ok := m.servers[id]
		if !ok {
			continue
		}
		delete(m.servers, id)
		stopped = append(stopped, cur)
		wg.Go(func() {
			// The panel stays attached: the server reports each session's total as it exits.
			cur.proc.stop()
			select {
			case <-cur.ctl.done:
			case <-time.After(farewellTimeout):
			}
			cur.ctl.close()
			m.removeEgress(egressOwner(id))
			cur.files.remove()
		})
	}
	wg.Wait()
	for _, cur := range stopped {
		used, _ := cur.ctl.drain()
		for email, u := range used {
			key := account{cur.tag, email}
			total := m.owed[key]
			total.up += u.up
			total.down += u.down
			m.owed[key] = total
		}
	}
}

// Remove stops and forgets the server of an inbound.
func (m *Manager) Remove(id int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.upkeep.Forget(id)
	if _, ok := m.servers[id]; ok {
		m.stopLocked(id)
		logger.Infof("openvpn: stopped the server of inbound %d", id)
	}
}

// Reconcile drives the running set toward desired: it stops servers no longer
// wanted and starts or updates the rest, which also revives a crashed one.
func (m *Manager) Reconcile(desired []Instance) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	want := make(map[int]struct{}, len(desired))
	for _, inst := range desired {
		want[inst.Id] = struct{}{}
	}
	var gone []int
	for id := range m.servers {
		if _, ok := want[id]; !ok {
			gone = append(gone, id)
		}
	}
	for _, f := range m.upkeep.Failures() {
		if _, ok := want[f.InboundID]; !ok {
			m.upkeep.Forget(f.InboundID)
		}
	}
	var start []Instance
	for _, inst := range desired {
		if m.updateLocked(inst) {
			continue
		}
		if cur := m.servers[inst.Id]; cur != nil && !cur.alive() {
			m.buryLocked(inst.Id)
		}
		if m.upkeep.Due(inst.Id, inst.structuralFingerprint()) {
			gone = append(gone, inst.Id)
			start = append(start, inst)
		}
	}
	m.stopLocked(gone...)
	for id, err := range m.startLocked(start) {
		logger.Warningf("openvpn: inbound %d: %v", id, err)
	}
}

// StopAll stops every server; a stopped panel enforces no limit, so nothing may keep serving.
// What the sessions used until the end is there for one more CollectTraffic.
func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]int, 0, len(m.servers))
	for id := range m.servers {
		ids = append(ids, id)
	}
	m.stopLocked(ids...)
}

// Failures lists the inbounds whose server is down or keeps stopping, and why.
func (m *Manager) Failures() []upkeep.Failure { return m.upkeep.Failures() }

// CollectTraffic returns each account's usage since the previous call and the
// accounts connected right now.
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
		used, connected := cur.ctl.drain()
		for email, u := range used {
			out = append(out, Traffic{Tag: cur.tag, Email: email, Up: u.up, Down: u.down})
		}
		online = append(online, connected...)
	}
	return out, online
}

// Unbilled returns the bytes each account used since the last collection.
func (m *Manager) Unbilled() map[string]int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]int64{}
	for _, cur := range m.servers {
		cur.ctl.mu.Lock()
		for user, u := range cur.ctl.unbilled {
			out[user] += u.up + u.down
		}
		cur.ctl.mu.Unlock()
	}
	return out
}

// Look has every server report its sessions' counters now instead of at the next interval.
func (m *Manager) Look() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, cur := range m.servers {
		cur.ctl.look()
	}
}

// SessionAddresses returns the tunnel addresses of every live session, by account.
func (m *Manager) SessionAddresses() map[string][]netip.Prefix {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string][]netip.Prefix{}
	for _, cur := range m.servers {
		for user, addrs := range cur.ctl.addresses() {
			out[user] = append(out[user], addrs...)
		}
	}
	return out
}

var sessionHook atomic.Pointer[func()]

// SetSessionHook runs f, outside any lock, whenever a session comes up or goes away.
func SetSessionHook(f func()) { sessionHook.Store(&f) }

func notifySessionsChanged() {
	if f := sessionHook.Load(); f != nil && *f != nil {
		go (*f)()
	}
}

// HasRunning reports whether any server is up.
func (m *Manager) HasRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, cur := range m.servers {
		if cur.alive() {
			return true
		}
	}
	return false
}
