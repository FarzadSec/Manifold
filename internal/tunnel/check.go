package tunnel

import (
	"bytes"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Check looks at one end from outside the panel, for the command line: whether its link
// or BackPack is there, and how the far end's tunnel address answers a few echoes.
func (m *Manager) Check(t Tunnel, echoes int) TunnelStatus {
	st := TunnelStatus{ID: t.ID}
	if !t.Enabled {
		st.State = StateDisabled
		return st
	}
	if isBackPack(t.Kind) && !childRunningFor(m.configPath(t.ID)) {
		st.State, st.Error = StateDown, "BackPack is not running; the panel starts it, so check that the panel runs"
		return st
	}
	if t.Kind == KindReverse {
		snap, err := readSnapshot(m.metricsPath(t.ID))
		st.RxBytes, st.TxBytes, st.Peer = snap.BytesIn, snap.BytesOut, snap.Peer
		st.State = StateConnecting
		if err == nil && linkedNow(snap, childPIDFor(m.configPath(t.ID)), t.Settings.Port) {
			st.State = StateUp
		}
		if hasReturn(t) && !childRunningFor(m.returnConfigPath(t.ID)) {
			st.State, st.Error = StateDegraded, "BackPack does not run the tunnel for the client end's ports"
		}
		return st
	}
	if _, err := host.read(sysNet(t.Device(), "operstate")); err != nil {
		st.State, st.Error = StateDown, t.Device()+" does not exist; the panel makes it, so check that the panel runs"
		return st
	}
	st.RxBytes, st.TxBytes = interfaceBytes(t.Device())
	peer, err := netip.ParseAddr(t.Settings.PeerIP)
	if err != nil {
		st.State, st.Error = StateError, "the other end's tunnel address is not set"
		return st
	}
	var w window
	for seq := 1; seq <= echoes; seq++ {
		w.add(echoOnce(peer, seq))
	}
	if st.Loss, st.LatencyMs, st.State = judge(&w); !w.everAnswered() {
		// No more echoes follow that could still find it coming up.
		st.State = StateDown
	}
	return st
}

// echoOnce sends one echo through the tunnel; tests replace it, since ICMP sockets
// need privileges a test runner may not have.
var echoOnce = icmpEcho

// judge turns a window of echoes into the loss, latency and state the panel shows.
func judge(w *window) (loss, latencyMs float64, state string) {
	loss, rtt, recentLost, total := w.summary()
	latencyMs = float64(rtt.Microseconds()) / 1000
	switch {
	case recentLost >= lostInARow:
		state = StateDown
	// Its first echoes may leave before the far end is there: nothing is known until one answers.
	case total == 0 || loss >= 99.9:
		state = StateConnecting
	// One echo lost of the first few is no rate yet.
	case (loss >= 20 && loss*float64(total) >= 100*lostInARow) || rtt.Milliseconds() > 800:
		state = StateDegraded
	default:
		state = StateUp
	}
	return loss, latencyMs, state
}

var stateRank = map[string]int{StateUp: 3, StateDegraded: 2, StateConnecting: 1}

// judgePaths measures each probed protocol and picks the best working one for the end's own
// state, latency and loss: a tunnel that still carries one protocol is up, and says which.
func judgePaths(paths []*pathProbe) (out []PathStatus, best PathStatus, silent []string) {
	answered := false
	for _, p := range paths {
		ps := PathStatus{Proto: p.proto, Samples: p.window.samples()}
		ps.Loss, ps.LatencyMs, ps.State = judge(&p.window)
		out = append(out, ps)
		answered = answered || p.window.everAnswered()
		if len(out) == 1 || better(ps, best) {
			best = ps
		}
	}
	for _, p := range paths {
		if answered && !p.window.everAnswered() && len(p.window.samples()) >= 3 {
			silent = append(silent, strings.ToUpper(p.proto))
		}
	}
	return out, best, silent
}

func better(a, b PathStatus) bool {
	if stateRank[a.State] != stateRank[b.State] {
		return stateRank[a.State] > stateRank[b.State]
	}
	if a.Loss != b.Loss {
		return a.Loss < b.Loss
	}
	return a.LatencyMs < b.LatencyMs
}

// silentHint says why a protocol may never have answered while another did.
func silentHint(silent []string) string {
	return fmt.Sprintf("%s probes get no answer from the other end: it may run an older panel, or its firewall drops port %d",
		strings.Join(silent, " and "), HealthPort)
}

// childRunningFor reports whether a process runs on this BackPack config.
func childRunningFor(config string) bool { return childPIDFor(config) > 0 }

// childPIDFor finds the process that runs on this BackPack config, 0 when none does.
func childPIDFor(config string) int {
	if abs, err := filepath.Abs(config); err == nil {
		config = abs
	}
	// The NUL ends the argument, so a config's path does not match a longer one it begins.
	arg := append([]byte(config), 0)
	procs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, p := range procs {
		raw, err := os.ReadFile(p)
		if err == nil && bytes.Contains(raw, arg) {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(p)))
			return pid
		}
	}
	return 0
}
