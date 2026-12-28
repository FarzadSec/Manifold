//go:build linux

package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// fbNet is a client, a relay and origins in namespaces of their own; the veth pairs named mft<n>
// stand in for the tunnels' devices, which this kernel may have no module for.
const (
	fbUser  = "fbuser"
	fbRelay = "fbrelay"
)

func fbOrigin(n int) string { return fmt.Sprintf("fborigin%d", n) }

func netnsDel(ns string) error {
	return exec.CommandContext(context.Background(), "ip", "netns", "del", ns).Run()
}

func buildBalanceNet(t *testing.T, origins int) {
	t.Helper()
	names := []string{fbUser, fbRelay}
	for n := 1; n <= origins; n++ {
		names = append(names, fbOrigin(n))
	}
	drop := func() {
		for _, ns := range names {
			_ = netnsDel(ns)
		}
	}
	drop()
	t.Cleanup(drop)
	for _, ns := range names {
		run(t, "ip", "netns", "add", ns)
		run(t, "ip", "-n", ns, "link", "set", "lo", "up")
	}
	pair := func(b, devA, devB, addrA, addrB string) {
		run(t, "ip", "link", "add", "fbtmpa", "netns", fbRelay, "type", "veth", "peer", "name", "fbtmpb", "netns", b)
		run(t, "ip", "-n", fbRelay, "link", "set", "fbtmpa", "name", devA, "up")
		run(t, "ip", "-n", b, "link", "set", "fbtmpb", "name", devB, "up")
		run(t, "ip", "-n", fbRelay, "addr", "add", addrA, "dev", devA)
		run(t, "ip", "-n", b, "addr", "add", addrB, "dev", devB)
	}
	pair(fbUser, "wan0", "eth0", "10.92.0.1/16", "10.92.0.2/16")
	for n := 1; n <= origins; n++ {
		pair(fbOrigin(n), fmt.Sprintf("mft%d", n), "eth0", fmt.Sprintf("10.80.%d.1/30", n), fmt.Sprintf("10.80.%d.2/30", n))
	}
}

// inNS runs fn on a thread that has joined the namespace; the sockets fn opens stay in it.
func inNS(t *testing.T, ns string, fn func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		home, err := os.Open("/proc/thread-self/ns/net")
		if err != nil {
			done <- err
			return
		}
		defer home.Close()
		f, err := os.Open("/var/run/netns/" + ns)
		if err != nil {
			done <- err
			return
		}
		defer f.Close()
		if err := unix.Setns(int(f.Fd()), unix.CLONE_NEWNET); err != nil {
			done <- err
			return
		}
		err = fn()
		// Home again before it is let go: Go parks its main thread for good when a goroutine ends locked to
		// it, and /proc/net, which Listeners reads, is that thread's namespace.
		if unix.Setns(int(home.Fd()), unix.CLONE_NEWNET) == nil {
			runtime.UnlockOSThread()
		}
		done <- err
	}()
	if err := <-done; err != nil {
		t.Fatalf("in %s: %v", ns, err)
	}
}

// startOrigin answers the panel's health echoes, says which origin it is over UDP on port 5000,
// and streams its number without end on TCP 5001.
func startOrigin(t *testing.T, n int) {
	t.Helper()
	answerAs(t, n)
	addr := netip.MustParseAddr(fmt.Sprintf("10.80.%d.2", n))
	inNS(t, fbOrigin(n), func() error {
		r := newEchoResponder(HealthPort)
		r.serve([]netip.Addr{addr}, []netip.Prefix{netip.PrefixFrom(addr, 30).Masked()})
		t.Cleanup(r.close)
		stream, err := net.Listen("tcp4", ":5001")
		if err != nil {
			return err
		}
		t.Cleanup(func() { _ = stream.Close() })
		go serveTCP(stream, func(c net.Conn) {
			go func() { _, _ = io.Copy(io.Discard, c) }()
			block := bytes.Repeat([]byte{byte('0' + n)}, 4096)
			for {
				if _, err := c.Write(block); err != nil {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
		return nil
	})
}

func serveTCP(l net.Listener, fn func(net.Conn)) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			fn(c)
		}()
	}
}

// blackhole makes an origin drop everything without a word, as a tunnel that a filter killed does.
func blackhole(t *testing.T, n int) {
	t.Helper()
	run(t, "ip", "netns", "exec", fbOrigin(n), "nft", "add table inet fbdrop; add chain inet fbdrop in { type filter hook prerouting priority -400; policy drop; }")
}

func unblackhole(t *testing.T, n int) {
	t.Helper()
	run(t, "ip", "netns", "exec", fbOrigin(n), "nft", "delete table inet fbdrop")
}

// fbGroups is what a helper process runs: stand-in ends over the veth pairs, or real tunnels, and groups.
type fbGroups struct {
	Ends    int
	Tunnels []Tunnel
	Groups  []Group
}

// TestBalanceRelayHelper is one server of the group tests: the real manager and its probes in that server's
// namespace, until standard input ends.
func TestBalanceRelayHelper(t *testing.T) {
	spec := os.Getenv("XUI_TUNNEL_BALANCE_HELPER")
	if spec == "" {
		t.Skip("started by the TestRealGroup tests")
	}
	var in fbGroups
	if err := json.Unmarshal([]byte(spec), &in); err != nil {
		t.Fatal(err)
	}
	m := newManager(t.TempDir(), func() string { return os.Getenv("XUI_BACKPACK_BIN") })
	m.binary2 = func() string { return os.Getenv("XUI_BACKPACK2_BIN") }
	if len(in.Tunnels) > 0 {
		defer m.StopAll()
		m.Reconcile(in.Tunnels)
	}
	for n := 1; n <= in.Ends; n++ {
		e := &entry{since: time.Now(), t: Tunnel{ID: n, Name: fmt.Sprintf("t%d", n), Kind: KindGRE, Role: RoleServer, Enabled: true, Settings: TunnelSettings{
			LocalIP: fmt.Sprintf("10.80.%d.1/30", n), PeerIP: fmt.Sprintf("10.80.%d.2", n),
		}}}
		m.entries[n] = e
		m.ensureProber(e)
	}
	runBalanceHelper(m, in)
}

// helperProcess starts the helper in a namespace; output is what it has said so far.
func helperProcess(t *testing.T, ns string, in fbGroups) (output func() string) {
	t.Helper()
	output, _ = savingHelper(t, ns, in)
	return output
}

// savingHelper is helperProcess with save, which hands it other tunnels and groups while it runs.
func savingHelper(t *testing.T, ns string, in fbGroups) (output func() string, save func(fbGroups)) {
	t.Helper()
	spec, _ := json.Marshal(in)
	self, _ := os.Executable()
	cmd := exec.CommandContext(context.Background(), "ip", "netns", "exec", ns, self, "-test.run", "^TestBalanceRelayHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "XUI_TUNNEL_BALANCE_HELPER="+string(spec))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	out := &strings.Builder{}
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w
	go func() {
		s := bufio.NewScanner(r)
		for s.Scan() {
			mu.Lock()
			fmt.Fprintln(out, s.Text())
			mu.Unlock()
		}
	}()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
		_ = w.Close()
	})
	output = func() string {
		mu.Lock()
		defer mu.Unlock()
		return out.String()
	}
	return output, func(next fbGroups) {
		if err := json.NewEncoder(stdin).Encode(next); err != nil {
			t.Fatal(err)
		}
	}
}

// livingFlow is one client socket that never stops sending; heard is which origin answered last and when.
type livingFlow struct {
	conn   *net.UDPConn
	origin atomic.Int32
	at     atomic.Int64
	gap    atomic.Int64
}

func startLivingFlow(t *testing.T, port int, every time.Duration) *livingFlow {
	t.Helper()
	f := &livingFlow{}
	inNS(t, fbUser, func() error {
		var err error
		f.conn, err = net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(10, 92, 0, 1), Port: port})
		return err
	})
	t.Cleanup(func() { _ = f.conn.Close() })
	go func() {
		var seq [8]byte
		for i := uint64(0); ; i++ {
			binary.BigEndian.PutUint64(seq[:], i)
			if _, err := f.conn.Write(seq[:]); err != nil && strings.Contains(err.Error(), "closed") {
				return
			}
			time.Sleep(every)
		}
	}()
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := f.conn.Read(buf)
			if err != nil {
				if strings.Contains(err.Error(), "closed") {
					return
				}
				continue
			}
			if n > 0 {
				f.origin.Store(int32(buf[0] - '0'))
				now := time.Now().UnixNano()
				if last := f.at.Swap(now); last > 0 && now-last > f.gap.Load() {
					f.gap.Store(now - last)
				}
			}
		}
	}()
	return f
}

func (f *livingFlow) waitOrigin(want int32, within time.Duration) (time.Duration, bool) {
	start := time.Now()
	for time.Since(start) < within {
		if f.origin.Load() == want && f.at.Load() >= start.UnixNano() {
			return time.Since(start), true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return within, false
}

func needBalanceE2E(t *testing.T) {
	t.Helper()
	if os.Getenv("XUI_TUNNEL_E2E") == "" {
		t.Skip("set XUI_TUNNEL_E2E=1 and run as root to balance over real namespaces")
	}
	if os.Geteuid() != 0 {
		t.Fatal("XUI_TUNNEL_E2E is set but the test is not running as root")
	}
}

// download is a client that reads a stream without end; ended is set when the relay or an origin cut it.
type download struct {
	bytes atomic.Int64
	ended atomic.Int64
	from  int
}

func startDownload(t *testing.T, port int) *download {
	t.Helper()
	var c net.Conn
	inNS(t, fbUser, func() error {
		var err error
		c, err = (&net.Dialer{Timeout: 3 * time.Second}).DialContext(context.Background(), "tcp4", fmt.Sprintf("10.92.0.1:%d", port))
		return err
	})
	t.Cleanup(func() { _ = c.Close() })
	d := &download{}
	first := make([]byte, 1)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(c, first); err != nil {
		t.Fatalf("the download did not start: %v", err)
	}
	_ = c.SetReadDeadline(time.Time{})
	d.from = int(first[0] - '0')
	go func() {
		buf := make([]byte, 8192)
		for {
			// A word back now and then, as any request makes, is what meets the new rules.
			_, _ = c.Write([]byte("."))
			_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			n, err := c.Read(buf)
			d.bytes.Add(int64(n))
			var slow net.Error
			if err != nil && (!errors.As(err, &slow) || !slow.Timeout()) {
				d.ended.Store(time.Now().UnixNano())
				return
			}
		}
	}()
	return d
}

// A WireGuard, L2TP or OpenVPN client never stops sending, so its conntrack entry never expires: a failover that
// only rewrote the rules left it on the dead tunnel for as long as it lived.
func TestRealGroupMovesWhatWasOnADeadTunnelAndNothingElse(t *testing.T) {
	needBalanceE2E(t)
	buildBalanceNet(t, 2)
	startOrigin(t, 1)
	startOrigin(t, 2)
	g := Group{
		ID: 1, Name: "lb", Mode: ModeBalance, Members: []int{1, 2}, Enabled: true,
		Forwards: []PortForward{{Listen: "443", Target: "5000", Proto: ProtoUDP}, {Listen: "8443", Target: "5001", Proto: ProtoTCP}},
	}
	output := helperProcess(t, fbRelay, fbGroups{Ends: 2, Groups: []Group{g}})
	time.Sleep(6 * time.Second)
	flows := []*livingFlow{startLivingFlow(t, 443, 20*time.Millisecond), startLivingFlow(t, 443, 20*time.Millisecond)}
	time.Sleep(500 * time.Millisecond)
	if flows[0].origin.Load()+flows[1].origin.Load() != 3 {
		t.Fatalf("the two flows are on origins %d and %d, want one on each\n%s", flows[0].origin.Load(), flows[1].origin.Load(), output())
	}
	downs := []*download{startDownload(t, 8443), startDownload(t, 8443)}
	if downs[0].from+downs[1].from != 3 {
		t.Fatalf("the two downloads are on origins %d and %d, want one on each", downs[0].from, downs[1].from)
	}
	onDead, onLive := flows[0], flows[1]
	if onDead.origin.Load() != 1 {
		onDead, onLive = onLive, onDead
	}
	cut, stays := downs[0], downs[1]
	if cut.from != 1 {
		cut, stays = stays, cut
	}
	onLive.gap.Store(0)
	blackhole(t, 1)
	died := time.Now()
	took, ok := onDead.waitOrigin(2, 45*time.Second)
	if !ok {
		t.Fatalf("the flow is still on the dead tunnel after %s\n%s", took, output())
	}
	if took > 8*time.Second {
		t.Errorf("the flow moved after %s; three lost echoes and a poke should take five seconds at most", took)
	}
	for cut.ended.Load() == 0 && time.Since(died) < 20*time.Second {
		time.Sleep(20 * time.Millisecond)
	}
	if cut.ended.Load() == 0 {
		t.Errorf("the download on the dead tunnel hangs instead of ending, so its app does not connect again\n%s", output())
	}
	t.Logf("after the tunnel died its UDP flow moved in %s and its download ended in %s",
		took.Round(10*time.Millisecond), time.Duration(cut.ended.Load()-died.UnixNano()).Round(10*time.Millisecond))
	had := stays.bytes.Load()
	time.Sleep(time.Second)
	if gap := time.Duration(onLive.gap.Load()); gap > 300*time.Millisecond || onLive.origin.Load() != 2 {
		t.Errorf("the flow on the healthy tunnel was silent for %s", gap)
	}
	if stays.ended.Load() != 0 || stays.bytes.Load() <= had {
		t.Error("the download on the healthy tunnel stopped")
	}

	// Back up, the tunnel gets new connections after its wait, and what moved stays where it is.
	unblackhole(t, 1)
	time.Sleep(10 * time.Second)
	if d := startDownload(t, 8443); d.from != 2 {
		t.Error("the tunnel that just came back got a new connection at once")
	}
	deadline, back := time.Now().Add(40*time.Second), false
	for time.Now().Before(deadline) && !back {
		time.Sleep(time.Second)
		back = startDownload(t, 8443).from == 1
	}
	if !back {
		t.Errorf("the tunnel that came back never got a new connection\n%s", output())
	}
	if onDead.origin.Load() != 2 || stays.ended.Load() != 0 {
		t.Error("the tunnel's return moved connections of the healthy one")
	}
}

// One filtered protocol took a tunnel out of its group for the other as well.
func TestRealGroupKeepsATunnelForTheProtocolThatStillCrosses(t *testing.T) {
	needBalanceE2E(t)
	buildBalanceNet(t, 2)
	startOrigin(t, 1)
	startOrigin(t, 2)
	g := Group{
		ID: 1, Name: "fo", Mode: ModeFailover, Members: []int{1, 2}, Enabled: true,
		Forwards: []PortForward{{Listen: "443", Target: "5000", Proto: ProtoBoth}, {Listen: "8443", Target: "5001", Proto: ProtoTCP}},
	}
	output := helperProcess(t, fbRelay, fbGroups{Ends: 2, Groups: []Group{g}})
	time.Sleep(6 * time.Second)
	udp := startLivingFlow(t, 443, 20*time.Millisecond)
	before := startDownload(t, 8443)
	if _, ok := udp.waitOrigin(1, 5*time.Second); !ok || before.from != 1 {
		t.Fatalf("the first member carries nothing\n%s", output())
	}
	run(t, "ip", "netns", "exec", fbOrigin(1), "nft", "add table inet fbdrop; add chain inet fbdrop in { type filter hook prerouting priority -400; }; add rule inet fbdrop in meta l4proto udp drop")
	if took, ok := udp.waitOrigin(2, 15*time.Second); !ok {
		t.Fatalf("UDP is still on the tunnel that filters it after %s\n%s", took, output())
	}
	time.Sleep(2 * time.Second)
	if after := startDownload(t, 8443); after.from != 1 || before.ended.Load() != 0 {
		t.Fatalf("TCP left the tunnel with UDP: a new download is on origin %d, the old one ended %v", after.from, before.ended.Load() != 0)
	}
}

// A group of real tunnels, a GRE link and a BackPack reverse tunnel, shares a port over both, and a client that never
// stops sending moves from one to the other when its own dies, with what its bytes and connections are counted as.
func TestRealGroupOverALinkAndAReverseTunnel(t *testing.T) {
	needBalanceE2E(t)
	if os.Getenv("XUI_BACKPACK_BIN") == "" {
		t.Skip("set XUI_BACKPACK_BIN to a BackPack release binary to run a reverse tunnel in a group")
	}
	buildBalanceNet(t, 2)
	kernel := exec.CommandContext(context.Background(), "ip", "-n", fbRelay, "link", "add", "fbprobe", "type", "gre", "remote", "10.80.1.2", "local", "10.80.1.1").Run() == nil
	if kernel {
		run(t, "ip", "-n", fbRelay, "link", "del", "fbprobe")
	} else {
		t.Log("this kernel has no GRE: both tunnels are reverse ones, and a veth stands in for the dummy interface")
		run(t, "ip", "-n", fbRelay, "link", "add", groupDevice, "type", "veth", "peer", "name", "fbdummy")
		run(t, "ip", "-n", fbRelay, "link", "set", groupDevice, "up")
		run(t, "ip", "-n", fbRelay, "link", "set", "fbdummy", "up")
	}
	// The veth pairs are the underlay here, so they must not have the names of the links over them.
	var relayEnds []Tunnel
	for n := 1; n <= 2; n++ {
		run(t, "ip", "-n", fbRelay, "link", "set", fmt.Sprintf("mft%d", n), "down")
		run(t, "ip", "-n", fbRelay, "link", "set", fmt.Sprintf("mft%d", n), "name", fmt.Sprintf("under%d", n), "up")
		far := fmt.Sprintf("10.80.%d.2", n)
		end := Tunnel{ID: n, Name: fmt.Sprintf("t%d", n), Kind: KindReverse, Role: RoleServer, Enabled: true, Settings: TunnelSettings{
			Transport: "tcpmux", Port: 7000 + n, Token: fmt.Sprintf("0123456789abcdef012%d", n),
		}}
		if n == 1 && kernel {
			end.Kind, end.Settings = KindGRE, TunnelSettings{LocalAddr: "10.80.1.1", RemoteAddr: far, LocalIP: "10.81.1.1/30", PeerIP: "10.81.1.2"}
		}
		end = normalized(t, end)
		relayEnds = append(relayEnds, end)
		panel := Mirror(end, fmt.Sprintf("10.80.%d.1", n))
		panel.ID, panel.Settings.LocalAddr = 10+n, ""
		answerAs(t, n)
		helperProcess(t, fbOrigin(n), fbGroups{Tunnels: []Tunnel{normalized(t, panel)}})
	}
	g := Group{ID: 1, Name: "mixed", Mode: ModeBalance, Members: []int{1, 2}, Enabled: true, Forwards: []PortForward{{Listen: "443", Target: "5000", Proto: ProtoBoth}}}
	output := helperProcess(t, fbRelay, fbGroups{Tunnels: relayEnds, Groups: []Group{g}})

	// While the tunnels come up a flow may still be moved off one that has not answered yet, so the two
	// are chosen where they are once a few more have been let in and nothing moved.
	var flows []*livingFlow
	deadline := time.Now().Add(90 * time.Second)
	on := map[int32]*livingFlow{}
	for steady := 0; time.Now().Before(deadline) && steady < 3; {
		flows = append(flows, startLivingFlow(t, 443, 50*time.Millisecond))
		time.Sleep(time.Second)
		was := on
		on = map[int32]*livingFlow{}
		for _, f := range flows {
			if n := f.origin.Load(); n > 0 && on[n] == nil {
				on[n] = f
			}
		}
		if steady++; len(on) < 2 || on[1] != was[1] || on[2] != was[2] {
			steady = 0
		}
	}
	if len(on) < 2 {
		t.Fatalf("%d flows reached origins %v, want both\n%s", len(flows), on, output())
	}
	blackhole(t, 1)
	if took, ok := on[1].waitOrigin(2, 60*time.Second); !ok {
		t.Fatalf("the flow did not move to the other tunnel in %s\n%s", took, output())
	} else {
		t.Logf("the flow moved to the reverse tunnel in %s", took.Round(10*time.Millisecond))
	}
	if n := on[2].origin.Load(); n != 2 {
		t.Errorf("the flow of the tunnel that lived is on origin %d\n%s", n, output())
	}
}

// answerAs has origin n say its number over UDP on port 5000.
func answerAs(t *testing.T, n int) {
	t.Helper()
	inNS(t, fbOrigin(n), func() error {
		u, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 5000})
		if err != nil {
			return err
		}
		t.Cleanup(func() { _ = u.Close() })
		go func() {
			buf := make([]byte, 64)
			for {
				k, from, err := u.ReadFromUDP(buf)
				if errors.Is(err, net.ErrClosed) {
					return
				}
				if err == nil {
					_, _ = u.WriteToUDP(append([]byte{byte('0' + n)}, buf[:k]...), from)
				}
			}
		}()
		return nil
	})
}
