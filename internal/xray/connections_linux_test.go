package xray

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func dialFrom(t *testing.T, source, target string) (client, server net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp", target)
	if err != nil {
		t.Skipf("no %s here: %v", target, err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return dialListener(t, source, listener)
}

func dialListener(t *testing.T, source string, listener net.Listener) (client, server net.Conn) {
	t.Helper()
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(source)}, Timeout: time.Second}
	port := listener.Addr().(*net.TCPAddr).Port
	client, err := dialer.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	server, err = listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	return client, server
}

func broken(conn net.Conn) bool {
	_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, err := conn.Read(make([]byte, 1))
	var timeout net.Error
	return !errors.As(err, &timeout) || !timeout.Timeout()
}

// Catches the reset reaching anyone but the peer it is meant for: another peer on the same
// port, the same peer on another port, or the listener. It touches only sockets it opened.
func TestCloseConnectionsEndsOnlyWhatItIsAskedTo(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("resetting a connection needs CAP_NET_ADMIN")
	}
	for name, address := range map[string]string{"IPv4": "127.0.0.1:0", "dual-stack": "[::]:0"} {
		t.Run(name, func(t *testing.T) {
			listener, err := net.Listen("tcp", address)
			if err != nil {
				t.Skipf("cannot listen on %s: %v", address, err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			on := []netip.AddrPort{netip.AddrPortFrom(netip.IPv4Unspecified(), listener.Addr().(*net.TCPAddr).AddrPort().Port())}
			_, gone := dialListener(t, "127.0.0.5", listener)
			_, other := dialListener(t, "127.0.0.6", listener)
			_, elsewhere := dialFrom(t, "127.0.0.5", "127.0.0.1:0")

			closed, err := CloseConnections(on, map[netip.Addr]bool{netip.MustParseAddr("127.0.0.5"): true})
			if errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.EPERM) {
				t.Skipf("this kernel or container cannot reset connections: %v", err)
			}
			if err != nil || closed != 1 {
				t.Fatalf("closed %d (%v), want 1", closed, err)
			}
			if !broken(gone) {
				t.Fatal("the connection is still open")
			}
			if broken(other) || broken(elsewhere) {
				t.Fatal("a connection of another peer or port was reset")
			}
			_, late := dialListener(t, "127.0.0.5", listener)
			if closed, err := CloseConnections(on, nil); err != nil || closed != 2 {
				t.Fatalf("closed %d (%v) of every peer, want 2", closed, err)
			}
			if !broken(other) || !broken(late) || broken(elsewhere) {
				t.Fatal("closing every peer of the port did not reset exactly those")
			}
			dialListener(t, "127.0.0.5", listener)
		})
	}
}

// Two inbounds may share a port on two addresses: the one that goes off takes only its own along.
func TestCloseConnectionsLeavesTheSamePortOnAnotherAddress(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("resetting a connection needs CAP_NET_ADMIN")
	}
	accept := func(address string) (net.Listener, net.Conn) {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		client, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		server, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
		return listener, server
	}
	off, gone := accept("127.0.0.7:0")
	port := off.Addr().(*net.TCPAddr).AddrPort()
	_, kept := accept(net.JoinHostPort("127.0.0.8", strconv.Itoa(int(port.Port()))))

	closed, err := CloseConnections([]netip.AddrPort{port}, nil)
	if errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.EPERM) {
		t.Skipf("this kernel or container cannot reset connections: %v", err)
	}
	if err != nil || closed != 1 || !broken(gone) || broken(kept) {
		t.Fatalf("closed %d (%v), want the one on 127.0.0.7 alone", closed, err)
	}
	if closed, err := CloseConnections([]netip.AddrPort{netip.AddrPortFrom(netip.IPv4Unspecified(), port.Port())}, nil); err != nil || closed != 1 || !broken(kept) {
		t.Fatalf("closed %d (%v) on every address, want the one that was left", closed, err)
	}
}
