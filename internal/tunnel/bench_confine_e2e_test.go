//go:build linux

package tunnel

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type confineHelperSpec struct {
	End Tunnel
	Dir string
	// Reach are the addresses the relay tries, by what lies behind them.
	Reach map[string]string
}

// TestConfineRelayHelper is the other server of TestRealBenchHoldsTheOtherServer, which has its
// BackPack ask for services the test does not serve and says which of them answered.
func TestConfineRelayHelper(t *testing.T) {
	raw := os.Getenv("XUI_CONFINE_HELPER")
	if raw == "" {
		t.Skip("started by TestRealBenchHoldsTheOtherServer")
	}
	var spec confineHelperSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	helpers.dir = func() string { return os.Getenv("XUI_HELPERS_DIR") }
	end, err := StartBenchEnd(spec.End, spec.Dir, os.Getenv("XUI_BACKPACK2_BIN"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer end.Stop()
	answered := []string{}
	for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline) && !slices.Contains(answered, "served"); time.Sleep(200 * time.Millisecond) {
		if greeted(spec.Reach["served"]) {
			answered = append(answered, "served")
		}
	}
	for name, addr := range spec.Reach {
		// A second try, so one lost handshake is not read as a held address.
		if name != "served" && (greeted(addr) || greetedAgain(addr)) {
			answered = append(answered, name)
		}
	}
	slices.Sort(answered)
	_ = json.NewEncoder(os.Stdout).Encode(answered)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// greeted reports whether a service that speaks first answered at addr.
func greeted(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	got, _ := bufio.NewReader(c).ReadString('\n')
	return got == "hello\n"
}

func greeter(t *testing.T, addr string) {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("hello\n"))
			_ = c.Close()
		}
	}()
}

// TestRealBenchHoldsTheOtherServer has the relay of a test ask BackPack, and the test's links, for a
// service of the origin's loopback, one behind its firewall and one of a network behind it (INFRA-04).
// Without the confinement each answers, which shows that the relay's asking is real.
func TestRealBenchHoldsTheOtherServer(t *testing.T) {
	if os.Getenv("XUI_TUNNEL_E2E") == "" || os.Getenv("XUI_BACKPACK2_BIN") == "" {
		t.Skip("set XUI_TUNNEL_E2E=1 and XUI_BACKPACK2_BIN to a BackPack v2 release binary, as root")
	}
	kernelNetwork(t)
	// A machine behind the origin, which routes for its VPN users.
	run(t, "ip", "link", "add", "mftuv8", "type", "veth", "peer", "name", "mftuv9")
	t.Cleanup(func() { _ = exec.Command("ip", "link", "del", "mftuv8").Run() })
	run(t, "ip", "link", "set", "mftuv9", "netns", "mftuuser")
	run(t, "ip", "addr", "add", "198.18.6.1/24", "dev", "mftuv8")
	run(t, "ip", "link", "set", "mftuv8", "up")
	run(t, "ip", "-n", "mftuuser", "addr", "add", "198.18.6.2/24", "dev", "mftuv9")
	run(t, "ip", "-n", "mftuuser", "link", "set", "mftuv9", "up")
	run(t, "ip", "-n", "mftuuser", "route", "add", "10.79.9.0/24", "via", "198.18.6.1")
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, "iptables", "-I", "FORWARD", "1", "-o", "mftuv8", "-j", "ACCEPT")
	run(t, "iptables", "-I", "FORWARD", "1", "-i", "mftuv8", "-j", "ACCEPT")
	t.Cleanup(func() {
		_ = exec.Command("iptables", "-D", "FORWARD", "-o", "mftuv8", "-j", "ACCEPT").Run()
		_ = exec.Command("iptables", "-D", "FORWARD", "-i", "mftuv8", "-j", "ACCEPT").Run()
	})

	helperDir := os.Getenv("XUI_HELPERS_DIR")
	if helperDir == "" {
		helperDir = t.TempDir()
		t.Setenv("XUI_HELPERS_DIR", helperDir)
	}
	stored := helpers.dir
	helpers.dir = func() string { return helperDir }
	t.Cleanup(func() { helpers.dir = stored })
	for _, tool := range []string{HelperXray, HelperSingBox, HelperNaive} {
		if !helpers.installed(tool) {
			helpers.fetch(tool)
		}
	}

	const base, secret, guarded = 46300, 46190, 46191
	greeter(t, ":"+strconv.Itoa(base))
	greeter(t, "127.0.0.1:"+strconv.Itoa(secret))
	greeter(t, "0.0.0.0:"+strconv.Itoa(guarded))
	behind := "198.18.6.2:7001"
	serveIn(t, "mftuuser", behind)

	origin := BenchSide{Role: RoleClient, Addr4: "192.168.252.1"}
	relay := BenchSide{Role: RoleServer, Addr4: "192.168.252.2"}
	net4, net6 := netip.MustParsePrefix("10.79.9.0/24"), netip.MustParsePrefix("fd4d:5454:9::/64")
	slotN := 0
	for _, key := range []string{KindGRE, KindReverse + ":tcpmux", KindReverse + ":" + TransportXHTTP, KindReverse + ":" + TransportNative, KindL3 + ":xdi:" + RoleServer} {
		for _, confined := range []bool{false, true} {
			t.Run(key+" confined "+strconv.FormatBool(confined), func(t *testing.T) {
				c, _ := BenchCandidateByKey(key)
				for _, tool := range append(c.Helpers(RoleClient), c.Helpers(RoleServer)...) {
					if !helpers.installed(tool) {
						t.Skipf("%s could not be fetched", tool)
					}
				}
				slotN++
				slot, err := BenchSlotAt(slotN, base, net4, net6)
				if err != nil {
					t.Fatal(err)
				}
				mine, theirs, err := BuildBenchPair(c, slot, origin, relay, NewPairID(), NewToken())
				if err != nil {
					t.Fatal(err)
				}
				if confined {
					if err := ConfineBench([]netip.Addr{netip.MustParseAddr(relay.Addr4)}, base); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(ReleaseBench)
				}
				end, err := StartBenchEnd(mine, t.TempDir(), os.Getenv("XUI_BACKPACK2_BIN"), confined)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(end.Stop)
				spec := confineHelperSpec{End: theirs, Dir: t.TempDir(), Reach: map[string]string{}}
				want := []string{"behind", "guarded", "served"}
				if c.HasInterface() {
					peer := theirs.Settings.PeerIP
					run(t, "ip", "netns", "exec", relayNS, "iptables", "-P", "OUTPUT", "ACCEPT")
					spec.Reach = map[string]string{"served": net.JoinHostPort(peer, strconv.Itoa(base)), "guarded": net.JoinHostPort(peer, strconv.Itoa(guarded)), "behind": behind}
					go routeBehind(t, theirs.Device(), peer)
				} else {
					// The relay's own BackPack names the targets, whatever the test asked it to forward.
					theirs.Settings.Forwards = nil
					for i, target := range []struct{ name, host, port string }{
						{"served", "", strconv.Itoa(base)}, {"secret", "", strconv.Itoa(secret)}, {"guarded", "", strconv.Itoa(guarded)}, {"behind", "198.18.6.2", "7001"},
					} {
						listen := strconv.Itoa(47000 + 10*slotN + i)
						theirs.Settings.Forwards = append(theirs.Settings.Forwards, PortForward{Listen: listen, Host: target.host, Target: target.port, Proto: ProtoTCP})
						spec.Reach[target.name] = "127.0.0.1:" + listen
					}
					spec.End, want = theirs, []string{"behind", "guarded", "secret", "served"}
				}
				if confined {
					want = []string{"served"}
				}
				raw, _ := json.Marshal(spec)
				helper := exec.CommandContext(context.Background(), "ip", "netns", "exec", relayNS, os.Args[0], "-test.run", "^TestConfineRelayHelper$")
				helper.Env = append(os.Environ(), "XUI_CONFINE_HELPER="+string(raw))
				stdin, _ := helper.StdinPipe()
				stdout, _ := helper.StdoutPipe()
				helper.Stderr = os.Stderr
				if err := helper.Start(); err != nil {
					t.Fatal(err)
				}
				var answered []string
				for lines := bufio.NewScanner(stdout); lines.Scan(); {
					if json.Unmarshal(lines.Bytes(), &answered) == nil {
						break
					}
				}
				_ = stdin.Close()
				_ = helper.Wait()
				if !slices.Equal(answered, want) {
					t.Fatalf("the relay reached %v, want %v (this end: %v)", answered, want, end.Err())
				}
			})
		}
	}
	if out, err := exec.Command("nft", "list", "tables").Output(); err != nil || strings.Contains(string(out), "manifold_"+BenchFirewallOwner) {
		t.Fatalf("the confinement outlives the test (%v):\n%s", err, out)
	}
}

// routeBehind sends the relay's packets for the network behind the origin into the test's link, once it is there.
func routeBehind(t *testing.T, dev, via string) {
	for range 100 {
		if exec.Command("ip", "-n", relayNS, "route", "replace", "198.18.6.0/24", "via", via, "dev", dev).Run() == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("no route through %s", dev)
}

// TestGreeterProcess serves greetings inside a namespace for serveIn.
func TestGreeterProcess(t *testing.T) {
	addr := os.Getenv("XUI_CONFINE_GREETER")
	if addr == "" {
		t.Skip("started by TestRealBenchHoldsTheOtherServer")
	}
	greeter(t, addr)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func serveIn(t *testing.T, ns, addr string) {
	t.Helper()
	cmd := exec.Command("ip", "netns", "exec", ns, os.Args[0], "-test.run", "^TestGreeterProcess$")
	cmd.Env = append(os.Environ(), "XUI_CONFINE_GREETER="+addr)
	stdin, _ := cmd.StdinPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Wait() })
}

func greetedAgain(addr string) bool { return greeted(addr) }
