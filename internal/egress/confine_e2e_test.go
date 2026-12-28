//go:build linux

package egress

import (
	"context"
	"net"
	"net/netip"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

const (
	confServer = "fbcserver"
	confPeer   = "fbcpeer"
	confUser   = "fbcuser"
	confGroup  = 60790
)

// confineNet is this server between the other server of a tunnel test and a machine that has
// nothing to do with the test.
func confineNet(t *testing.T) {
	t.Helper()
	needEgressE2E(t)
	names := []string{confServer, confPeer, confUser}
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
	}
	for i, ns := range []string{confPeer, confUser} {
		dev := []string{"topeer", "touser"}[i]
		sh(t, "ip", "link", "add", "fbctmpa", "netns", confServer, "type", "veth", "peer", "name", "fbctmpb", "netns", ns)
		sh(t, "ip", "-n", confServer, "link", "set", "fbctmpa", "name", dev, "up")
		sh(t, "ip", "-n", ns, "link", "set", "fbctmpb", "name", "eth0", "up")
		sh(t, "ip", "-n", confServer, "addr", "add", []string{"10.66.1.1/24", "10.66.2.1/24"}[i], "dev", dev)
		sh(t, "ip", "-n", ns, "addr", "add", []string{"10.66.1.2/24", "10.66.2.2/24"}[i], "dev", "eth0")
		answerTCP(t, ns, ns, ":80")
	}
	prev := host
	host = nsSystem{ns: confServer}
	t.Cleanup(func() { host = prev })
}

// pinged reports whether a ping from ns to addr is answered.
func pinged(t *testing.T, ns, addr string) bool {
	t.Helper()
	answered := false
	inNamespace(t, ns, func() {
		c, err := icmp.ListenPacket("ip4:icmp", "0.0.0.0")
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		echo, _ := (&icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: 0x4d46, Seq: 1, Data: []byte("held?")}}).Marshal(nil)
		_ = c.SetDeadline(time.Now().Add(time.Second))
		if _, err := c.WriteTo(echo, &net.IPAddr{IP: net.ParseIP(addr)}); err != nil {
			t.Error(err)
			return
		}
		buf := make([]byte, 1500)
		for !answered {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			m, err := icmp.ParseMessage(1, buf[:n])
			answered = err == nil && m.Type == ipv4.ICMPTypeEchoReply && from.String() == addr
		}
	})
	return answered
}

// dialsInGroup reports whether a program of the server running under the group reaches addr.
func dialsInGroup(t *testing.T, addr string) bool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "ip", "netns", "exec", confServer, "timeout", "2", "bash", "-c", "exec 3<>/dev/tcp/"+addr+"/80")
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 0, Gid: confGroup, NoSetGroups: true}}
	return cmd.Run() == nil
}

// A tunnel test held this server's pings: a reply the kernel sends has no group of its own, and the
// hold rejected it with the dials of the test's programs, so a test through a link lost every ping.
func TestRealConfinementHoldsItsGroupAndNothingElse(t *testing.T) {
	confineNet(t)
	if !pinged(t, confUser, "10.66.2.1") || !dialsInGroup(t, "10.66.2.2") {
		t.Fatal("this server does not answer a ping or reach a machine before any confinement")
	}
	if err := Confine("bench", Confinement{Group: confGroup, Peer: []netip.Addr{netip.MustParseAddr("10.66.1.2")}, Devices: []string{"mfx*"}, Served: 46300}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { Unconfine("bench") })
	if !pinged(t, confUser, "10.66.2.1") {
		t.Error("a machine that has nothing to do with the test gets no answer to its ping")
	}
	if !dialsInGroup(t, "10.66.1.2") {
		t.Error("a program of the test does not reach the test's other server")
	}
	if dialsInGroup(t, "10.66.2.2") {
		t.Error("a program of the test reaches a machine beside the test")
	}
}
