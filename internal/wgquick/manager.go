package wgquick

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
	"github.com/mhsanaei/3x-ui/v3/internal/upkeep"
)

var (
	// ErrNotInstalled is returned when the host lacks the WireGuard tools.
	ErrNotInstalled = errors.New("wireguard: the wg and wg-quick commands are missing; install the wireguard-tools package")
	// ErrForeignConfig is returned for an interface name whose config this panel did not write.
	ErrForeignConfig = errors.New("wireguard: a config with this interface name already exists and is not managed by this inbound")
)

const (
	configDir      = "/etc/wireguard"
	commandTimeout = 30 * time.Second

	// A connected peer renews its handshake about every two minutes.
	onlineWindow = 3 * time.Minute
	// A peer silent this long gives its seat back; clients of limited accounts send a keepalive every 25 s.
	seatIdle = time.Minute
)

// Traffic is what one account used on one inbound since the previous collection.
type Traffic struct {
	Tag   string
	Email string
	Up    int64
	Down  int64
}

// system is the part of the host this package drives; tests substitute a fake.
type system interface {
	run(stdin, name string, args ...string) (string, error)
	has(name string) bool
	linkExists(name string) bool
	readFile(path string) (string, bool)
	writeFile(path, content string) error
	removeFile(path string)
	rename(from, to string) error
	configs(dir string) []string
	// dump is what "wg show <iface> dump" prints; the keys and allowed addresses may be left out.
	dump(iface string) (string, error)
	setPeers(iface string, changes []change) error
	setRoutes(iface string, remove, add []netip.Prefix)
}

type counters struct{ rx, tx int64 }

type usage struct{ up, down int64 }

type managed struct {
	inst         Instance
	structuralFP string
	peers        map[string]Peer
	last         map[string]counters
	unbilled     map[string]usage
	online       []string
	// readAt is when last was read from the interface, zero until it was.
	readAt time.Time

	// owner prefixes this interface's seats; parked peers are kept off it while their account is full.
	owner     string
	parked    map[string]Peer
	heard     map[string]time.Time
	handshake map[string]time.Time
	// A peer's last sign of life came between sure and heard, two readings; the last was at read,
	// and told is what the ledger knows of.
	sure, told map[string]time.Time
	read       time.Time
	// endpoint is where each peer was last read to be.
	endpoint map[string]netip.AddrPort
	// ended peers were disconnected by an admin and stay off until then.
	ended map[string]time.Time
}

// Manager owns the WireGuard interfaces of this panel, keyed by inbound id.
type Manager struct {
	mu           sync.Mutex
	ifaces       map[int]*managed
	dir          string
	sys          system
	now          func() time.Time
	applyEgress  func(owner, device string, dns []string) error
	removeEgress func(owner string)
	seats        *seats.Ledger
	upkeep       *upkeep.Tracker

	// departed holds seats cut by the ledger, true for those an admin ended; their peers' past
	// traffic no longer counts.
	departedMu sync.Mutex
	departed   map[string]bool

	// listen follows the handshakes that reach this host; ask puts a question to a tunnel address.
	listen      func(seen func(knock)) error
	ask         func(address string) bool
	knocking    bool
	knockSecond time.Time
	knockCount  int
}

var (
	managerOnce sync.Once
	manager     *Manager
)

// GetManager returns the process-wide WireGuard manager.
func GetManager() *Manager {
	managerOnce.Do(func() {
		manager = newManager(configDir, osSystem{})
		manager.listen = listenForKnocks
	})
	return manager
}

func newManager(dir string, sys system) *Manager {
	return &Manager{
		ifaces:       map[int]*managed{},
		dir:          dir,
		sys:          sys,
		now:          time.Now,
		applyEgress:  egress.ApplyDevice,
		removeEgress: egress.Remove,
		seats:        seats.Local(),
		upkeep:       upkeep.New(),
		ask:          seats.Ask,
	}
}

// Available reports whether the host has the tools an interface needs.
func (m *Manager) Available() bool {
	return m.sys.has("wg") && m.sys.has("wg-quick")
}

// Ensure makes the inbound's interface match inst: changed peers are applied
// to the live interface, anything else brings it down and up again.
func (m *Manager) Ensure(inst Instance) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ensureLocked(inst)
}

// Failures lists the inbounds whose interface is not up, and why.
func (m *Manager) Failures() []upkeep.Failure { return m.upkeep.Failures() }

// ensureLocked brings the interface in line and remembers how that went.
func (m *Manager) ensureLocked(inst Instance) error {
	fp := inst.structuralFingerprint()
	if err := m.applyLocked(inst, fp); err != nil {
		m.upkeep.Failed(inst.Id, fp, err)
		return err
	}
	m.upkeep.Forget(inst.Id)
	return nil
}

func (m *Manager) applyLocked(inst Instance, structuralFP string) error {
	if !m.Available() {
		return ErrNotInstalled
	}
	path := configPath(m.dir, inst.Interface)
	if content, exists := m.sys.readFile(path); exists {
		if owner, ours := configOwner(content); !ours || owner != inst.Id {
			return fmt.Errorf("%w: %s", ErrForeignConfig, path)
		}
	}
	cur := m.ifaces[inst.Id]
	if cur != nil && cur.inst.Interface != inst.Interface {
		m.stopLocked(inst.Id)
		cur = nil
	}
	if m.upLocked(inst, structuralFP) {
		cur.inst.Tag = inst.Tag
		if !slices.Equal(cur.inst.DNS, inst.DNS) {
			cur.inst.DNS = inst.DNS
			m.openEgress(inst)
		}
		return m.applyPeersLocked(cur, inst)
	}
	return m.startLocked(cur, inst, structuralFP)
}

// upLocked reports whether the inbound's interface is up with these settings.
func (m *Manager) upLocked(inst Instance, structuralFP string) bool {
	cur := m.ifaces[inst.Id]
	return cur != nil && cur.structuralFP == structuralFP && cur.inst.Interface == inst.Interface && m.sys.linkExists(inst.Interface)
}

func (m *Manager) startLocked(cur *managed, inst Instance, structuralFP string) error {
	path := configPath(m.dir, inst.Interface)
	next := &managed{
		inst: inst, structuralFP: structuralFP, last: map[string]counters{}, unbilled: map[string]usage{},
		owner: seats.NewOwner("wireguard", inst.Id), parked: map[string]Peer{}, heard: map[string]time.Time{}, handshake: map[string]time.Time{},
		sure: map[string]time.Time{}, told: map[string]time.Time{}, read: m.now(), endpoint: map[string]netip.AddrPort{}, ended: map[string]time.Time{},
	}
	if cur != nil {
		m.billLocked(cur)
		next.unbilled = cur.unbilled
		// Its peers reconnect to the new interface and take their seats there.
		m.seats.ReleaseAll(cur.owner)
	}
	// wg-quick reads the config it is given, so the old one must still be there to go down.
	if m.sys.linkExists(inst.Interface) {
		if out, err := m.sys.run("", "wg-quick", "down", path); err != nil {
			return fmt.Errorf("wireguard: stopping %s: %w: %s", inst.Interface, err, reasonOf(out))
		}
	}
	if err := m.sys.writeFile(path, renderConfig(inst)); err != nil {
		return err
	}
	if out, err := m.sys.run("", "wg-quick", "up", path); err != nil {
		m.sys.removeFile(path)
		// The entry stays, stopped, so that what it already billed is still collected.
		if cur != nil {
			cur.peers, cur.online = map[string]Peer{}, nil
		}
		return fmt.Errorf("wireguard: starting %s: %w: %s", inst.Interface, err, reasonOf(out))
	}
	next.peers = inst.peersByKey()
	var routed []netip.Prefix
	for _, key := range sortedKeys(next.peers) {
		routed = append(routed, next.peers[key].AllowedIPs...)
	}
	m.sys.setRoutes(inst.Interface, nil, routed)
	m.openEgress(inst)
	m.ifaces[inst.Id] = next
	logger.Infof("wireguard: inbound %d is up as %s on port %d", inst.Id, inst.Interface, inst.ListenPort)
	return nil
}

func (m *Manager) openEgress(inst Instance) {
	if err := m.applyEgress(egressOwner(inst.Id), inst.Interface, inst.DNS); err != nil {
		logger.Warningf("wireguard: inbound %d has no NAT: %v", inst.Id, err)
	}
}

func (m *Manager) applyPeersLocked(cur *managed, inst Instance) error {
	want := inst.peersByKey()
	for key := range cur.parked {
		if next, wanted := want[key]; wanted {
			cur.parked[key] = next
			delete(want, key)
		} else {
			delete(cur.parked, key)
		}
	}
	// A changed limit needs no wg command, only the peer kept as the seat watch reads it.
	for key, next := range want {
		if applied, ok := cur.peers[key]; ok {
			applied.Limit = next.Limit
			cur.peers[key] = applied
		}
	}
	var gone, changed []string
	for _, key := range sortedKeys(cur.peers) {
		if next, kept := want[key]; !kept {
			gone = append(gone, key)
		} else if next.fingerprint() != cur.peers[key].fingerprint() {
			changed = append(changed, key)
		}
	}
	var added []string
	for _, key := range sortedKeys(want) {
		if _, had := cur.peers[key]; !had {
			added = append(added, key)
		}
	}
	renamed := false
	for key, next := range want {
		if old, had := cur.peers[key]; had && old.Name != next.Name {
			renamed = true
		}
	}
	if len(gone)+len(changed)+len(added) == 0 && !renamed {
		return nil
	}
	if len(gone)+len(changed) > 0 {
		m.billLocked(cur)
	}
	set := make([]Peer, 0, len(changed)+len(added))
	for _, key := range append(changed, added...) {
		set = append(set, want[key])
	}
	firstErr := m.changePeersLocked(cur, gone, set)
	for _, key := range gone {
		m.seats.Release(cur.owner + key)
	}
	for key, next := range want {
		if _, applied := cur.peers[key]; applied {
			cur.peers[key] = next
		}
	}
	cur.inst.Peers = inst.Peers
	if err := m.sys.writeFile(configPath(m.dir, inst.Interface), renderConfig(inst)); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (m *Manager) removePeerLocked(cur *managed, key string) {
	if err := m.changePeersLocked(cur, []string{key}, nil); err != nil {
		logger.Warning(err)
	}
}

func (m *Manager) addPeerLocked(cur *managed, p Peer) error {
	return m.changePeersLocked(cur, nil, []Peer{p})
}

// billLocked reads the interface's counters and charges each peer's account
// for their growth since the last reading.
func (m *Manager) billLocked(cur *managed) {
	out, err := m.sys.dump(cur.inst.Interface)
	if err != nil {
		return
	}
	cur.online = cur.online[:0]
	cur.readAt = m.now()
	before := cur.read
	cur.read = cur.readAt
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for _, row := range lines[min(1, len(lines)):] {
		fields := strings.Split(row, "\t")
		if len(fields) < 8 {
			continue
		}
		p, known := cur.peers[fields[0]]
		if !known {
			continue
		}
		handshake, errH := strconv.ParseInt(fields[4], 10, 64)
		rx, errRx := strconv.ParseInt(fields[5], 10, 64)
		tx, errTx := strconv.ParseInt(fields[6], 10, 64)
		if errH != nil || errRx != nil || errTx != nil {
			continue
		}
		if handshake > 0 && m.now().Sub(time.Unix(handshake, 0)) <= onlineWindow {
			cur.online = append(cur.online, p.Name)
		}
		if handshake > 0 {
			cur.handshake[p.PublicKey] = time.Unix(handshake, 0)
		}
		last := cur.last[p.PublicKey]
		// Counters that went backwards belong to a peer that was set anew.
		if rx < last.rx || tx < last.tx {
			last = counters{}
		}
		if rx > last.rx {
			cur.heard[p.PublicKey], cur.sure[p.PublicKey] = m.now(), before
		}
		// "(none)" before the first handshake.
		cur.endpoint[p.PublicKey], _ = netip.ParseAddrPort(fields[2])
		cur.last[p.PublicKey] = counters{rx: rx, tx: tx}
		if up, down := rx-last.rx, tx-last.tx; up > 0 || down > 0 {
			total := cur.unbilled[p.Name]
			total.up += up
			total.down += down
			cur.unbilled[p.Name] = total
		}
	}
}

func (m *Manager) stopLocked(id int) {
	cur, ok := m.ifaces[id]
	if !ok {
		return
	}
	m.billLocked(cur)
	m.downLocked(id, cur.inst.Interface)
	m.seats.ReleaseAll(cur.owner)
	cur.parked = map[string]Peer{}
	// What was just billed is still owed to the accounts; keep it for the next collection.
	if len(cur.unbilled) > 0 {
		cur.peers = map[string]Peer{}
		cur.online = nil
		return
	}
	delete(m.ifaces, id)
}

func (m *Manager) downLocked(id int, iface string) {
	path := configPath(m.dir, iface)
	if m.sys.linkExists(iface) {
		if out, err := m.sys.run("", "wg-quick", "down", path); err != nil {
			logger.Warningf("wireguard: stopping %s: %v: %s", iface, err, reasonOf(out))
		}
	}
	m.sys.removeFile(path)
	m.removeEgress(egressOwner(id))
}

// Remove stops and forgets the interface of an inbound.
func (m *Manager) Remove(id int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.upkeep.Forget(id)
	if cur, ok := m.ifaces[id]; ok && m.running(cur) {
		m.stopLocked(id)
		logger.Infof("wireguard: stopped the interface of inbound %d", id)
	}
}

func (m *Manager) running(cur *managed) bool {
	_, exists := m.sys.readFile(configPath(m.dir, cur.inst.Interface))
	return exists
}

// Reconcile drives the interfaces toward desired: it stops the ones no longer
// wanted, including those a previous run left behind, and ensures the rest.
func (m *Manager) Reconcile(desired []Instance) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := make(map[int]struct{}, len(desired))
	for _, inst := range desired {
		want[inst.Id] = struct{}{}
	}
	ids := make([]int, 0, len(m.ifaces))
	for id := range m.ifaces {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if _, ok := want[id]; !ok && m.running(m.ifaces[id]) {
			m.stopLocked(id)
		}
	}
	for _, path := range m.sys.configs(m.dir) {
		content, _ := m.sys.readFile(path)
		id, ours := configOwner(content)
		if _, wanted := want[id]; !ours || wanted {
			continue
		}
		m.downLocked(id, strings.TrimSuffix(filepath.Base(path), ".conf"))
	}
	for _, f := range m.upkeep.Failures() {
		if _, ok := want[f.InboundID]; !ok {
			m.upkeep.Forget(f.InboundID)
		}
	}
	for _, inst := range desired {
		fp := inst.structuralFingerprint()
		// Only bringing an interface up is paced; one that is up takes its peers on every tick.
		if !m.upLocked(inst, fp) && !m.upkeep.Due(inst.Id, fp) {
			continue
		}
		if err := m.ensureLocked(inst); err != nil {
			logger.Warningf("wireguard: inbound %d: %v", inst.Id, err)
		}
	}
}

// StopAll brings every interface down; a stopped panel enforces no limit, so nothing may keep serving.
func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, cur := range m.ifaces {
		if m.running(cur) {
			m.stopLocked(id)
		}
	}
}

// CollectTraffic returns each account's usage since the previous call and the
// accounts whose peers are connected right now.
func (m *Manager) CollectTraffic() ([]Traffic, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Traffic
	var online []string
	for id, cur := range m.ifaces {
		stopped := !m.running(cur)
		if !stopped {
			m.billLocked(cur)
			online = append(online, cur.online...)
		}
		for email, u := range cur.unbilled {
			out = append(out, Traffic{Tag: cur.inst.Tag, Email: email, Up: u.up, Down: u.down})
		}
		cur.unbilled = map[string]usage{}
		if stopped {
			delete(m.ifaces, id)
		}
	}
	return out, online
}

// Unbilled returns the bytes each account used since the last collection.
func (m *Manager) Unbilled() map[string]int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]int64{}
	for _, cur := range m.ifaces {
		for email, u := range cur.unbilled {
			out[email] += u.up + u.down
		}
	}
	return out
}

// HasRunning reports whether any interface is up.
func (m *Manager) HasRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, cur := range m.ifaces {
		if m.running(cur) {
			return true
		}
	}
	return false
}

// reasonOf is the last line of wg-quick's output that is not a command it says it runs; after
// a failure the last of those is only its own cleaning up.
func reasonOf(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for _, line := range slices.Backward(lines) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "[#]") {
			return line
		}
	}
	return lines[len(lines)-1]
}

type osSystem struct{}

func (osSystem) run(stdin, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

func (osSystem) has(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func (osSystem) linkExists(name string) bool {
	_, err := os.Stat("/sys/class/net/" + name)
	return err == nil
}

func (osSystem) readFile(path string) (string, bool) {
	content, err := os.ReadFile(path)
	return string(content), err == nil
}

func (osSystem) writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o600)
}

func (osSystem) removeFile(path string) { _ = os.Remove(path) }

func (osSystem) rename(from, to string) error { return os.Rename(from, to) }

func (osSystem) configs(dir string) []string {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.conf"))
	return paths
}

// WatchSeats gives connected peers their accounts' seats and keeps the peers of a full
// account off every interface but the ones it is connected on, so a handshake never gets in.
func (m *Manager) WatchSeats() {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]int, 0, len(m.ifaces))
	watched := false
	for id, cur := range m.ifaces {
		if m.running(cur) {
			ids = append(ids, id)
			watched = watched || cur.limited()
		}
	}
	if watched {
		m.watchKnocks()
	}
	slices.Sort(ids)
	limits := map[string]int{}
	for _, id := range ids {
		cur := m.ifaces[id]
		m.billLocked(cur)
		m.claimSeatsLocked(cur, limits)
	}
	// A lowered limit cuts the account's newest seats; a WireGuard one is then held off below.
	for _, account := range sortedAccounts(limits) {
		m.seats.Limit(account, limits[account])
	}
	for _, id := range ids {
		m.gateLocked(m.ifaces[id])
	}
}

func (m *Manager) claimSeatsLocked(cur *managed, limits map[string]int) {
	now := m.now()
	for _, key := range sortedKeys(cur.peers) {
		p := cur.peers[key]
		limits[p.Name] = p.Limit
		id := cur.owner + key
		if left, ended := m.takeDeparted(id); left {
			delete(cur.heard, key)
			if ended {
				cur.ended[key] = now.Add(endedFor)
			}
		}
		heard, handshake := cur.heard[key], cur.handshake[key]
		if heard.IsZero() || now.Sub(heard) >= seatIdle || now.Sub(handshake) > onlineWindow {
			m.seats.Release(id)
			continue
		}
		if !m.seats.Take(m.holdOf(cur, p, cur.endpoint[key]), p.Limit, 0) {
			continue
		}
		if len(p.AllowedIPs) > 0 {
			m.seats.Confirm(id, p.AllowedIPs[0].Addr().String())
		}
		if heard.After(cur.told[key]) {
			cur.told[key] = heard
			m.seats.Heard(id, cur.sure[key])
		}
	}
}

func (m *Manager) gateLocked(cur *managed) {
	for _, key := range sortedKeys(cur.peers) {
		p, id := cur.peers[key], cur.owner+key
		if m.kept(cur, key) || p.Limit > 0 && !m.seats.Holds(id) && m.seats.Others(p.Name, id) >= p.Limit {
			m.removePeerLocked(cur, key)
			delete(cur.heard, key)
			delete(cur.handshake, key)
			cur.parked[key] = p
		}
	}
	for _, key := range sortedKeys(cur.parked) {
		p := cur.parked[key]
		if m.kept(cur, key) || p.Limit > 0 && m.seats.Others(p.Name, cur.owner+key) >= p.Limit {
			continue
		}
		if err := m.addPeerLocked(cur, p); err != nil {
			logger.Warningf("wireguard: %v", err)
			continue
		}
		delete(cur.parked, key)
		delete(cur.ended, key)
	}
}

func sortedAccounts(limits map[string]int) []string {
	out := make([]string, 0, len(limits))
	for account := range limits {
		out = append(out, account)
	}
	slices.Sort(out)
	return out
}

// markDeparted runs as a ledger kick, possibly under m.mu, so it takes a lock of its own.
func (m *Manager) markDeparted(id string, ended bool) {
	m.departedMu.Lock()
	defer m.departedMu.Unlock()
	if m.departed == nil {
		m.departed = map[string]bool{}
	}
	m.departed[id] = ended
}

func (m *Manager) takeDeparted(id string) (left, ended bool) {
	m.departedMu.Lock()
	defer m.departedMu.Unlock()
	ended, left = m.departed[id]
	delete(m.departed, id)
	return left, ended
}
