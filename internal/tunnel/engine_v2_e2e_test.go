//go:build linux

package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// e2eEnd is one end of a tunnel as a process in its own network namespace runs it.
type e2eEnd struct {
	Tunnel Tunnel
	// Beside are tunnels that run with it, for whom the end checks nothing.
	Beside []Tunnel
	Dir    string
	// Serve are ports this end answers on for the other to reach through the tunnel.
	Serve []int
	// Cover makes this end answer as the site of that name whose TLS vision borrows.
	Cover string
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
	if end.Cover != "" {
		serveCover(t, end.Cover)
	}
	m := newManager(end.Dir, func() string { return os.Getenv("XUI_BACKPACK_BIN") })
	defer m.RemoveAll()
	stop := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(stop) }()
	if len(end.Check) == 0 {
		for {
			m.Reconcile(append([]Tunnel{end.Tunnel}, end.Beside...))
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
	for {
		select {
		case <-stop:
			return
		case <-time.After(time.Second):
			m.Reconcile(append([]Tunnel{end.Tunnel}, end.Beside...))
		}
	}
}

// serveCover is a site with TLS 1.3 and HTTP/2, which is all REALITY asks of one.
func serveCover(t *testing.T, name string) {
	t.Helper()
	cert, key, err := derivedCertificate("a site of the test's own", name)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp", "127.0.0.1:443", &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13, NextProtos: []string{"h2", "http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = (&http.Server{ReadHeaderTimeout: time.Second}).Serve(l) }()
}

func runChecks(m *Manager, end e2eEnd) e2eReport {
	started := time.Now()
	var r e2eReport
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		m.Reconcile(append([]Tunnel{end.Tunnel}, end.Beside...))
		for _, st := range m.Statuses() {
			if st.ID == end.Tunnel.ID {
				r.Status = st
			}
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
				in := bufio.NewReader(c)
				// A PROXY protocol v2 header is twelve fixed bytes, two of kind and two of length.
				if head, err := in.Peek(16); err == nil && string(head[:12]) == "\r\n\r\n\x00\r\nQUIT\n" {
					_, _ = in.Discard(16 + int(head[14])<<8 + int(head[15]))
				}
				buf := make([]byte, streamBytes)
				if _, err := io.ReadFull(in, buf); err != nil {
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
func namespacePair(t *testing.T, second bool) (relay, panel string) {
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
	if second {
		run("-n", panel, "link", "add", "out0", "type", "veth", "peer", "name", "out1")
		run("-n", panel, "addr", "add", "10.99.0.1/24", "dev", "out0")
		run("-n", panel, "link", "set", "out0", "up")
		run("-n", panel, "link", "set", "out1", "up")
		run("-n", panel, "route", "add", "default", "via", "10.99.0.2", "dev", "out0")
	}
	return relay, panel
}

// namesIn gives a namespace a hosts file of its own, which ip netns exec puts in place of the system's.
func namesIn(t *testing.T, ns, line string) {
	t.Helper()
	dir := filepath.Join("/etc/netns", ns)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "hosts"), []byte("127.0.0.1 localhost\n"+line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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
	// second has the panel's default route on another interface than the one it is reached at.
	second bool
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
			c.noUDP = tr.managed()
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
	second := TunnelSettings{Carrier: CarrierSNI, LocalIP: "10.80.0.1/30", PeerIP: "10.80.0.2"}
	cases = append(cases, v2Case{name: "direct sni to a server's second address", settings: second, back: true, second: true})
	cases = append(cases, v2Case{name: "direct xdi dialled by the client end, with error correction", settings: fec})
	for _, tr := range []string{"tcp", "kcp", TransportXHTTP} {
		cases = append(cases, v2Case{name: tr + " with the user's address", settings: TunnelSettings{Transport: tr, ProxyProtocol: true}, noUDP: true})
	}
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
	// The namespaces reach nothing but each other, so what they run beside BackPack is fetched here.
	store := &helperStore{dir: func() string { return helperDir }, arch: runtime.GOARCH, get: httpGet, fetching: map[string]bool{}, failed: map[string]helperFailure{}}
	for _, tool := range []string{HelperSingBox, HelperNaive, HelperXray} {
		if !store.installed(tool) {
			store.fetch(tool)
		}
		if failed := store.failed[tool].err; failed != nil && os.Getenv("CI") != "" {
			t.Fatal(failed)
		}
	}
	for _, c := range v2Cases() {
		t.Run(c.name, func(t *testing.T) {
			if mod := needsModule(c.settings); mod != "" && exec.Command("modprobe", mod).Run() != nil {
				if os.Getenv("CI") != "" {
					t.Fatalf("this kernel has no %s", mod)
				}
				t.Skipf("this kernel has no %s", mod)
			}
			relay, panel := v2Ends(t, c)
			for _, tool := range append(HelpersFor(relay.Tunnel), HelpersFor(panel.Tunnel)...) {
				if !store.installed(tool) {
					t.Skipf("%s could not be fetched", tool)
				}
			}
			nsRelay, nsPanel := namespacePair(t, c.second)
			if relay.Cover != "" {
				namesIn(t, nsRelay, "127.0.0.1 "+relay.Cover)
			}
			_, panelOut, stopPanel := startE2EEnd(t, nsPanel, panel)
			defer stopPanel()
			_, relayOut, stopRelay := startE2EEnd(t, nsRelay, relay)
			defer stopRelay()
			ends := map[string]*bufio.Scanner{"relay": relayOut}
			if len(panel.Check) > 0 {
				ends["client end"] = panelOut
			}
			for name, out := range ends {
				r := readReport(t, out)
				if r.Status.State != StateUp || len(r.Errors) > 0 {
					t.Errorf("the %s's ports: state %s %q, %v (last log line %q)", name, r.Status.State, r.Status.Error, r.Errors, r.Log)
				}
				t.Logf("%s up after %s, %.1f ms, paths %d, %q", name, r.Took.Round(time.Millisecond), r.Status.LatencyMs, len(r.Status.Paths), r.Status.Error)
			}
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
	other := Mirror(end, "192.0.2.1")
	if c.second {
		other.Settings.LocalAddr = "192.0.2.2"
	}
	other = normalized(t, other)
	other.ID = 2
	relay = e2eEnd{Tunnel: end, Dir: filepath.Join(t.TempDir(), "relay")}
	panel = e2eEnd{Tunnel: other, Dir: filepath.Join(t.TempDir(), "panel"), Serve: []int{7000}}
	if s.Transport != "udp" {
		relay.Check = append(relay.Check, e2eCheck{5000, ProtoTCP})
	}
	if !c.noUDP {
		relay.Check = append(relay.Check, e2eCheck{5000, ProtoUDP})
	}
	if c.back {
		relay.Serve = []int{8000}
		panel.Check = []e2eCheck{{6000, ProtoTCP}, {6000, ProtoUDP}}
	}
	if s.Transport == TransportVision {
		relay.Cover = end.Settings.SNI
	}
	return relay, panel
}

func kindOf(s TunnelSettings) string {
	if s.Carrier != "" {
		return KindL3
	}
	return KindReverse
}

// TestRealPckOfBothReleasesOnOneServer has a 1.8.5 pck tunnel run on both servers while a 2.1 one comes
// up beside it and carries traffic, and the other way round.
func TestRealPckOfBothReleasesOnOneServer(t *testing.T) {
	if os.Getenv("XUI_BACKPACK2_BIN") == "" || os.Getenv("XUI_BACKPACK_BIN") == "" {
		t.Skip("set XUI_BACKPACK_BIN and XUI_BACKPACK2_BIN to the two releases' binaries, as root")
	}
	old := normalized(t, Tunnel{ID: 7, Name: "old", Kind: KindL3, Role: RoleServer, Enabled: true, Settings: TunnelSettings{
		Carrier: CarrierPCK, Port: 20600, Token: "the-secret-of-the-old-one", RemoteAddr: "192.0.2.2", LocalIP: "10.80.9.1/30", PeerIP: "10.80.9.2",
		Forwards: []PortForward{{Listen: "5000", Target: "7000", Proto: ProtoBoth}},
	}})
	oldPanel := normalized(t, Mirror(old, "192.0.2.1"))
	oldPanel.ID = 8
	relay, panel := v2Ends(t, v2Case{settings: TunnelSettings{Transport: "pck"}})
	relay.Beside, panel.Beside = []Tunnel{old}, []Tunnel{oldPanel}
	relay.Tunnel.Settings.Forwards[0].Listen = "5001"
	for i := range relay.Check {
		relay.Check[i].Port = 5001
	}
	for name, judged := range map[string]e2eEnd{
		"2.1 beside 1.8.5": relay,
		"1.8.5 beside 2.1": {Tunnel: old, Beside: []Tunnel{relay.Tunnel}, Dir: relay.Dir, Check: []e2eCheck{{5000, ProtoTCP}, {5000, ProtoUDP}}},
	} {
		t.Run(name, func(t *testing.T) {
			nsRelay, nsPanel := namespacePair(t, false)
			_, _, stopPanel := startE2EEnd(t, nsPanel, panel)
			defer stopPanel()
			_, out, stopRelay := startE2EEnd(t, nsRelay, judged)
			defer stopRelay()
			if r := readReport(t, out); r.Status.State != StateUp || len(r.Errors) > 0 {
				t.Errorf("state %s %q, %v (last log line %q)", r.Status.State, r.Status.Error, r.Errors, r.Log)
			}
		})
	}
}

// TestRealMuxedTunnelsServeACrowdBesideStalledPhones has phones stop reading in a download, as one that leaves
// its network does, and then others come: on Setup's numbers they got nothing from kcp and half from wssmux.
func TestRealMuxedTunnelsServeACrowdBesideStalledPhones(t *testing.T) {
	binary := os.Getenv("XUI_BACKPACK2_BIN")
	if binary == "" {
		t.Skip("set XUI_BACKPACK2_BIN to a BackPack v2 release binary")
	}
	const stalled, others = 72, 48
	origin, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer origin.Close()
	go serveDownloads(origin)
	_, target, _ := net.SplitHostPort(origin.Addr().String())
	for i, transport := range []string{"tcpmux", "wssmux", "ledger", "kcp"} {
		t.Run(transport, func(t *testing.T) {
			port := 24600 + 2*i
			relay := normalized(t, Tunnel{ID: 1, Name: "r", Kind: KindReverse, Role: RoleServer, Enabled: true, Settings: TunnelSettings{
				Engine: EngineV2, Transport: transport, Port: port, Token: v2Token, Forwards: []PortForward{{Listen: strconv.Itoa(port + 1), Target: target}},
			}})
			for _, end := range []Tunnel{relay, normalized(t, Mirror(relay, "127.0.0.1"))} {
				base := filepath.Join(t.TempDir(), "t1")
				beside, err := certificateFiles(end)
				if err != nil {
					t.Fatal(err)
				}
				if err := beside.write(base); err != nil {
					t.Fatal(err)
				}
				config := renderBackPackWith(end, extraPorts{}, endFiles{base: base})
				if err := os.WriteFile(base+".toml", []byte(config), 0o600); err != nil {
					t.Fatal(err)
				}
				c, err := startChild(binary, base+".toml", end.Role)
				if err != nil {
					t.Fatal(err)
				}
				defer c.stop()
			}
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port+1))
			for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
				if err = askOrigin(addr); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the tunnel did not come up: %v", err)
				}
			}
			for range stalled {
				c, err := net.Dial("tcp", addr)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				go func() {
					_, _ = c.Write([]byte("d"))
					_, _ = io.ReadFull(c, make([]byte, 64<<10))
				}()
			}
			time.Sleep(5 * time.Second)
			answers := make(chan error, others)
			for range others {
				go func() { answers <- askOrigin(addr) }()
			}
			failed := 0
			for range others {
				if e := <-answers; e != nil {
					failed, err = failed+1, e
				}
			}
			if failed > 0 {
				t.Errorf("%d of %d users got nothing beside %d stalled phones: %v", failed, others, stalled, err)
			}
		})
	}
}

// serveDownloads answers a connection that begins with d by a download without end, and others once.
func serveDownloads(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			ask := make([]byte, 1)
			if _, err := io.ReadFull(c, ask); err != nil {
				return
			}
			for block := make([]byte, 32<<10); ask[0] == 'd' && err == nil; {
				_, err = c.Write(block)
			}
			_, _ = c.Write([]byte("here"))
		}()
	}
}

// askOrigin is one short request through a tunnel, which a phone would give up on after five seconds.
func askOrigin(addr string) error {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("?")); err != nil {
		return err
	}
	_, err = io.ReadFull(c, make([]byte, 4))
	return err
}
