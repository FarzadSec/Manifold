package service

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"
)

func acceptAll(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			if _, err := ln.Accept(); err != nil {
				return
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func dialFrom(from string, port int) (net.Conn, error) {
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}, Timeout: time.Second}
	return d.DialContext(context.Background(), "tcp", fmt.Sprintf("127.0.0.1:%d", port))
}

func TestKernelBlocksAnAddressFromTheClientsPortsAlone(t *testing.T) {
	if os.Getenv("XUI_SPEED_E2E") != "1" {
		t.Skip("set XUI_SPEED_E2E=1 (as root, with nft) to block an address in a real kernel")
	}
	t.Cleanup(func() {
		_ = exec.CommandContext(context.Background(), "nft", "delete", "table", "inet", ipBlockTable).Run()
	})
	inbound, other := acceptAll(t), acceptAll(t)
	open, err := dialFrom("127.0.0.9", inbound)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()

	// Twice, as for a client that is over its limit again before the first block ends.
	for range 2 {
		if err := blockAddresses([]int{inbound}, []netip.Addr{netip.MustParseAddr("127.0.0.9"), netip.MustParseAddr("2001:db8::9")}); err != nil {
			t.Fatal(err)
		}
	}
	_ = open.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := open.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatalf("the open connection goes on: %v", err)
	}
	if conn, err := dialFrom("127.0.0.9", inbound); err == nil {
		conn.Close()
		t.Fatal("the blocked address connected to the inbound")
	}
	for from, port := range map[string]int{"127.0.0.9": other, "127.0.0.8": inbound} {
		conn, err := dialFrom(from, port)
		if err != nil {
			t.Fatalf("%s to port %d: %v; only the pair was to be blocked", from, port, err)
		}
		conn.Close()
	}
}
