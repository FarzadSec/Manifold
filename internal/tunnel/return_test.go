package tunnel

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeBackPack is a program that stays up on any configuration, as BackPack does.
func fakeBackPack(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "backpack-test")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nwhile :; do sleep 1; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// The client end's ports over a reverse tunnel run in a second BackPack process, which comes
// and goes with those ports and with the tunnel.
func TestReturnTunnelRunsBesideTheTunnel(t *testing.T) {
	bin := fakeBackPack(t)
	dir := t.TempDir()
	m := newManager(dir, func() string { return bin })
	t.Cleanup(m.StopAll)
	relay := normalized(t, reverseEnd(RoleClient, "tcpmux"))
	m.Reconcile([]Tunnel{relay})

	main, back := filepath.Join(dir, "t5.toml"), filepath.Join(dir, "t5r.toml")
	if got, _ := os.ReadFile(back); string(got) != renderReturn(relay) {
		t.Fatalf("return tunnel config = %q", got)
	}
	if !childRunningFor(main) || !childRunningFor(back) {
		t.Fatalf("running: tunnel %v, return tunnel %v", childRunningFor(main), childRunningFor(back))
	}

	relay.Settings.ReverseForwards = nil
	m.Reconcile([]Tunnel{relay})
	if childRunningFor(back) {
		t.Fatal("the return tunnel outlived the client end's ports")
	}
	if _, err := os.Stat(back); !os.IsNotExist(err) {
		t.Fatalf("its config stayed: %v", err)
	}
	if !childRunningFor(main) {
		t.Fatal("the tunnel itself stopped")
	}
	m.Reconcile(nil)
	if childRunningFor(main) {
		t.Fatal("a removed tunnel kept running")
	}
}

// BackPack's direct tunnel writes no connected flag; the panel then asks whether the process
// holds a connection on the tunnel port, its own and not another program's.
func TestHoldsConnectionReadsTheProcessSockets(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if holdsConnection(os.Getpid(), port) {
		t.Fatal("a listener alone counted as a connection")
	}
	conn, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	accepted, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	deadline := time.Now().Add(2 * time.Second)
	for !holdsConnection(os.Getpid(), port) {
		if time.Now().After(deadline) {
			t.Fatalf("the established connection on port %d was not seen", port)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if holdsConnection(os.Getppid(), port) {
		t.Fatal("another process was credited with this one's connection")
	}
	if holdsConnection(os.Getpid(), port+1) {
		t.Fatalf("a connection on port %d counted for port %d", port, port+1)
	}
}
