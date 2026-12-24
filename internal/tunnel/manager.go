package tunnel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/egress"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// States a tunnel reports.
const (
	StateUp         = "up"
	StateDegraded   = "degraded"
	StateDown       = "down"
	StateConnecting = "connecting"
	StateDisabled   = "disabled"
	StateError      = "error"
)

// TunnelStatus is what the panel shows of one tunnel end.
type TunnelStatus struct {
	ID        int     `json:"id" example:"1"`
	State     string  `json:"state" example:"up"`
	Error     string  `json:"error,omitempty" example:""`
	LatencyMs float64 `json:"latencyMs" example:"42.5"`
	Loss      float64 `json:"loss" example:"0"`
	RxBytes   uint64  `json:"rxBytes" example:"1048576"`
	TxBytes   uint64  `json:"txBytes" example:"2097152"`
	Peer      string  `json:"peer,omitempty" example:"198.51.100.7:52011"`
	Since     int64   `json:"since" example:"1763300000000"`
	// Paths is each protocol the end probes on its own; LatencyMs and Loss are the best of them.
	Paths []PathStatus `json:"paths,omitempty"`
}

// PathStatus is how one protocol crosses a tunnel, probed from this end.
type PathStatus struct {
	Proto     string  `json:"proto" example:"udp"`
	State     string  `json:"state" example:"up"`
	LatencyMs float64 `json:"latencyMs" example:"42.5"`
	Loss      float64 `json:"loss" example:"0"`
	// Samples are the window's round trips in ms, oldest first; -1 is an echo that was lost.
	Samples []float64 `json:"samples" example:"[41.8,42.5,-1,43.1]"`
}

// process is one BackPack program kept running on a configuration and the files it names.
type process struct {
	config  string
	child   *child
	exits   int
	retryAt time.Time
}

type entry struct {
	t       Tunnel
	routeFP string
	process
	// returnPath carries a reverse tunnel's client end ports, see hasReturn.
	returnPath process
	prober     *prober
	err        error
	state      string
	since      time.Time
	disabled   bool
	// grouped is what a reverse relay end serves for the groups it is in.
	grouped extraPorts
	// onwardKey and countKey are what applyBeside last installed.
	onwardKey, countKey string
}

// Manager runs the tunnels of this server and watches them.
type Manager struct {
	mu     sync.Mutex
	dir    string
	binary func() string
	// binary2 is BackPack v2, which the ends that name it run on.
	binary2 func() string
	entries map[int]*entry
	reaped  bool
	// groups is what each group's ports were last pointed at.
	groups map[int]*groupRun
	health *echoResponder
	// present is what the host held of these rules at the last reconcile; looked is false when it cannot say.
	present egress.Present
	looked  bool
	// changed tells the service that a tunnel's state moved, so that its groups are looked at now.
	changed chan struct{}
	// healthInput and groupAddrs are what the firewall and the group interface were last given.
	healthInput, groupAddrs string
	// groupAddrsErr is why the group interface could not be given its addresses.
	groupAddrsErr string
	// peersOpen is what the firewall lets in for each tunnel that names the other server.
	peersOpen map[int]string
}

var (
	managerOnce sync.Once
	manager     *Manager
)

// GetManager returns the process-wide tunnel manager.
func GetManager() *Manager {
	managerOnce.Do(func() {
		manager = newManager(filepath.Join(config.GetBinFolderPath(), "tunnels"), BackPackPath)
	})
	return manager
}

func newManager(dir string, binary func() string) *Manager {
	return &Manager{dir: dir, binary: binary, binary2: BackPack2Path, entries: map[int]*entry{}, health: newEchoResponder(HealthPort), healthInput: "-", groupAddrs: "-", changed: make(chan struct{}, 1)}
}

func (m *Manager) configPath(id int) string { return filepath.Join(m.dir, fmt.Sprintf("t%d.toml", id)) }

func (m *Manager) metricsPath(id int) string {
	return filepath.Join(m.dir, fmt.Sprintf("t%d.metrics.json", id))
}

func (m *Manager) returnConfigPath(id int) string {
	return filepath.Join(m.dir, fmt.Sprintf("t%dr.toml", id))
}

// Reconcile makes the running tunnels match desired, the panel's whole list.
func (m *Manager) Reconcile(desired []Tunnel) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.reaped {
		reapOrphans(m.binary(), m.dir)
		reapOrphans(m.binary2(), m.dir)
		m.reaped = true
	}
	m.present, m.looked = lookAtRules()
	m.missGroupsLocked()
	wanted := map[int]bool{}
	for _, t := range desired {
		wanted[t.ID] = true
		e := m.entries[t.ID]
		if e == nil {
			e = &entry{since: time.Now()}
			m.entries[t.ID] = e
		}
		if e.t.Kind != "" && (e.t.Kind != t.Kind || e.t.Role != t.Role) {
			m.teardownLocked(e)
			*e = entry{since: time.Now()}
		}
		e.t = t
		if !t.Enabled {
			m.teardownLocked(e)
			e.disabled = true
			continue
		}
		e.disabled = false
		e.err = m.applyLocked(e)
		if e.err != nil {
			logger.Warning("tunnel ", t.ID, " (", t.Name, "): ", e.err)
		}
	}
	for id, e := range m.entries {
		if !wanted[id] {
			m.teardownLocked(e)
			delete(m.entries, id)
		}
	}
	m.sweepLocked(wanted)
	m.answerProbesLocked()
	m.openPeersLocked()
}

// openHealthInput and closeHealthInput change the host firewall; tests replace them.
var (
	openHealthInput  = egress.OpenInput
	closeHealthInput = egress.CloseInput
)

const healthInputOwner = "tunnelhealth"

// answerProbesLocked has the echo answer the far ends of the running tunnels: on loopback for
// reverse client ends, on each tunnel address, where the firewall lets in the far end's probes.
func (m *Manager) answerProbesLocked() {
	var addrs, peers []netip.Addr
	var allow []netip.Prefix
	for _, e := range m.entries {
		t := e.t
		if e.disabled {
			continue
		}
		if t.MapsPorts() && t.Role == RoleClient {
			addrs = append(addrs, netip.AddrFrom4([4]byte{127, 0, 0, 1}))
		}
		local, err := netip.ParsePrefix(t.Settings.LocalIP)
		peer, perr := netip.ParseAddr(t.Settings.PeerIP)
		if !t.HasInterface() || err != nil || perr != nil {
			continue
		}
		addrs = append(addrs, local.Addr())
		allow = append(allow, local.Masked())
		peers = append(peers, peer)
	}
	slices.SortFunc(addrs, func(a, b netip.Addr) int { return a.Compare(b) })
	m.health.serve(slices.Compact(addrs), allow)
	slices.SortFunc(peers, func(a, b netip.Addr) int { return a.Compare(b) })
	key := fmt.Sprint(peers)
	opening := egress.InputOpening{From: peers, FirstPort: HealthPort, LastPort: HealthPort}
	if key == m.healthInput && (!m.looked || m.present.Opened(healthInputOwner, opening)) {
		return
	}
	m.healthInput = key
	if len(peers) == 0 {
		closeHealthInput(healthInputOwner)
		return
	}
	if err := openHealthInput(healthInputOwner, opening); err != nil {
		logger.Warning("tunnel: letting the far ends' health checks in: ", err)
	}
}

func (m *Manager) applyLocked(e *entry) error {
	t := e.t
	if IsKernel(t.Kind) {
		made, err := ensureLink(t)
		if err != nil {
			return err
		}
		if fp := routeFingerprint(t); made || fp != e.routeFP || m.rulesGone(t) {
			if err := applyRouting(t); err != nil {
				return err
			}
			e.routeFP = fp
		}
	} else if err := m.ensureChild(e); err != nil {
		return err
	}
	if err := e.applyBeside(m.present, m.looked); err != nil {
		return err
	}
	if t.HasInterface() {
		if _, err := netip.ParseAddr(t.Settings.PeerIP); err != nil {
			return err
		}
	}
	m.ensureProber(e)
	return nil
}

// probeTargetOf is what an end can measure: everything through an interface; through a reverse
// tunnel, from the relay end only, each protocol it carries over its health forward.
func probeTargetOf(e *entry) (probeTarget, bool) {
	t := e.t
	switch {
	case t.HasInterface():
		peer, err := netip.ParseAddr(t.Settings.PeerIP)
		if err != nil {
			return probeTarget{}, false
		}
		return probeTarget{icmp: peer, echo: netip.AddrPortFrom(peer, HealthPort), tcp: true, udp: true}, true
	case t.MapsPorts() && t.Role == RoleServer:
		tcp, udp := reverseCarries(t, e.grouped)
		return probeTarget{echo: netip.AddrPortFrom(healthListenAddr(t.ID), HealthPort), tcp: tcp, udp: udp}, true
	}
	return probeTarget{}, false
}

// poke has the service look at the groups again now, from any goroutine.
func (m *Manager) poke() {
	select {
	case m.changed <- struct{}{}:
	default:
	}
}

// Changed delivers when a tunnel's state moved since it was last read.
func (m *Manager) Changed() <-chan struct{} { return m.changed }

func (m *Manager) ensureProber(e *entry) {
	target, ok := probeTargetOf(e)
	if e.prober != nil && (!ok || e.prober.target != target) {
		e.prober.stop()
		e.prober = nil
	}
	if ok && e.prober == nil {
		e.prober = startProber(target, m.poke)
	}
}

// rulesGone reports whether a kernel link's rules are no longer in the host, as after a firewall reload.
func (m *Manager) rulesGone(t Tunnel) bool {
	if !m.looked {
		return false
	}
	return (len(t.Exposed()) > 0 && !m.present.Has(forwardOwner(t.ID), true)) ||
		(t.Role == RoleClient && t.Settings.NAT == NATPreserve && !m.present.Has(replyOwner(t.ID), false))
}

func routeFingerprint(t Tunnel) string {
	raw, _ := json.Marshal([]any{t.Role, t.Settings.PeerIP, t.Settings.NAT, portForwards(t.Exposed()), t.Device()})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// ensureChild keeps the end's backpack processes running on their current configurations.
func (m *Manager) ensureChild(e *entry) error {
	binary := m.binary()
	if e.t.onV2() {
		binary = m.binary2()
	}
	if info, err := os.Stat(binary); err != nil || info.IsDir() {
		return ErrNoBackPack
	}
	for _, tool := range HelpersFor(e.t) {
		if err := helpers.ensure(tool); err != nil {
			return err
		}
	}
	if err := checkFOU(e.t); err != nil {
		return err
	}
	id := e.t.ID
	here, err := onThisServer(e.t)
	if err != nil {
		// A route that is gone for a moment is no reason to say of a running tunnel that it is not.
		if e.child != nil && e.child.running() {
			return nil
		}
		return err
	}
	e.t = here
	rendered := m.configFor(e)
	beside, err := certificateFiles(e.t)
	if err != nil {
		return err
	}
	main := launch{binary: binary, path: m.configPath(id), config: rendered, label: "t" + strconv.Itoa(id), beside: beside, fresh: e.t.onV2(), budget: e.t.onV2(), crafted: e.t.craftedPort()}
	if e.t.crafts() {
		main.claim = e.t.Settings.Token
	}
	if err := m.keepRunning(&e.process, main); err != nil {
		return err
	}
	back := renderReturn(e.t)
	if back == "" {
		m.stopReturn(e)
		return nil
	}
	if err := m.keepRunning(&e.returnPath, launch{binary: binary, path: m.returnConfigPath(id), config: back, label: "t" + strconv.Itoa(id) + "r", fresh: e.t.onV2(), budget: e.t.onV2()}); err != nil {
		return fmt.Errorf("tunnel: the client end's ports: %w", err)
	}
	return nil
}

func (m *Manager) stopReturn(e *entry) {
	if e.returnPath.child != nil {
		e.returnPath.child.stop()
	}
	e.returnPath = process{}
	if e.t.ID != 0 {
		_ = os.Remove(m.returnConfigPath(e.t.ID))
	}
}

// launch is what one BackPack process is started with.
type launch struct {
	binary, path, config, label string
	beside                      files
	// fresh drops the counts a run before left, so they start with the process as the socket's do.
	fresh bool
	// budget holds the process to memoryBudget.
	budget bool
	// claim is the secret of a tunnel whose lock the process is to hold, empty for none.
	claim string
	// crafted is the end's craftedPort.
	crafted int
}

// keepRunning keeps one backpack process running on its configuration and the files beside it,
// waiting longer after each exit so a refused configuration does not spin.
func (m *Manager) keepRunning(e *process, l launch) error {
	rendered := l.config + l.beside.fingerprint()
	if e.child != nil && e.child.running() && rendered == e.config {
		return nil
	}
	if e.child != nil && e.child.running() {
		e.child.stop()
		e.exits = 0
	}
	if e.child != nil && !e.child.running() && rendered == e.config {
		if time.Since(e.child.started) > time.Minute {
			e.exits = 0
		}
		if time.Now().Before(e.retryAt) {
			return fmt.Errorf("tunnel: backpack stopped: %s", e.child.log.lastLine())
		}
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	base := strings.TrimSuffix(l.path, ".toml")
	if l.fresh {
		_ = os.Remove(base + ".metrics.json")
	}
	if err := l.beside.write(base); err != nil {
		return err
	}
	if err := os.WriteFile(l.path, []byte(l.config), 0o600); err != nil {
		return err
	}
	options := childOptions(l.budget)
	if l.claim != "" {
		lock, err := claimPck(l.claim)
		if err != nil {
			logger.Warningf("tunnel: backpack[%s] runs without its lock, which keeps BackPack 2's pck and sni off this server: %v", l.label, err)
		} else {
			defer lock.Close()
			options = append(options, func(cmd *exec.Cmd) { cmd.ExtraFiles = append(cmd.ExtraFiles, lock) })
		}
	}
	c, err := startChild(l.binary, l.path, l.label, options...)
	if err != nil {
		return err
	}
	c.crafted = l.crafted
	e.child, e.config = c, rendered
	go func() {
		<-c.done
		m.poke()
	}()
	e.exits++
	e.retryAt = time.Now().Add(min(time.Duration(e.exits)*5*time.Second, time.Minute))
	return nil
}

// configFor is an end's BackPack configuration with what the panel adds: a reverse relay end
// carries the health forward and the ports of its groups.
func (m *Manager) configFor(e *entry) string {
	base := strings.TrimSuffix(m.configPath(e.t.ID), ".toml")
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	at := endFiles{base: base}
	if !e.t.MapsPorts() || e.t.Role != RoleServer {
		return renderBackPackWith(e.t, extraPorts{}, at)
	}
	extra := e.grouped
	extra.mappings = append([]string{healthMapping(e.t.ID)}, extra.mappings...)
	return renderBackPackWith(e.t, extra, at)
}

func (m *Manager) teardownLocked(e *entry) {
	if e.prober != nil {
		e.prober.stop()
		e.prober = nil
	}
	if e.child != nil {
		e.child.stop()
		e.child = nil
	}
	m.stopReturn(e)
	// A tunnel that is off is torn down at every reconcile: only the first has rules to withdraw.
	ran := e.routeFP != "" || e.onwardKey != "" || e.countKey != ""
	e.config, e.routeFP, e.onwardKey, e.countKey, e.err = "", "", "", "", nil
	if e.t.ID == 0 {
		return
	}
	switch {
	case IsKernel(e.t.Kind):
		removeLink(e.t.Device())
	case e.t.onV2() && carrierV2(e.t.Settings.Carrier).kernel():
		removeBackPackLink(e.t.Device())
	}
	for _, owner := range []string{forwardOwner(e.t.ID), onwardOwner(e.t.ID), countOwner(e.t.ID)} {
		if ran || !m.looked || m.present.Has(owner, false) {
			egress.RemoveTables(owner)
		}
	}
	if ran || !m.looked || m.present.Has(replyOwner(e.t.ID), false) {
		removeReplyRoute(e.t.ID)
	}
	_ = os.Remove(m.configPath(e.t.ID))
	removeBeside(filepath.Join(m.dir, "t"+strconv.Itoa(e.t.ID)))
}

// sweepLocked removes links and tables of tunnels the panel no longer has,
// such as those a previous run left behind when its rows were deleted.
func (m *Manager) sweepLocked(wanted map[int]bool) {
	for id, dev := range panelLinks() {
		if e := m.entries[id]; e == nil || e.disabled || !IsKernel(e.t.Kind) {
			_, _ = host.run("ip", "link", "del", "dev", dev)
		}
	}
	for _, prefix := range []string{"tf", "tr", "th", "tc"} {
		for _, owner := range m.present.Owners(prefix) {
			id, err := strconv.Atoi(strings.TrimPrefix(owner, prefix))
			if err == nil && !wanted[id] {
				egress.RemoveTables(owner)
			}
		}
	}
}

// StopAll stops what dies with the panel and keeps the kernel links, so a
// restart of the panel does not cut the users that cross them.
func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.prober != nil {
			e.prober.stop()
			e.prober = nil
		}
		if e.child != nil {
			e.child.stop()
			e.child = nil
		}
		if e.returnPath.child != nil {
			e.returnPath.child.stop()
			e.returnPath.child = nil
		}
	}
	m.health.close()
}

// RemoveAll withdraws every tunnel of this server, for an uninstall.
func (m *Manager) RemoveAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, e := range m.entries {
		m.teardownLocked(e)
		delete(m.entries, id)
	}
	m.present, m.looked = lookAtRules()
	m.sweepLocked(map[int]bool{})
	for _, owner := range m.present.Owners("tg") {
		removeGroupForwards(owner)
	}
	m.groups = nil
	m.health.close()
	closeHealthInput(healthInputOwner)
	m.healthInput = "-"
	if err := applyGroupAddrs(nil); err != nil {
		logger.Warning("tunnel: removing the group interface: ", err)
	}
	m.groupAddrs = "-"
	_ = os.RemoveAll(m.dir)
}

// Statuses reports every tunnel end the manager knows.
func (m *Manager) Statuses() []TunnelStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TunnelStatus, 0, len(m.entries))
	for id, e := range m.entries {
		st := m.statusLocked(e)
		st.ID = id
		if st.State != e.state {
			e.state, e.since = st.State, time.Now()
		}
		st.Since = e.since.UnixMilli()
		out = append(out, st)
	}
	return out
}

func (m *Manager) statusLocked(e *entry) TunnelStatus {
	t := e.t
	switch {
	case e.disabled:
		return TunnelStatus{State: StateDisabled}
	case e.err != nil:
		return TunnelStatus{State: StateError, Error: e.err.Error()}
	}
	var st TunnelStatus
	if t.HasInterface() {
		st.RxBytes, st.TxBytes = interfaceBytes(t.Device())
	}
	if !IsKernel(t.Kind) {
		if e.child == nil || !e.child.running() {
			msg := ""
			if e.child != nil {
				msg = e.child.log.lastLine()
			}
			return TunnelStatus{State: StateDown, Error: msg}
		}
		if snap, err := linkState(t, m.configPath(t.ID)); err == nil {
			st.Peer = snap.Peer
			if t.MapsPorts() {
				st.RxBytes, st.TxBytes = snap.BytesIn, snap.BytesOut
				switch {
				case linkedNow(snap, e.child.pid(), t.Settings.Port):
					return m.withReturn(e, reverseHealth(st, e.prober))
				case time.Since(e.child.started) < 30*time.Second:
					st.State = StateConnecting
				default:
					st.State, st.Error = StateDown, e.child.log.recentFault()
				}
				return st
			}
		} else if t.MapsPorts() {
			st.State = StateConnecting
			return st
		}
	}
	if e.prober == nil {
		st.State = StateConnecting
		return st
	}
	paths, best, silent := judgePaths(e.prober.paths)
	st.Paths, st.State, st.LatencyMs, st.Loss = paths, best.State, best.LatencyMs, best.Loss
	if len(silent) > 0 {
		st.Error = silentHint(silent)
	}
	if st.State == StateDown && e.child != nil {
		if why := e.child.log.recentFault(); why != "" {
			st.Error = why
		}
	}
	return st
}

// reverseHealth judges a reverse end whose control channel is up by what crosses its health
// forward; a client end, which has none, and a relay end not yet probed go by the channel.
func reverseHealth(st TunnelStatus, p *prober) TunnelStatus {
	st.State = StateUp
	if p == nil {
		return st
	}
	paths, best, silent := judgePaths(p.paths)
	st.Paths = paths
	answered, probed := false, false
	for _, path := range p.paths {
		answered = answered || path.window.everAnswered()
		probed = probed || len(path.window.samples()) > 0
	}
	switch {
	case !probed:
	case !answered:
		st.State = StateDegraded
		st.Error = fmt.Sprintf("the control channel is up, but nothing crosses the tunnel to the client end's health check on port %d: it may run an older panel", HealthPort)
	default:
		st.State, st.LatencyMs, st.Loss = best.State, best.LatencyMs, best.Loss
		if len(silent) > 0 {
			st.Error = silentHint(silent)
		}
	}
	return st
}

func interfaceBytes(dev string) (rx, tx uint64) {
	read := func(name string) uint64 {
		text, err := host.read(sysNet(dev, filepath.Join("statistics", name)))
		if err != nil {
			return 0
		}
		v, _ := strconv.ParseUint(text, 10, 64)
		return v
	}
	return read("rx_bytes"), read("tx_bytes")
}
