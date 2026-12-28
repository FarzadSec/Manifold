//go:build linux

package egress

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// guardNet is two customers behind one tunnel interface of a server, and beyond the server one namespace that
// holds a public host, the cloud's metadata service and the machines of the server's own networks.
const (
	guardAlice  = "fbgalice"
	guardBob    = "fbgbob"
	guardSwitch = "fbgswitch"
	guardServer = "fbgserver"
	guardBeyond = "fbgbeyond"
	guardDevice = "mfwg7"
	guardSubnet = "10.9.0.0/24"
)

// kernelHasIPv6 is false on a host started without it, where only the IPv4 half can be tried.
func kernelHasIPv6() bool {
	_, err := os.Stat("/proc/sys/net/ipv6")
	return err == nil
}

func guardNet(t *testing.T) {
	t.Helper()
	needEgressE2E(t)
	names := []string{guardAlice, guardBob, guardSwitch, guardServer, guardBeyond}
	drop := func() {
		for _, ns := range names {
			_ = exec.CommandContext(context.Background(), "ip", "netns", "del", ns).Run()
		}
	}
	drop()
	t.Cleanup(drop)
	for _, ns := range names {
		sh(t, "ip", "netns", "add", ns)
		sh(t, "ip", "-n", ns, "link", "set", "lo", "up")
		if kernelHasIPv6() {
			// A router solicits neighbours from its link-local address, which DAD holds back for a second or two
			// after link up: a server that has run a while has it, so the first forwarded packet need not wait.
			sh(t, "ip", "netns", "exec", ns, "sysctl", "-qw", "net.ipv6.conf.default.accept_dad=0")
		}
	}
	join := func(a, devA, b, devB string) {
		sh(t, "ip", "link", "add", "fbgtmpa", "netns", a, "type", "veth", "peer", "name", "fbgtmpb", "netns", b)
		sh(t, "ip", "-n", a, "link", "set", "fbgtmpa", "name", devA, "up")
		sh(t, "ip", "-n", b, "link", "set", "fbgtmpb", "name", devB, "up")
	}
	addr := func(ns, dev string, addrs ...string) {
		for _, a := range addrs {
			args := []string{"ip", "-n", ns, "addr", "add", a, "dev", dev}
			if strings.Contains(a, ":") {
				if !kernelHasIPv6() {
					continue
				}
				args = append(args, "nodad")
			}
			sh(t, args...)
		}
	}
	// One customer's packets for another come in by the interface they leave by, as with WireGuard.
	sh(t, "ip", "-n", guardSwitch, "link", "add", "br0", "type", "bridge")
	sh(t, "ip", "-n", guardSwitch, "link", "set", "br0", "up")
	for i, ns := range []string{guardAlice, guardBob} {
		port := []string{"alice", "bob"}[i]
		join(ns, "eth0", guardSwitch, port)
		sh(t, "ip", "-n", guardSwitch, "link", "set", port, "master", "br0")
		addr(ns, "eth0", []string{"10.9.0.2/32", "10.9.0.3/32"}[i], []string{"2001:db8:9::2/128", "2001:db8:9::3/128"}[i])
		sh(t, "ip", "-n", ns, "route", "add", "default", "via", "10.9.0.1", "dev", "eth0", "onlink")
	}
	join(guardServer, guardDevice, guardSwitch, "server")
	sh(t, "ip", "-n", guardSwitch, "link", "set", "server", "master", "br0")
	addr(guardServer, guardDevice, "10.9.0.1/24", "2001:db8:9::1/64")
	join(guardServer, "wan0", guardBeyond, "eth0")
	addr(guardServer, "wan0", "198.51.100.1/24", "2001:db8:1::1/64")
	addr(guardBeyond, "eth0", "198.51.100.7/24", "169.254.169.254/32", "100.100.100.200/32", "168.63.129.16/32",
		"10.53.0.5/32", "172.17.0.9/32", "192.168.50.2/32", "100.64.0.9/32", "2001:db8:1::7/64", "fd00:ec2::254/128", "fd77::7/128")
	for _, private := range []string{"169.254.169.254", "100.100.100.200", "168.63.129.16", "10.53.0.5", "172.17.0.9", "192.168.50.2", "100.64.0.9"} {
		sh(t, "ip", "-n", guardServer, "route", "add", private, "via", "198.51.100.7")
	}
	prev := host
	host = nsSystem{ns: guardServer}
	t.Cleanup(func() {
		host = prev
		guards.tunnels, guards.allowPrivate, guards.stale = map[string]traffic{}, false, false
	})
	for _, ns := range []string{guardBeyond, guardServer, guardAlice, guardBob} {
		answerTCP(t, ns, ns, ":80", ":25", ":53", ":443")
	}
	var dns net.PacketConn
	inNamespace(t, guardBeyond, func() {
		var err error
		if dns, err = net.ListenPacket("udp4", "10.53.0.5:53"); err != nil {
			t.Error(err)
		}
	})
	if dns == nil {
		t.FailNow()
	}
	t.Cleanup(func() { _ = dns.Close() })
	go func() {
		buf := make([]byte, 64)
		for {
			_, from, err := dns.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = dns.WriteTo([]byte(guardBeyond), from)
		}
	}()
}

// answerTCP has ns say name to whoever connects to one of the addresses, over IPv4 and IPv6.
func answerTCP(t *testing.T, ns, name string, addrs ...string) {
	t.Helper()
	// Not "tcp": Go makes that dual-stack or IPv4-only once per process, as the namespace of its
	// first listener allows, and another test's namespace without a loopback made it IPv4-only.
	networks := []string{"tcp4"}
	if kernelHasIPv6() {
		networks = append(networks, "tcp6")
	}
	inNamespace(t, ns, func() {
		for _, a := range addrs {
			for _, network := range networks {
				ln, err := net.Listen(network, a)
				if err != nil {
					t.Error(err)
					return
				}
				t.Cleanup(func() { _ = ln.Close() })
				go func() {
					for {
						c, err := ln.Accept()
						if err != nil {
							return
						}
						_, _ = io.WriteString(c, name)
						_ = c.Close()
					}
				}()
			}
		}
	})
}

// whoAnswers is the name of the host that answers ns at an address, or "" when none does.
func whoAnswers(t *testing.T, ns, network, addr string) string {
	t.Helper()
	var name string
	inNamespace(t, ns, func() {
		c, err := net.DialTimeout(network, addr, 700*time.Millisecond)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(700 * time.Millisecond))
		if network == "udp" {
			_, _ = c.Write([]byte("?"))
		}
		buf := make([]byte, 64)
		n, _ := c.Read(buf)
		name = string(buf[:n])
	})
	return name
}

type reach struct{ network, addr, by, what string }

func expect(t *testing.T, ns string, cases []reach) {
	t.Helper()
	for _, c := range cases {
		if got := whoAnswers(t, ns, c.network, c.addr); got != c.by {
			t.Errorf("%s, %s %s: answered by %q, want %q", c.what, c.network, c.addr, got, c.by)
		}
	}
}

// What a customer may always do, and never.
var (
	guardAlways = []reach{
		{"tcp", "198.51.100.7:80", guardBeyond, "a site"},
		{"tcp", "10.53.0.5:53", guardBeyond, "the DNS server of the profile"},
		{"udp", "10.53.0.5:53", guardBeyond, "the DNS server of the profile"},
		{"tcp", "10.9.0.1:80", guardServer, "the tunnel's own gateway"},
		{"tcp", "198.51.100.1:8443", guardBeyond, "a port the server sends on to a private machine"},
	}
	guardNever = []reach{
		{"tcp", "198.51.100.7:25", "", "mail to the internet"},
		{"tcp", "169.254.169.254:80", "", "the cloud's metadata"},
		{"tcp", "100.100.100.200:80", "", "Alibaba's metadata"},
		{"tcp", "168.63.129.16:80", "", "Azure's host"},
	}
	guardPrivate = []reach{
		{"tcp", "10.53.0.5:80", guardBeyond, "another port of the DNS server"},
		{"tcp", "10.53.0.5:25", guardBeyond, "a mail server of the LAN"},
		{"tcp", "172.17.0.9:80", guardBeyond, "a container"},
		{"tcp", "192.168.50.2:80", guardBeyond, "a machine of the LAN"},
		{"tcp", "100.64.0.9:80", guardBeyond, "a machine behind CGNAT"},
		{"tcp", "10.9.0.3:80", guardBob, "another customer"},
	}
)

func closed(open []reach) []reach {
	out := slices.Clone(open)
	for i := range out {
		out[i].by = ""
	}
	return out
}

// A customer's config with a private route in it reached the metadata service and the LAN with the server's own
// address, past the admin's own FORWARD rules: the panel's accept went in ahead of them.
func TestRealCustomersStayOffPrivateNetworks(t *testing.T) {
	dns := []string{"10.53.0.5", "example.com"}
	for _, tc := range []struct {
		name  string
		apply func() error
	}{
		{"by interface, as WireGuard", func() error { return ApplyDevice("wg7", guardDevice, dns) }},
		{"by subnet, as OpenVPN and L2TP", func() error { return Apply("ovpn7", netip.MustParsePrefix(guardSubnet), dns) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guardNet(t)
			closedFirewall(t)
			// A relay's port for a machine of a private network, which the server's own customers use as well.
			if err := ApplyForwards("tf7", "wan0", netip.MustParseAddr("172.17.0.9"), []PortForward{{Proto: "tcp", Low: 8443, High: 8443, TargetLow: 443}}, true); err != nil {
				t.Fatal(err)
			}
			if err := tc.apply(); err != nil {
				t.Fatal(err)
			}
			// The admin lets everything through, ahead of whatever is there.
			if out, err := host.run("", "iptables", "-I", "FORWARD", "1", "-j", "ACCEPT"); err != nil {
				t.Fatal(err, out)
			}
			expect(t, guardAlice, guardAlways)
			expect(t, guardAlice, guardNever)
			expect(t, guardAlice, closed(guardPrivate))

			if err := AllowPrivate(true); err != nil {
				t.Fatal(err)
			}
			expect(t, guardAlice, guardAlways)
			expect(t, guardAlice, guardNever)
			expect(t, guardAlice, guardPrivate)

			if err := AllowPrivate(false); err != nil {
				t.Fatal(err)
			}
			expect(t, guardAlice, guardAlways[:1])
			expect(t, guardAlice, closed(guardPrivate))

			// A machine of the LAN that opens a connection to a customer still gets its answers.
			sh(t, "ip", "-n", guardBeyond, "route", "add", guardSubnet, "via", "198.51.100.1")
			expect(t, guardBeyond, []reach{{"tcp", "10.9.0.2:80", guardAlice, "a customer, from the LAN"}})
		})
	}
}

func TestRealCustomersStayOffPrivateIPv6(t *testing.T) {
	needEgressE2E(t)
	if !kernelHasIPv6() {
		t.Skip("this kernel was started without IPv6")
	}
	guardNet(t)
	for _, ns := range []string{guardAlice, guardBob} {
		sh(t, "ip", "-n", ns, "-6", "route", "add", "default", "via", "2001:db8:9::1", "dev", "eth0", "onlink")
	}
	for _, private := range []string{"fd00:ec2::254", "fd77::7"} {
		sh(t, "ip", "-n", guardServer, "-6", "route", "add", private, "via", "2001:db8:1::7")
	}
	// IPv6 is not masqueraded, so the machines beyond know the way back to it.
	sh(t, "ip", "-n", guardBeyond, "-6", "route", "add", "2001:db8:9::/64", "via", "2001:db8:1::1")
	if err := host.enableIPv6Forwarding(); err != nil {
		t.Fatal(err)
	}
	if err := ApplyDevice("wg7", guardDevice, nil); err != nil {
		t.Fatal(err)
	}
	site := reach{"tcp", "[2001:db8:1::7]:80", guardBeyond, "a site"}
	metadata := reach{"tcp", "[fd00:ec2::254]:80", "", "the cloud's metadata"}
	lan := reach{"tcp", "[fd77::7]:80", "", "a machine of the LAN"}
	expect(t, guardAlice, []reach{site, metadata, lan, {"tcp", "[2001:db8:1::7]:25", "", "mail"}, {"tcp", "[2001:db8:9::3]:80", "", "another customer"}})
	if err := AllowPrivate(true); err != nil {
		t.Fatal(err)
	}
	lan.by = guardBeyond
	expect(t, guardAlice, []reach{site, metadata, lan})
}

// An inbound a routing rule steers belongs to Xray, whose own rules say which private addresses it may reach.
func TestRealSteeredTrafficIsNotHeldBack(t *testing.T) {
	guardNet(t)
	if err := ApplyDevice("wg7", guardDevice, nil); err != nil {
		t.Fatal(err)
	}
	var proxy net.Listener
	inNamespace(t, guardServer, func() {
		lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) (err error) {
			if cerr := c.Control(func(fd uintptr) { err = unix.SetsockoptInt(int(fd), unix.SOL_IP, unix.IP_TRANSPARENT, 1) }); cerr != nil {
				return cerr
			}
			return err
		}}
		var err error
		if proxy, err = lc.Listen(context.Background(), "tcp4", "127.0.0.1:62300"); err != nil {
			t.Error(err)
		}
	})
	if proxy == nil {
		t.FailNow()
	}
	defer proxy.Close()
	go func() {
		for {
			c, err := proxy.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "xray for "+c.LocalAddr().String())
			_ = c.Close()
		}
	}()
	if err := ApplySteers([]Steer{{Device: guardDevice, Port: 62300}}); err != nil {
		t.Fatal(err)
	}
	expect(t, guardAlice, []reach{{"tcp", "192.168.50.2:80", "xray for 192.168.50.2:80", "a machine of the LAN by a routing rule"}})
	if err := ApplySteers(nil); err != nil {
		t.Fatal(err)
	}
	expect(t, guardAlice, []reach{{"tcp", "192.168.50.2:80", "", "a machine of the LAN with the rule gone"}})
}
