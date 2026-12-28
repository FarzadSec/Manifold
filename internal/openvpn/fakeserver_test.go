//go:build linux

package openvpn

import (
	"bufio"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestMain lets this test binary stand in for the openvpn program: the manager starts it with
// "--config <file>" as it starts the real one, and it speaks the same management protocol.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "--config" {
		os.Exit(playOpenVPN(os.Args[2]))
	}
	os.Exit(m.Run())
}

var managementLine = regexp.MustCompile(`(?m)^management "([^"]+)" unix$`)

// playOpenVPN serves one connected client, whose counters stand at what the file "client" in
// the server's folder says, and reports them as openvpn does: when it closes the session.
func playOpenVPN(configPath string) int {
	dir := filepath.Dir(configPath)
	note(dir, "start")
	if reason, err := os.ReadFile(filepath.Join(dir, "../refuse")); err == nil {
		fmt.Printf("2026-01-01 00:00:00 %s\n2026-01-01 00:00:00 Exiting due to fatal error\n", reason)
		return 1
	}
	config, err := os.ReadFile(configPath)
	if err != nil {
		return 1
	}
	if _, err := os.Stat(filepath.Join(dir, "../slow")); err == nil {
		time.Sleep(700 * time.Millisecond)
	}
	listener, err := net.Listen("unix", managementLine.FindStringSubmatch(string(config))[1])
	if err != nil {
		return 1
	}
	conn, err := listener.Accept()
	if err != nil {
		return 1
	}
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGTERM)
	fmt.Fprint(conn, ">HOLD:Waiting for hold release:0\r\n>STATE:1,CONNECTED,SUCCESS,10.8.0.1,,,,\r\n")
	go func() {
		commands := bufio.NewScanner(conn)
		for commands.Scan() {
			if commands.Text() == "hold release" {
				fmt.Fprint(conn, ">CLIENT:CONNECT,0,1\r\n>CLIENT:ENV,username=alice\r\n>CLIENT:ENV,password=pw\r\n>CLIENT:ENV,END\r\n"+
					">CLIENT:ESTABLISHED,0\r\n>CLIENT:ENV,END\r\n")
			}
		}
	}()
	<-signals
	// With explicit-exit-notify the first signal only announces the end to the clients.
	select {
	case <-signals:
	case <-time.After(2 * time.Second):
	}
	fmt.Fprint(conn, ">CLIENT:DISCONNECT,0\r\n>CLIENT:ENV,bytes_received=1111\r\n>CLIENT:ENV,bytes_sent=2222\r\n>CLIENT:ENV,END\r\n")
	return 0
}

func note(dir, event string) {
	f, err := os.OpenFile(filepath.Join(filepath.Dir(dir), event+"s"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, _ = f.WriteString(filepath.Base(dir) + "\n")
		_ = f.Close()
	}
}

func starts(t *testing.T, baseDir string) int {
	t.Helper()
	raw, _ := os.ReadFile(filepath.Join(baseDir, "starts"))
	return strings.Count(string(raw), "\n")
}

// playedManager runs the stand-in server and leaves the host's packet filter alone.
func playedManager(t *testing.T) *Manager {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	installed := FindBinary
	FindBinary = func() (string, error) { return exe, nil }
	baseDir, err := os.MkdirTemp("/tmp", "ovplay")
	if err != nil {
		t.Fatal(err)
	}
	m := newManager(baseDir)
	m.applyEgress = func(string, netip.Prefix, []string) error { return nil }
	m.removeEgress = func(string) {}
	t.Cleanup(func() {
		m.StopAll()
		FindBinary = installed
		_ = os.RemoveAll(baseDir)
	})
	return m
}

func playedInstance(id int) Instance {
	return Instance{
		Id: id, Tag: fmt.Sprintf("in-%d", id), Port: 20000 + id, Proto: ProtoUDP,
		Subnet: netip.MustParsePrefix(fmt.Sprintf("10.%d.0.0/24", id)),
		Users:  []User{{Name: "alice", Password: "pw"}},
	}
}

func eventually(t *testing.T, what string, within time.Duration, check func() bool) time.Duration {
	t.Helper()
	began := time.Now()
	for time.Since(began) < within {
		if check() {
			return time.Since(began)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("not within %s: %s", within, what)
	return 0
}

func (m *Manager) online() bool {
	_, online := m.CollectTraffic()
	return len(online) > 0
}

var closedSession = []Traffic{{Tag: "in-4", Email: "alice", Up: 1111, Down: 2222}}

func sameTraffic(got, want []Traffic) bool {
	return len(got) == 1 && got[0] == want[0]
}

// Catches traffic that is lost with a server the panel stops: the totals the server reports
// for its open sessions as it exits belong to the accounts, however it came to be stopped.
func TestStoppedServerStillBillsItsSessions(t *testing.T) {
	stops := map[string]func(m *Manager, inst Instance){
		"the panel shuts down":      func(m *Manager, _ Instance) { m.StopAll() },
		"the inbound is removed":    func(m *Manager, inst Instance) { m.Remove(inst.Id) },
		"the inbound is not wanted": func(m *Manager, _ Instance) { m.Reconcile(nil) },
		"a setting needs a restart": func(m *Manager, inst Instance) {
			inst.Port++
			if err := m.Ensure(inst); err != nil {
				t.Errorf("Ensure: %v", err)
			}
		},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			m := playedManager(t)
			inst := playedInstance(4)
			if err := m.Ensure(inst); err != nil {
				t.Fatalf("Ensure: %v", err)
			}
			eventually(t, "alice is online", 3*time.Second, m.online)
			began := time.Now()
			stop(m, inst)
			// Without a second signal every server with UDP clients takes two seconds to go.
			if took := time.Since(began); took > 1500*time.Millisecond {
				t.Errorf("it took %s", took)
			}
			if got, _ := m.CollectTraffic(); !sameTraffic(got, closedSession) {
				t.Fatalf("billed %+v, want %+v", got, closedSession)
			}
			if got, _ := m.CollectTraffic(); len(got) != 0 {
				t.Fatalf("billed %+v a second time", got)
			}
		})
	}
}

// Catches a crashed server that stays down until the next reconcile, up to ten seconds later,
// and what its sessions had been billed for but not yet collected.
func TestCrashedServerComesBackAtOnce(t *testing.T) {
	m := playedManager(t)
	if err := m.Ensure(playedInstance(4)); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	eventually(t, "alice is online", 3*time.Second, m.online)
	m.mu.Lock()
	first := m.servers[4]
	first.ctl.recordByteCount("0,300,400")
	m.mu.Unlock()
	_ = first.proc.cmd.Process.Kill()

	eventually(t, "a new server runs", 3*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		cur := m.servers[4]
		return cur != nil && cur != first && cur.alive()
	})
	got, _ := m.CollectTraffic()
	if want := []Traffic{{Tag: "in-4", Email: "alice", Up: 300, Down: 400}}; !sameTraffic(got, want) {
		t.Fatalf("billed %+v, want %+v", got, want)
	}
	if f := m.Failures(); len(f) != 1 || f[0].InboundID != 4 || !strings.Contains(f[0].Reason, "stopped by itself") {
		t.Fatalf("failures = %+v, want the crash of inbound 4", f)
	}
}

// Catches a server that cannot start being started again on every tick, and an admin who is
// told "Exiting due to fatal error" instead of what the error was.
func TestServerThatCannotStartIsLeftAloneForAWhile(t *testing.T) {
	m := playedManager(t)
	refusal := "TCP/UDP: Socket bind failed on local address [AF_INET][undef]:20004: Address already in use (errno=98)"
	if err := os.WriteFile(filepath.Join(m.baseDir, "refuse"), []byte(refusal), 0o600); err != nil {
		t.Fatal(err)
	}
	inst := playedInstance(4)
	for range 6 {
		m.Reconcile([]Instance{inst})
	}
	if got := starts(t, m.baseDir); got != 2 {
		t.Fatalf("started %d times in six ticks, want one attempt and one retry", got)
	}
	f := m.Failures()
	if len(f) != 1 || !strings.Contains(f[0].Reason, "Address already in use") {
		t.Fatalf("failures = %+v, want the port that is in use", f)
	}
	// The admin saves the inbound: that is tried whatever the delay.
	_ = os.Remove(filepath.Join(m.baseDir, "refuse"))
	if err := m.Ensure(inst); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	m.Remove(4)
	if f := m.Failures(); len(f) != 0 {
		t.Fatalf("a removed inbound is still reported: %+v", f)
	}
}

// Catches servers started one after the other: with many inbounds the last ones came up late.
func TestServersStartTogether(t *testing.T) {
	m := playedManager(t)
	if err := os.WriteFile(filepath.Join(m.baseDir, "slow"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	m.Reconcile([]Instance{playedInstance(4), playedInstance(5), playedInstance(6), playedInstance(7)})
	took := time.Since(began)
	m.mu.Lock()
	running := len(m.servers)
	m.mu.Unlock()
	if running != 4 || took > 2*time.Second {
		t.Fatalf("%d of 4 servers up after %s, each of which needs 0.7 s", running, took)
	}
}

// Catches a data race between a crash's watcher and a reconcile that arrive together.
func TestCrashDuringAReconcileStartsOneServer(t *testing.T) {
	m := playedManager(t)
	inst := playedInstance(4)
	if err := m.Ensure(inst); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	proc := m.servers[4].proc
	m.mu.Unlock()
	_ = proc.cmd.Process.Kill()
	<-proc.done
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { m.Reconcile([]Instance{inst}) })
	}
	wg.Wait()
	eventually(t, "the server runs", 3*time.Second, m.HasRunning)
	if got := starts(t, m.baseDir); got != 2 {
		t.Fatalf("started %d times, want the first start and one after the crash", got)
	}
}
