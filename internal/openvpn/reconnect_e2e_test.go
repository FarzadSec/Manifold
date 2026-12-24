//go:build linux

package openvpn

import (
	"net/netip"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// crash ends the client the way a phone that lost its network does: without a word to the server.
func (c *e2eClient) crash(t *testing.T, ns, config string) {
	t.Helper()
	_ = quiet("pkill", "-KILL", "-f", config)
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the client survived a kill")
	}
	// Where the kernel carries the tunnel, its device and routes outlive the process.
	for _, device := range []string{"tun0", "tun1"} {
		_ = quiet("ip", "-n", ns, "link", "del", device)
	}
}

// within waits for a client's text and returns how long it took, failing on an AUTH_FAILED before it.
func (c *e2eClient) within(t *testing.T, limit time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < limit {
		out := c.out.String()
		if strings.Contains(out, "AUTH_FAILED") {
			t.Fatalf("refused after %s:\n%s", time.Since(start), out)
		}
		if strings.Contains(out, "Initialization Sequence Completed") {
			return time.Since(start).Round(100 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("not connected after %s:\n%s", limit, c.out.String())
	return 0
}

// TestRealServerTellsAReturningDeviceFromASecondOne runs a single-user account's reconnects
// and a second person's attempts against a real server, on the ledger the panel uses.
func TestRealServerTellsAReturningDeviceFromASecondOne(t *testing.T) {
	if os.Getenv("XUI_OPENVPN_E2E") == "" {
		t.Skip("set XUI_OPENVPN_E2E=1 and run as root to drive a real openvpn")
	}
	if os.Geteuid() != 0 {
		t.Fatal("XUI_OPENVPN_E2E is set but the test is not running as root")
	}
	clientNS := e2eNetwork(t)
	baseDir, err := os.MkdirTemp("/tmp", "mfovpn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })
	keys, err := GenerateKeys(PKIOptions{Days: 30})
	if err != nil {
		t.Fatal(err)
	}
	server := ServerSettings{Proto: ProtoUDP, CACert: keys.CACert, TLSCryptKey: keys.TLSCryptKey}
	inst := Instance{
		Id: e2eInboundID + 2, Tag: "inbound-e2e-seats", Port: 21198, Proto: ProtoUDP,
		Subnet: netip.MustParsePrefix("10.197.0.0/24"),
		CACert: keys.CACert, ServerCert: keys.ServerCert, ServerKey: keys.ServerKey, TLSCryptKey: keys.TLSCryptKey,
		Users: []User{{Name: "erin", Password: "erin-pass", MaxSessions: 1}},
	}
	mgr := newManager(baseDir)
	t.Cleanup(mgr.StopAll)
	if err := mgr.Ensure(inst); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	plain := Profile{Host: e2eServerAddr, Port: inst.Port, Server: server, Username: "erin", Password: "erin-pass"}
	named := plain
	named.NameDevice, named.Server.ClientDirectives = true, "setenv UV_DEVICE phone-of-erin"

	// A profile imported before they named the device: only its silence tells the old session is dead.
	first := startE2EClient(t, clientNS, baseDir, "first", plain)
	first.within(t, 20*time.Second)
	time.Sleep(3 * time.Second)
	first.crash(t, clientNS, baseDir+"/first.ovpn")
	second := startE2EClient(t, clientNS, baseDir, "second", plain)
	t.Logf("a device without a name was back after %s", second.within(t, 28*time.Second))

	// Somebody else, while that device is connected and idle.
	start := time.Now()
	stranger := startE2EClient(t, clientNS, baseDir, "stranger", plain)
	stranger.waitExit(t, 20*time.Second)
	if out := stranger.out.String(); !strings.Contains(out, "maximum number of devices") {
		t.Fatalf("the second person was not refused for the user limit:\n%s", out)
	}
	t.Logf("a second person was refused after %s", time.Since(start).Round(100*time.Millisecond))
	sh(t, "ip", "netns", "exec", clientNS, "ping", "-c", "3", "-i", "0.2", "-W", "3", e2eInternetAddr)
	if got := seats.Local().Refusals("erin"); len(got) != 1 || got[0].Reason != seats.ReasonUserLimit {
		t.Fatalf("refusals = %+v", got)
	}

	// The same person hangs up, and a device whose profile names it takes over from there.
	_ = second.cmd.Process.Signal(syscall.SIGTERM)
	_ = quiet("pkill", "-TERM", "-f", baseDir+"/second.ovpn")
	second.waitExit(t, 10*time.Second)
	third := startE2EClient(t, clientNS, baseDir, "third", named)
	t.Logf("after a goodbye the next connection took %s", third.within(t, 20*time.Second))
	third.crash(t, clientNS, baseDir+"/third.ovpn")
	fourth := startE2EClient(t, clientNS, baseDir, "fourth", named)
	if took := fourth.within(t, 20*time.Second); took > 5*time.Second {
		t.Fatalf("a named device needed %s to get its own seat back", took)
	} else {
		t.Logf("a named device was back after %s", took)
	}

	held := seats.Local().Held("erin")
	if len(held) != 1 || held[0].Device == "" || held[0].Remote != "192.168.251.2" {
		t.Fatalf("seats = %+v, want the named device's session alone", held)
	}
	if !seats.Local().End(held[0].ID) {
		t.Fatal("the session could not be ended")
	}
	fourth.waitExit(t, 10*time.Second)
	if out := fourth.out.String(); strings.Contains(out, "AUTH_FAILED") || !strings.Contains(out, "Halt command") {
		t.Fatalf("the ended client did not stay away:\n%s", out)
	}
}

// TestRealServerLetsAnAppInThatRedials has a client give its login up after ten seconds and dial
// again, as apps with a connect timeout do. The seat went to logins nobody waited for any more.
func TestRealServerLetsAnAppInThatRedials(t *testing.T) {
	if os.Getenv("XUI_OPENVPN_E2E") == "" {
		t.Skip("set XUI_OPENVPN_E2E=1 and run as root to drive a real openvpn")
	}
	clientNS := e2eNetwork(t)
	baseDir, err := os.MkdirTemp("/tmp", "mfovpn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })
	keys, err := GenerateKeys(PKIOptions{Days: 30})
	if err != nil {
		t.Fatal(err)
	}
	server := ServerSettings{Proto: ProtoUDP, CACert: keys.CACert, TLSCryptKey: keys.TLSCryptKey}
	inst := Instance{
		Id: e2eInboundID + 3, Tag: "inbound-e2e-redial", Port: 21199, Proto: ProtoUDP,
		Subnet: netip.MustParsePrefix("10.197.0.0/24"),
		CACert: keys.CACert, ServerCert: keys.ServerCert, ServerKey: keys.ServerKey, TLSCryptKey: keys.TLSCryptKey,
		Users: []User{{Name: "frank", Password: "frank-pass", MaxSessions: 1}},
	}
	mgr := newManager(baseDir)
	t.Cleanup(mgr.StopAll)
	if err := mgr.Ensure(inst); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	profile := Profile{Host: e2eServerAddr, Port: inst.Port, Server: server, Username: "frank", Password: "frank-pass"}
	first := startE2EClient(t, clientNS, baseDir, "first", profile)
	first.within(t, 20*time.Second)
	time.Sleep(2 * time.Second)
	first.crash(t, clientNS, baseDir+"/first.ovpn")

	began := time.Now()
	for dial := 1; time.Since(began) < 45*time.Second; dial++ {
		name := "dial" + strconv.Itoa(dial)
		client := startE2EClient(t, clientNS, baseDir, name, profile)
		for at := time.Now(); time.Since(at) < 10*time.Second; time.Sleep(100 * time.Millisecond) {
			if strings.Contains(client.out.String(), "Initialization Sequence Completed") {
				t.Logf("dial %d was in %s after the crash", dial, time.Since(began).Round(100*time.Millisecond))
				return
			}
		}
		_ = client.cmd.Process.Signal(syscall.SIGTERM)
		_ = quiet("pkill", "-TERM", "-f", baseDir+"/"+name+".ovpn")
		client.waitExit(t, 10*time.Second)
	}
	t.Fatalf("no dial got in within %s, though nobody holds the account", time.Since(began).Round(time.Second))
}
