//go:build linux

package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// e2eEnd is one end of a tunnel as a process in its own network namespace runs it.
type e2eEnd struct {
	Tunnel Tunnel
	Dir    string
	// Serve are ports this end answers on for the other to reach through the tunnel.
	Serve []int
	// Check are ports of this end that lead through the tunnel to the other's service.
	Check []e2eCheck
}

type e2eCheck struct {
	Port  int
	Proto string
}

type e2eReport struct {
	Status TunnelStatus
	Took   time.Duration
	Errors []string
	Log    string
}

const e2eEnv = "XUI_TUNNEL_E2E_END"

// TestTunnelEndProcess is not a test: TestRealV2 runs this binary again in each namespace, and
// this is what one end does there, with the panel's own manager.
func TestTunnelEndProcess(t *testing.T) {
	raw := os.Getenv(e2eEnv)
	if raw == "" {
		t.Skip("run by TestRealV2TunnelsCarryTCPAndUDP")
	}
	var end e2eEnd
	if err := json.Unmarshal([]byte(raw), &end); err != nil {
		t.Fatal(err)
	}
	BackPack2Path = func() string { return os.Getenv("XUI_BACKPACK2_BIN") }
	helpers.dir = func() string { return os.Getenv("XUI_HELPERS_DIR") }
	for _, port := range end.Serve {
		serveEcho(t, port)
	}
	m := newManager(end.Dir, func() string { return "" })
	defer m.RemoveAll()
	stop := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(stop) }()
	if len(end.Check) == 0 {
		for {
			m.Reconcile([]Tunnel{end.Tunnel})
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
			}
		}
	}
	report := runChecks(m, end)
	out, _ := json.Marshal(report)
	fmt.Println("REPORT " + string(out))
	<-stop
}

func runChecks(m *Manager, end e2eEnd) e2eReport {
	started := time.Now()
	var r e2eReport
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		m.Reconcile([]Tunnel{end.Tunnel})
		if st := m.Statuses(); len(st) == 1 {
			r.Status = st[0]
		}
		if r.Status.State == StateUp && r.Status.Error == "" {
			break
		}
	}
	r.Took = time.Since(started)
	for _, c := range end.Check {
		var err error
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(c.Port))
		if c.Proto == ProtoUDP {
			err = checkUDP(addr)
		} else {
			err = checkTCP(addr)
		}
		if err != nil {
			r.Errors = append(r.Errors, fmt.Sprintf("%d/%s: %v", c.Port, c.Proto, err))
		}
	}
	if e := m.entries[end.Tunnel.ID]; e != nil && e.child != nil {
		r.Log = e.child.log.lastLine()
	}
	return r
}

// serveEcho answers a TCP stream with the SHA-256 of what it got and then the bytes themselves,
// and each datagram with itself, so a check sees both ways arrive whole.
func serveEcho(t *testing.T, port int) {
	t.Helper()
	l, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	u, err := net.ListenPacket("udp", ":"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, streamBytes)
				if _, err := io.ReadFull(c, buf); err != nil {
					return
				}
				sum := sha256.Sum256(buf)
				_, _ = c.Write(append(sum[:], buf...))
			}()
		}
	}()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := u.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = u.WriteTo(buf[:n], from)
		}
	}()
}

const streamBytes = 4 << 20

func checkTCP(addr string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	sent := make([]byte, streamBytes)
	src := rand.NewChaCha8([32]byte{1})
	_, _ = src.Read(sent)
	go func() { _, _ = c.Write(sent) }()
	got := make([]byte, sha256.Size+streamBytes)
	if n, err := io.ReadFull(bufio.NewReader(c), got); err != nil {
		return fmt.Errorf("%d of %d bytes came back: %w", n, len(got), err)
	}
	if want := sha256.Sum256(sent); !bytes.Equal(got[:sha256.Size], want[:]) || !bytes.Equal(got[sha256.Size:], sent) {
		return errors.New("the bytes that came back are not the ones sent")
	}
	return nil
}

func checkUDP(addr string) error {
	c, err := net.Dial("udp", addr)
	if err != nil {
		return err
	}
	defer c.Close()
	const packets = 100
	got := map[string]bool{}
	buf := make([]byte, 2048)
	for i := range packets {
		msg := []byte(fmt.Sprintf("%04d", i) + strings.Repeat("u", 1000))
		if _, err := c.Write(msg); err != nil {
			return err
		}
		_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		if n, err := c.Read(buf); err == nil && n == len(msg) {
			got[string(buf[:n])] = true
		}
	}
	if len(got) < packets*9/10 {
		return fmt.Errorf("%d of %d datagrams came back", len(got), packets)
	}
	return nil
}

// namespacePair is two servers joined by one link: the relay at 192.0.2.1 and the panel at 192.0.2.2.
func namespacePair(t *testing.T) (relay, panel string) {
	t.Helper()
	tag := "bpv2-" + strconv.Itoa(os.Getpid())
	relay, panel = tag+"r", tag+"p"
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("ip", args...).CombinedOutput(); err != nil {
			t.Fatalf("ip %s: %v %s", strings.Join(args, " "), err, out)
		}
	}
	run("netns", "add", relay)
	t.Cleanup(func() { _ = exec.Command("ip", "netns", "del", relay).Run() })
	run("netns", "add", panel)
	t.Cleanup(func() { _ = exec.Command("ip", "netns", "del", panel).Run() })
	run("-n", relay, "link", "add", "v0", "type", "veth", "peer", "name", "v0", "netns", panel)
	for ns, addr := range map[string]string{relay: "192.0.2.1/24", panel: "192.0.2.2/24"} {
		run("-n", ns, "addr", "add", addr, "dev", "v0")
		run("-n", ns, "link", "set", "v0", "up")
		run("-n", ns, "link", "set", "lo", "up")
	}
	return relay, panel
}

func startE2EEnd(t *testing.T, ns string, end e2eEnd) (stdin io.WriteCloser, out *bufio.Scanner, stop func()) {
	t.Helper()
	raw, err := json.Marshal(end)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("ip", "netns", "exec", ns, os.Args[0], "-test.run", "^TestTunnelEndProcess$", "-test.v")
	cmd.Env = append(os.Environ(), e2eEnv+"="+string(raw))
	stdin, _ = cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out = bufio.NewScanner(stdout)
	out.Buffer(nil, 1<<20)
	return stdin, out, func() {
		_ = stdin.Close()
		go func() { _, _ = io.Copy(io.Discard, stdout) }()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
}

type v2Case struct {
	name     string
	settings TunnelSettings
	// noUDP marks a transport that carries TCP alone, back the client end's ports as well.
	noUDP, back bool
	helper      bool
}

func v2Cases() []v2Case {
	var cases []v2Case
	reverse := func(tr string, edit func(*v2Case)) {
		c := v2Case{name: tr, settings: TunnelSettings{Transport: tr}}
		if edit != nil {
			edit(&c)
		}
		cases = append(cases, c)
	}
	for _, tr := range transportsV2 {
		reverse(tr.name, func(c *v2Case) {
			c.helper = tr.managed()
			c.noUDP = tr.managed()
			c.settings.ProxyProtocol = false
		})
	}
	reverse("tcp", func(c *v2Case) {
		c.name = "tcp with stealth+, splash and stripe"
		c.settings.Encryption, c.settings.Splash, c.settings.Stripe = EncryptionStealthPlus, true, 4
		c.back = true
	})
	reverse("wssmux", func(c *v2Case) {
		c.name = "wssmux with stealth and splash"
		c.settings.Encryption, c.settings.Splash = EncryptionStealth, true
	})
	reverse("tcpmux", func(c *v2Case) {
		c.name = "tcpmux with scrap, aggressive"
		c.settings.Encryption, c.settings.Preset = EncryptionScrap, PresetAggressive
	})
	reverse("chameleon", func(c *v2Case) {
		c.name = "chameleon on ports of its own"
		c.settings.CoverPorts = []int{2083, 2087, 8443}
	})
	reverse("kcp", func(c *v2Case) {
		c.name = "kcp for throughput"
		c.settings.Preset = PresetThroughput
	})
	for _, c := range carriersV2 {
		s := TunnelSettings{Carrier: c.name, LocalIP: "10.80.0.1/30", PeerIP: "10.80.0.2"}
		cases = append(cases, v2Case{name: "direct " + c.name, settings: s, back: true})
	}
	fec := TunnelSettings{Carrier: CarrierXDI, LocalIP: "10.80.0.1/30", PeerIP: "10.80.0.2", Dialer: RoleClient, FECData: 10, FECParity: 3, FECAuth: true}
	cases = append(cases, v2Case{name: "direct xdi dialled by the client end, with error correction", settings: fec})
	return cases
}

// needsModule names the kernel module a carrier cannot do without.
func needsModule(s TunnelSettings) string {
	switch s.Carrier {
	case CarrierFOUGRE, CarrierGUEIPIP:
		return "fou"
	case CarrierXGRE:
		return "ip_gre"
	}
	return ""
}

// TestRealV2TunnelsCarryTCPAndUDP runs both ends of every BackPack v2 kind in two namespaces, each
// under the panel's own manager, and sends 4 MiB and a hundred datagrams through its ports and back.
func TestRealV2TunnelsCarryTCPAndUDP(t *testing.T) {
	binary := os.Getenv("XUI_BACKPACK2_BIN")
	if binary == "" {
		t.Skip("set XUI_BACKPACK2_BIN to a BackPack v2 release binary, as root")
	}
	helperDir := os.Getenv("XUI_HELPERS_DIR")
	if helperDir == "" {
		helperDir = t.TempDir()
	}
	t.Setenv("XUI_HELPERS_DIR", helperDir)
	for _, c := range v2Cases() {
		t.Run(c.name, func(t *testing.T) {
			if mod := needsModule(c.settings); mod != "" && exec.Command("modprobe", mod).Run() != nil {
				if os.Getenv("CI") != "" {
					t.Fatalf("this kernel has no %s", mod)
				}
				t.Skipf("this kernel has no %s", mod)
			}
			if c.settings.Transport == TransportVision && os.Getenv("XUI_E2E_INTERNET") == "" {
				t.Log("vision borrows a site's TLS, which a namespace without a way out cannot reach")
				return
			}
			relay, panel := v2Ends(t, c)
			nsRelay, nsPanel := namespacePair(t)
			_, _, stopPanel := startE2EEnd(t, nsPanel, panel)
			defer stopPanel()
			_, out, stopRelay := startE2EEnd(t, nsRelay, relay)
			defer stopRelay()
			relayReport := readReport(t, out)
			if relayReport.Status.State != StateUp || len(relayReport.Errors) > 0 {
				t.Errorf("the relay's ports: state %s %q, %v (last log line %q)", relayReport.Status.State, relayReport.Status.Error, relayReport.Errors, relayReport.Log)
			}
			t.Logf("up after %s, %.1f ms, paths %d", relayReport.Took.Round(time.Millisecond), relayReport.Status.LatencyMs, len(relayReport.Status.Paths))
		})
	}
}

func readReport(t *testing.T, out *bufio.Scanner) e2eReport {
	t.Helper()
	var lines []string
	for out.Scan() {
		if raw, ok := strings.CutPrefix(out.Text(), "REPORT "); ok {
			var r e2eReport
			if err := json.Unmarshal([]byte(raw), &r); err != nil {
				t.Fatal(err)
			}
			return r
		}
		lines = append(lines, out.Text())
	}
	t.Fatalf("the end stopped without a report: %s", strings.Join(lines, "\n"))
	return e2eReport{}
}

func v2Ends(t *testing.T, c v2Case) (relay, panel e2eEnd) {
	t.Helper()
	s := c.settings
	s.Engine, s.Port, s.Token = EngineV2, 20443, "0123456789abcdef0123456789abcdef0123456789abcdef"
	s.RemoteAddr = "192.0.2.2"
	if s.Transport == TransportNative {
		s.SNI = "192.0.2.1"
	}
	proto := ProtoBoth
	if c.noUDP {
		proto = ProtoTCP
	}
	s.Forwards = []PortForward{{Listen: "5000", Target: "7000", Proto: proto}}
	if s.Transport == "udp" {
		s.Forwards[0].Proto = ProtoUDP
	}
	if c.back {
		s.ReverseForwards = []PortForward{{Listen: "6000", Target: "8000", Proto: ProtoBoth}}
	}
	end := normalized(t, Tunnel{ID: 1, Name: "e2e", Kind: kindOf(s), Role: RoleServer, Enabled: true, Settings: s})
	other := normalized(t, Mirror(end, "192.0.2.1"))
	other.ID = 2
	relay = e2eEnd{Tunnel: end, Dir: filepath.Join(t.TempDir(), "relay")}
	panel = e2eEnd{Tunnel: other, Dir: filepath.Join(t.TempDir(), "panel"), Serve: []int{7000}}
	if s.Transport != "udp" {
		relay.Check = append(relay.Check, e2eCheck{5000, ProtoTCP})
	}
	if !c.noUDP {
		relay.Check = append(relay.Check, e2eCheck{5000, ProtoUDP})
	}
	return relay, panel
}

func kindOf(s TunnelSettings) string {
	if s.Carrier != "" {
		return KindL3
	}
	return KindReverse
}
