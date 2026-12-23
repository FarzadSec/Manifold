//go:build linux

package wgquick

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// device is a WireGuard client in a network namespace of its own, joined to the server's.
type e2eDevice struct {
	ns, dir string
	index   int
	up      string
}

func newE2EDevice(t *testing.T, dir string, index int) *e2eDevice {
	t.Helper()
	d := &e2eDevice{ns: fmt.Sprintf("mfwgdev%d", index), dir: dir, index: index}
	host, inside := fmt.Sprintf("mfwgd%da", index), fmt.Sprintf("mfwgd%db", index)
	cleanup := func() {
		_ = quiet("ip", "netns", "del", d.ns)
		_ = quiet("ip", "link", "del", host)
	}
	cleanup()
	t.Cleanup(cleanup)
	sh(t, "ip", "netns", "add", d.ns)
	sh(t, "ip", "link", "add", host, "type", "veth", "peer", "name", inside)
	sh(t, "ip", "link", "set", inside, "netns", d.ns)
	sh(t, "ip", "addr", "add", fmt.Sprintf("192.168.%d.1/24", 160+index), "dev", host)
	sh(t, "ip", "link", "set", host, "up")
	sh(t, "ip", "netns", "exec", d.ns, "ip", "addr", "add", fmt.Sprintf("192.168.%d.2/24", 160+index), "dev", inside)
	sh(t, "ip", "netns", "exec", d.ns, "ip", "link", "set", inside, "up")
	sh(t, "ip", "netns", "exec", d.ns, "ip", "link", "set", "lo", "up")
	return d
}

// connect brings the account's config for an inbound up on the device, as its app would.
func (d *e2eDevice) connect(t *testing.T, private, serverPublic string, inst Instance) {
	t.Helper()
	d.up = filepath.Join(d.dir, fmt.Sprintf("mfwgdv%d.conf", d.index))
	server := inst.Addresses[0].Addr()
	conf := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = %s\n\n[Peer]\nPublicKey = %s\nEndpoint = 192.168.%d.1:%d\nAllowedIPs = %s/32\nPersistentKeepalive = 25\n",
		private, inst.Peers[0].AllowedIPs[0], serverPublic, 160+d.index, inst.ListenPort, server)
	if err := os.WriteFile(d.up, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	sh(t, "ip", "netns", "exec", d.ns, "wg-quick", "up", d.up)
	t.Cleanup(d.disconnect)
}

func (d *e2eDevice) disconnect() {
	if d.up != "" {
		_ = quiet("ip", "netns", "exec", d.ns, "wg-quick", "down", d.up)
		_ = os.Remove(d.up)
		d.up = ""
	}
}

var receivedPattern = regexp.MustCompile(`(\d+) received`)

// answered sends pings over seconds and returns the share the server answered.
func (d *e2eDevice) answered(t *testing.T, inst Instance, seconds int) float64 {
	t.Helper()
	count := seconds * 5
	out := shAny("ip", "netns", "exec", d.ns, "ping", "-c", strconv.Itoa(count), "-i", "0.2", "-W", "1", inst.Addresses[0].Addr().String())
	match := receivedPattern.FindStringSubmatch(out)
	if match == nil {
		return 0
	}
	n, _ := strconv.Atoi(match[1])
	return float64(n) / float64(count)
}

// connectedAfter is how long the device needs until the server answers it.
func (d *e2eDevice) connectedAfter(t *testing.T, inst Instance, limit time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < limit {
		if quiet("ip", "netns", "exec", d.ns, "ping", "-c", "1", "-W", "1", inst.Addresses[0].Addr().String()) == nil {
			return time.Since(start).Round(100 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("not connected after %s", limit)
	return 0
}

// TestRealInterfaceKeepsAKeyToOneDevice runs a single-user account's devices against real
// interfaces: a change of location, a friend with the same key, and the holder leaving.
func TestRealInterfaceKeepsAKeyToOneDevice(t *testing.T) {
	if os.Getenv("XUI_WIREGUARD_E2E") == "" {
		t.Skip("set XUI_WIREGUARD_E2E=1 and run as root to drive a real WireGuard interface")
	}
	if os.Geteuid() != 0 {
		t.Fatal("XUI_WIREGUARD_E2E is set but the test is not running as root")
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	clientPrivate, clientPublic := keypair(t)
	location := func(id int, name, server, client string, port int) (Instance, string) {
		private, public := keypair(t)
		return Instance{
			Id: id, Tag: name, Interface: name, ListenPort: port, PrivateKey: private, Addresses: []netip.Prefix{netip.MustParsePrefix(server)},
			Peers: []Peer{{Name: "alice", PublicKey: clientPublic, AllowedIPs: []netip.Prefix{netip.MustParsePrefix(client)}, Limit: 1}},
		}, public
	}
	germany, germanyKey := location(992, "mfwgde", "10.196.0.1/24", "10.196.0.2/32", 51892)
	turkey, turkeyKey := location(993, "mfwgtr", "10.195.0.1/24", "10.195.0.2/32", 51893)
	mgr := newManager(configDir, osSystem{})
	startSeatWatch(t, mgr)
	for _, inst := range []Instance{germany, turkey} {
		if err := mgr.Ensure(inst); err != nil {
			t.Fatalf("Ensure: %v", err)
		}
	}
	phone, friend := newE2EDevice(t, configDir, 1), newE2EDevice(t, configDir, 2)

	phone.connect(t, clientPrivate, germanyKey, germany)
	phone.connectedAfter(t, germany, 20*time.Second)
	time.Sleep(5 * time.Second)

	// WireGuard says no goodbye: only silence tells that the phone left Germany.
	phone.disconnect()
	phone.connect(t, clientPrivate, turkeyKey, turkey)
	t.Logf("another location answered after %s", phone.connectedAfter(t, turkey, 40*time.Second))
	time.Sleep(5 * time.Second)

	friend.connect(t, clientPrivate, turkeyKey, turkey)
	time.Sleep(45 * time.Second)
	if share := phone.answered(t, turkey, 15); share < 0.95 {
		t.Fatalf("the first device got %.0f%% of its answers beside a second one on its key", 100*share)
	}
	if share := friend.answered(t, turkey, 5); share > 0 {
		t.Fatalf("the second device on the key got %.0f%% of its answers", 100*share)
	}
	if got := seats.Local().Refusals("alice"); len(got) != 1 || got[0].Reason != seats.ReasonSharedKey || got[0].Remote != "192.168.162.2" {
		t.Fatalf("refusals = %+v, want the friend's", got)
	}

	phone.disconnect()
	t.Logf("the second device was let in %s after the first one left", friend.connectedAfter(t, turkey, 60*time.Second))
}
