package tunnel

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A 1.8.5 process that captures packets holds no lock, and BackPack 2 then starts no pck or sni tunnel
// on the server at all: moving one of two pck tunnels left it down until the other was moved too.
func TestAV1ProcessThatCapturesPacketsHoldsItsTunnelsLock(t *testing.T) {
	locks, dir := t.TempDir(), t.TempDir()
	prev := pckLockDir
	pckLockDir = locks
	t.Cleanup(func() { pckLockDir = prev })
	binary := filepath.Join(dir, "backpack-test")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := newManager(filepath.Join(dir, "tunnels"), func() string { return binary })
	t.Cleanup(m.RemoveAll)
	end := func(id int, transport string) Tunnel {
		return normalized(t, Tunnel{ID: id, Name: transport, Kind: KindReverse, Role: RoleClient, Enabled: true, Settings: TunnelSettings{
			Transport: transport, Port: 8443 + id, Token: "a-secret-of-tunnel-" + transport, RemoteAddr: "198.51.100.7",
		}})
	}
	pck, plain := end(1, "pck"), end(2, "tcpmux")
	m.Reconcile([]Tunnel{pck, plain})

	taken, err := filepath.Glob(filepath.Join(locks, "*.lock"))
	if err != nil || len(taken) != 1 {
		t.Fatalf("locks %v %v, want the pck tunnel's alone", taken, err)
	}
	if err := tryLock(t, taken[0]); err == nil {
		t.Fatal("nobody holds the lock while the process runs")
	}
	if !holdsOpen(t, m.entries[1].child.pid(), taken[0]) {
		t.Fatal("the process does not have the lock open, which is all BackPack 2 looks at")
	}
	// The log's own pipe came first: without it a panel that is killed leaves the pck rules on the host.
	pid := m.entries[1].child.pid()
	if log, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "fd", "3")); err != nil || !strings.HasPrefix(log, "pipe:") {
		t.Fatalf("the process has %q (%v) where its log is read, want the pipe", log, err)
	}
	if holdsOpen(t, os.Getpid(), taken[0]) {
		t.Fatal("the panel keeps the lock itself, so it would outlive the process")
	}
	m.Reconcile([]Tunnel{plain})
	for deadline := time.Now().Add(5 * time.Second); tryLock(t, taken[0]) != nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the lock is still held after the process ended")
		}
	}
}

func tryLock(t *testing.T, path string) error {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func holdsOpen(t *testing.T, pid int, path string) bool {
	t.Helper()
	fds, err := filepath.Glob(filepath.Join("/proc", strconv.Itoa(pid), "fd", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range fds {
		if to, _ := os.Readlink(fd); to == path {
			return true
		}
	}
	return false
}

// A 2.1 end that was refused said nothing but "down"; the reason was in its log alone.
func TestTheLastErrorOfBackPackIsKeptForTheStatus(t *testing.T) {
	var w logTail
	lines := "24-Dec 04:27:27 [ERROR] layer-3 tunnel stopped: pck: another process\n24-Dec 04:27:28 [WARNING] l3: connections to :5011 are being refused\n"
	if _, err := w.Write([]byte(lines)); err != nil {
		t.Fatal(err)
	}
	if got := w.recentFault(); got != "layer-3 tunnel stopped: pck: another process" {
		t.Fatalf("the reason is %q", got)
	}
	w.faultAt = time.Now().Add(-2 * time.Minute)
	if got := w.recentFault(); got != "" {
		t.Fatalf("an old reason %q is given for what happens now", got)
	}
	if !strings.Contains(w.lastLine(), "being refused") {
		t.Fatalf("the last line is %q", w.lastLine())
	}
}
