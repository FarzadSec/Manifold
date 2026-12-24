package tunnel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// ErrNoBackPack is returned when the package that brings the backpack program is not installed.
var ErrNoBackPack = errors.New("tunnel: the backpack program is missing from the bin folder; reinstall Manifold")

// BackPackPath is where the panel keeps the unmodified BackPack release binary.
var BackPackPath = func() string {
	return filepath.Join(config.GetBinFolderPath(), "backpack-linux-"+runtime.GOARCH)
}

// BackPack2Path is the v2 release beside it. v2 dropped engines that saved tunnels run on, and
// speaks another wire, so both are kept and each tunnel names its own.
var BackPack2Path = func() string {
	return filepath.Join(config.GetBinFolderPath(), "backpack2-linux-"+runtime.GOARCH)
}

// Binary is the BackPack release this end runs on.
func (t Tunnel) Binary() string {
	if t.onV2() {
		return BackPack2Path()
	}
	return BackPackPath()
}

// tomlString writes a TOML basic string; JSON's escapes are all valid there.
func tomlString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func tomlList(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = tomlString(item)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// mappings renders forwards in BackPack's port syntax; reverse and direct tunnels name the
// loopback of the far end, or the machine behind it, a layer-3 one leaves the host to mean the peer.
func mappings(forwards []PortForward, loopback bool) []string {
	out := make([]string, 0, len(forwards))
	for _, f := range switchedOn(forwards) {
		target := f.Listen
		if f.Target != "" {
			target = f.Target
		}
		switch {
		case loopback && f.Host == "" && target == f.Listen && strings.Contains(target, "-"):
			out = append(out, f.Listen)
		case loopback:
			out = append(out, eachPort("", f, target)...)
		case f.Host == "" && f.Target != "":
			out = append(out, f.Listen+"="+target)
		default:
			// For another machine the port crosses as it is: the far end sends it on from there.
			out = append(out, f.Listen)
		}
	}
	return out
}

// eachPort names every port of a forward, on one address or on all, with its own target: BackPack hands
// the text after the = to the client end as it is, and v2 stops at a range on an address.
func eachPort(on string, f PortForward, target string) []string {
	from, err := parsePorts(f.Listen)
	to, terr := parsePorts(target)
	if err != nil || terr != nil {
		return nil
	}
	host := f.Host
	if host == "" {
		host = "127.0.0.1"
	}
	out := make([]string, 0, from.high-from.low+1)
	for i := range from.high - from.low + 1 {
		out = append(out, on+strconv.Itoa(from.low+i)+"="+hostPort(host, strconv.Itoa(to.low+i)))
	}
	return out
}

func acceptsUDP(forwards []PortForward) bool {
	for _, f := range switchedOn(forwards) {
		if f.Proto == ProtoBoth || f.Proto == ProtoUDP {
			return true
		}
	}
	return false
}

// hasReturn reports whether a reverse tunnel carries client end ports, which BackPack
// exposes on one side of a tunnel only: they travel through a second one, the return tunnel.
func hasReturn(t Tunnel) bool {
	return t.MapsPorts() && len(switchedOn(t.Settings.ReverseForwards)) > 0
}

// HasReturn reports whether a tunnel's client end ports need the second tunnel.
func (t Tunnel) HasReturn() bool { return hasReturn(t) }

// ReturnPort is where the return tunnel listens, beside the tunnel's own port.
func ReturnPort(port int) int {
	if port < 65535 {
		return port + 1
	}
	return port - 1
}

// returnToken gives the return tunnel a secret of its own, which both ends derive alike.
func returnToken(token string) string {
	sum := sha256.Sum256([]byte("manifold-return-tunnel:" + token))
	return hex.EncodeToString(sum[:24])
}

// returnTransport is the return tunnel's transport: the tunnel's own when the relay dials;
// when the client end dials, the nearest one of BackPack's direct tunnel, which is muxed already.
func returnTransport(t Tunnel) (string, bool) {
	tr := t.Settings.Transport
	if dialerOf(t) == RoleServer {
		return tr, true
	}
	switch tr {
	case "tcp", "tcpmux":
		return "tcp", true
	case "ws", "wsmux":
		return "ws", true
	case "wss", "wssmux":
		return "wss", true
	case "stealth":
		return "stealth", true
	}
	return "", false
}

// extraPorts are mappings a relay end serves beside its own forwards, and what they carry.
type extraPorts struct {
	mappings []string
	tcp, udp bool
}

// reverseCarries says which protocols a reverse relay end forwards: the udp transport only UDP,
// the others TCP, and UDP as well once accept_udp is on.
func reverseCarries(t Tunnel, extra extraPorts) (tcp, udp bool) {
	if t.onV2() {
		x := exposureOf(t, t.Exposed(), extra, true)
		return x.tcp, x.udp
	}
	if t.Settings.Transport == "udp" {
		return false, true
	}
	return true, acceptsUDP(t.Exposed()) || extra.udp
}

// served is what an end exposing forwards serves: their mappings, then the panel's own.
func served(forwards []PortForward, extra extraPorts) ([]string, bool) {
	return append(mappings(forwards, true), extra.mappings...), acceptsUDP(forwards) || extra.udp
}

// renderBackPack writes the configuration of one end, as `backpack -c` reads it.
func renderBackPack(t Tunnel) string { return renderBackPackWith(t, extraPorts{}, endFiles{}) }

func renderBackPackWith(t Tunnel, extra extraPorts, at endFiles) string {
	s := t.Settings
	ports, udp := served(s.Forwards, extra)
	switch {
	case t.onV2():
		return renderV2(t, extra, at)
	case t.Kind == KindL3:
		return renderL3(t)
	case dialerOf(t) == RoleServer:
		return renderDirect(t, t.Role == RoleServer, s.Port, s.Token, s.Transport, ports, udp)
	}
	return renderReverse(t, t.Role == RoleServer, s.Port, s.Token, s.Transport, ports, udp, s.ProxyProtocol)
}

// renderReturn writes the return tunnel's configuration, "" when the end has none. The side
// that dials the tunnel dials this one too; the client end exposes the ports.
func renderReturn(t Tunnel) string {
	if !hasReturn(t) {
		return ""
	}
	if t.onV2() {
		return renderReturnV2(t)
	}
	s := t.Settings
	transport, _ := returnTransport(t)
	port, token, exposes := ReturnPort(s.Port), returnToken(s.Token), t.Role == RoleClient
	ports, udp := served(s.ReverseForwards, extraPorts{})
	if dialerOf(t) == RoleClient {
		return renderDirect(t, exposes, port, token, transport, ports, udp)
	}
	return renderReverse(t, exposes, port, token, transport, ports, udp, false)
}

type tomlWriter struct{ strings.Builder }

func (b *tomlWriter) line(key, value string) { fmt.Fprintf(b, "%s = %s\n", key, value) }

// header starts a configuration; a changed one restarts the tunnel, so the main one keeps its text.
func header(t Tunnel, port int) *tomlWriter {
	b := &tomlWriter{}
	what := ""
	if port != t.Settings.Port {
		what = ", the client end's ports"
	}
	fmt.Fprintf(b, "# Written by Manifold for tunnel %d%s. Changes made here are overwritten.\n", t.ID, what)
	return b
}

// renderReverse is BackPack's reverse tunnel: the side with the ports listens and the other dials.
func renderReverse(t Tunnel, exposes bool, port int, token, transport string, ports []string, udp, proxy bool) string {
	b := header(t, port)
	if exposes {
		b.WriteString("[server]\n")
		b.line("bind_addr", tomlString("0.0.0.0:"+strconv.Itoa(port)))
		b.line("transport", tomlString(transport))
		b.line("token", tomlString(token))
		b.line("ports", tomlList(ports))
		b.line("accept_udp", strconv.FormatBool(udp))
		b.line("proxy_protocol", strconv.FormatBool(proxy))
	} else {
		b.WriteString("[client]\n")
		b.line("remote_addr", tomlString(net.JoinHostPort(t.Settings.RemoteAddr, strconv.Itoa(port))))
		b.line("transport", tomlString(transport))
		b.line("token", tomlString(token))
	}
	// The panel owns the host's tuning, and the unit forbids most of it anyway.
	b.line("skip_optz", "true")
	b.line("nodelay", "true")
	b.line("web_port", "0")
	b.line("log_level", tomlString("info"))
	return b.String()
}

// renderDirect is BackPack's direct tunnel: the side with the ports (its "iran") dials the other.
func renderDirect(t Tunnel, exposes bool, port int, token, transport string, ports []string, udp bool) string {
	b := header(t, port)
	b.WriteString("[direct]\n")
	if exposes {
		b.line("role", tomlString("iran"))
		b.line("addr", tomlString(net.JoinHostPort(t.Settings.RemoteAddr, strconv.Itoa(port))))
	} else {
		b.line("role", tomlString("kharej"))
		b.line("addr", tomlString("0.0.0.0:"+strconv.Itoa(port)))
	}
	b.line("token", tomlString(token))
	b.line("transport", tomlString(transport))
	if exposes {
		b.line("ports", tomlList(ports))
		b.line("accept_udp", strconv.FormatBool(udp))
	}
	// Off by default in the direct tunnel, on in the reverse one the panel writes.
	b.line("nodelay", "true")
	return b.String()
}

func renderL3(t Tunnel) string {
	s := t.Settings
	b := header(t, s.Port)
	b.WriteString("[l3]\n")
	if s.Dialer == t.Role {
		b.line("mode", tomlString("dial"))
		b.line("addr", tomlString(net.JoinHostPort(s.RemoteAddr, strconv.Itoa(s.Port))))
	} else {
		b.line("mode", tomlString("listen"))
		b.line("addr", tomlString("0.0.0.0:"+strconv.Itoa(s.Port)))
	}
	b.line("token", tomlString(s.Token))
	b.line("carrier", tomlString(s.Carrier))
	b.line("iface", tomlString(t.Device()))
	b.line("local_ip", tomlString(s.LocalIP))
	b.line("peer_ip", tomlString(s.PeerIP))
	if s.MTU > 0 {
		b.line("mtu", strconv.Itoa(s.MTU))
	}
	if exposed := t.Exposed(); len(exposed) > 0 {
		b.line("ports", tomlList(mappings(exposed, false)))
		b.line("accept_udp", strconv.FormatBool(acceptsUDP(exposed)))
	}
	return b.String()
}

// snapshot is the part of BackPack's metrics file the panel reads.
type snapshot struct {
	Taken     time.Time `json:"taken"`
	BytesIn   uint64    `json:"bytes_in"`
	BytesOut  uint64    `json:"bytes_out"`
	Peer      string    `json:"peer"`
	Connected *bool     `json:"connected"`
}

func readSnapshot(path string) (snapshot, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return snapshot{}, err
	}
	var s snapshot
	err = json.Unmarshal(raw, &s)
	return s, err
}

// logTail keeps the last lines a child wrote, which is where it says why it failed.
type logTail struct {
	mu      sync.Mutex
	label   string
	pending []byte
	last    string
	// fault is the last line it called an error, and when.
	fault   string
	faultAt time.Time
}

// terminalColour is what BackPack colours its log with, noise in a page or a log file.
var terminalColour = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func (w *logTail) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending = append(w.pending, p...)
	for {
		i := bytes.IndexByte(w.pending, '\n')
		if i < 0 {
			break
		}
		if line := strings.TrimSpace(string(terminalColour.ReplaceAll(w.pending[:i], nil))); line != "" {
			w.last = line
			if _, what, found := strings.Cut(line, "[ERROR] "); found {
				w.fault, w.faultAt = what, time.Now()
			}
			logger.Debugf("backpack[%s]: %s", w.label, line)
		}
		w.pending = w.pending[i+1:]
	}
	return len(p), nil
}

func (w *logTail) lastLine() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// recentFault is what the child last called an error, if that was within a minute.
func (w *logTail) recentFault() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Since(w.faultAt) > time.Minute {
		return ""
	}
	return w.fault
}

// child is one running backpack process.
type child struct {
	cmd     *exec.Cmd
	done    chan struct{}
	log     *logTail
	stopped atomic.Bool
	started time.Time
	// crafted is the port whose rules on the host go with the process, 0 for none.
	crafted int
}

// startChild runs BackPack on a configuration, with what the options add to its process.
func startChild(binary, configPath, label string, options ...func(*exec.Cmd)) (*child, error) {
	// BackPack runs in its config's folder, and the service's bin folder is relative to
	// its own: given as they are, both paths would point inside the config's folder.
	binary, err := filepath.Abs(binary)
	if err != nil {
		return nil, err
	}
	if configPath, err = filepath.Abs(configPath); err != nil {
		return nil, err
	}
	c := &child{done: make(chan struct{}), log: &logTail{label: label}, started: time.Now()}
	c.cmd = exec.CommandContext(context.Background(), binary, "-c", configPath)
	c.cmd.Dir = filepath.Dir(configPath)
	out, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	c.cmd.Stdout, c.cmd.Stderr = in, in
	// The child holds the reading end too: with the panel killed, its next line would end it
	// there and then, before it takes its firewall rules and links away.
	c.cmd.ExtraFiles = []*os.File{out}
	c.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	for _, option := range options {
		option(c.cmd)
	}
	err = c.cmd.Start()
	_ = in.Close()
	if err != nil {
		_ = out.Close()
		return nil, err
	}
	read := make(chan struct{})
	go func() {
		defer close(read)
		defer out.Close()
		_, _ = io.Copy(c.log, out)
	}()
	go func() {
		defer close(c.done)
		err := c.cmd.Wait()
		// Its last lines say why; a program it started may keep the pipe open for longer.
		select {
		case <-read:
		case <-time.After(time.Second):
		}
		if err != nil && !c.stopped.Load() {
			logger.Warningf("backpack[%s]: exited: %v: %s", label, err, c.log.lastLine())
		}
	}()
	return c, nil
}

func (c *child) running() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *child) stop() {
	if c.crafted != 0 {
		defer clearCraftedRules(c.crafted)
	}
	if !c.running() {
		return
	}
	c.stopped.Store(true)
	_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
		<-c.done
	}
}

// reapOrphans stops backpack processes a killed panel left running on its configs, and waits
// for them: what they hold and what they set up on the host has to be gone before new ones start.
func reapOrphans(binary, dir string) {
	// /proc names programs and the configurations they were given by absolute paths.
	binary, err := filepath.Abs(binary)
	if err != nil {
		return
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	var left []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == os.Getpid() || !runsProgram(pid, binary) {
			continue
		}
		cmdline, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil || !strings.Contains(string(cmdline), dir+string(filepath.Separator)) {
			continue
		}
		logger.Info("tunnel: stopping backpack process ", pid, " left by a previous run")
		_ = syscall.Kill(pid, syscall.SIGTERM)
		left = append(left, pid)
	}
	gone := func(pid int) bool { return !runsProgram(pid, binary) }
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(50 * time.Millisecond) {
		if left = slices.DeleteFunc(left, gone); len(left) == 0 {
			return
		}
	}
	for _, pid := range left {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// runsProgram reports whether process pid runs binary, also when an update has replaced the file.
func runsProgram(pid int, binary string) bool {
	exe, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
	return err == nil && strings.TrimSuffix(exe, " (deleted)") == binary
}

// linkedNow says whether a BackPack process holds its tunnel: what its snapshot says, and when
// it says nothing, as BackPack's direct tunnel does, whether it has a connection on the port.
func linkedNow(snap snapshot, pid, port int) bool {
	if snap.Connected != nil {
		return *snap.Connected
	}
	return pid > 0 && holdsConnection(pid, port)
}

func (c *child) pid() int {
	if c == nil || c.cmd.Process == nil {
		return 0
	}
	return c.cmd.Process.Pid
}

// holdsConnection reports whether process pid has an established TCP connection to or from port.
func holdsConnection(pid int, port int) bool {
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	fds, err := os.ReadDir(filepath.Join(proc, "fd"))
	if err != nil {
		return false
	}
	sockets := map[string]bool{}
	for _, fd := range fds {
		link, err := os.Readlink(filepath.Join(proc, "fd", fd.Name()))
		if inode, ok := strings.CutPrefix(link, "socket:["); err == nil && ok {
			sockets[strings.TrimSuffix(inode, "]")] = true
		}
	}
	want := fmt.Sprintf("%04X", port)
	for _, table := range []string{"tcp", "tcp6"} {
		raw, err := os.ReadFile(filepath.Join(proc, "net", table))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n")[1:] {
			// sl local_address rem_address st tx:rx tr:when retrnsmt uid timeout inode
			f := strings.Fields(line)
			if len(f) < 10 || f[3] != "01" || !sockets[f[9]] {
				continue
			}
			if strings.HasSuffix(f[1], ":"+want) || strings.HasSuffix(f[2], ":"+want) {
				return true
			}
		}
	}
	return false
}

// withReturn marks an end degraded when the return tunnel carrying its client end ports is not up;
// a reverse tunnel's snapshot says so within thirty seconds of its start.
func (m *Manager) withReturn(e *entry, st TunnelStatus) TunnelStatus {
	r := e.returnPath.child
	if r == nil || st.State != StateUp {
		return st
	}
	if !r.running() {
		st.State, st.Error = StateDegraded, "the tunnel for the client end's ports stopped: "+r.log.lastLine()
		return st
	}
	snap, _ := linkState(e.t, m.returnConfigPath(e.t.ID))
	switch {
	case linkedNow(snap, r.pid(), ReturnPort(e.t.Settings.Port)):
	case time.Since(r.started) > 45*time.Second:
		st.State, st.Error = StateDegraded, "the tunnel for the client end's ports is not connected"
	case e.t.onV2():
		// v2 answers for itself at once, so an end that is not there yet need not pass for up.
		st.State = StateConnecting
	}
	return st
}
