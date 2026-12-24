package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/amneziawgnet"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// fakeBenchEngine stands in for the host: which ends run, the firewall, the test port,
// and what each candidate measures. The real paths have tests of their own in tunnel.
type fakeBenchEngine struct {
	mu       sync.Mutex
	running  map[string]tunnel.Tunnel
	started  []tunnel.Tunnel
	stopped  int
	refuse   map[string]error
	firewall []netip.Addr
	closed   int
	listened bool
	serving  bool
	metrics  func(t tunnel.Tunnel) tunnel.BenchMetrics
	block    string
	// ephemeral is the kernel's range for outgoing connections' ports; Linux's when unset.
	ephemeral [2]int
	// path and load are what the bare path and this server's own traffic look like, fits the
	// largest packet that crosses an interface, and hold how a long flow through a tunnel ends.
	path tunnel.BenchPath
	load tunnel.BenchHostLoad
	fits int
	hold func(t tunnel.Tunnel) tunnel.BenchHold
	// tasks lists what was asked, as kind and candidate; heavy counts measurements under way.
	tasks           []string
	heavy, together int
	// sideBySide is the most ends that ran while one was measured.
	sideBySide int
}

func newFakeBenchEngine() *fakeBenchEngine {
	return &fakeBenchEngine{
		running: map[string]tunnel.Tunnel{}, refuse: map[string]error{},
		path: tunnel.BenchPath{TCP: true, UDP: true, LatencyMs: 40, MTU: 1500, DownMbps: 200, UpMbps: 200, SumDownMbps: 210},
	}
}

type fakeBenchEnd struct {
	e   *fakeBenchEngine
	dev string
}

func (f fakeBenchEnd) Stop() {
	f.e.mu.Lock()
	defer f.e.mu.Unlock()
	if _, ok := f.e.running[f.dev]; ok {
		delete(f.e.running, f.dev)
		f.e.stopped++
	}
}

func (fakeBenchEnd) Err() error { return nil }

func (e *fakeBenchEngine) startEnd(t tunnel.Tunnel) (benchEnd, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.refuse[t.Kind]; err != nil {
		return nil, err
	}
	e.running[t.DevName] = t
	e.started = append(e.started, t)
	return fakeBenchEnd{e, t.DevName}, nil
}

type fakeCloser struct{ e *fakeBenchEngine }

func (c fakeCloser) Close() error {
	c.e.mu.Lock()
	c.e.serving = false
	c.e.mu.Unlock()
	return nil
}

func (e *fakeBenchEngine) listen(int, []byte, func(local, remote netip.Addr) bool) (io.Closer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.listened, e.serving = true, true
	return fakeCloser{e}, nil
}

func nameOf(t tunnel.Tunnel) string { return strings.TrimPrefix(t.Name, "test ") }

// run answers for the tunnel a task's target leads through, as the relay's end of it would.
func (e *fakeBenchEngine) run(ctx context.Context, task tunnel.BenchTask, phase func(string)) tunnel.BenchOutcome {
	var out tunnel.BenchOutcome
	var t tunnel.Tunnel
	e.mu.Lock()
	for _, r := range e.running {
		_, port, _ := net.SplitHostPort(task.Plan.Dial)
		n, _ := strconv.Atoi(port)
		if dial, _ := tunnel.BenchTarget(r, n); dial == task.Plan.Dial {
			t = r
		}
	}
	e.tasks = append(e.tasks, task.Kind+" "+nameOf(t))
	heavy := task.Kind == tunnel.BenchTaskMeasure || task.Kind == tunnel.BenchTaskSustain
	if heavy {
		e.heavy++
		e.together, e.sideBySide = max(e.together, e.heavy), max(e.sideBySide, len(e.running))
	}
	e.mu.Unlock()
	defer func() {
		if heavy {
			e.mu.Lock()
			e.heavy--
			e.mu.Unlock()
		}
	}()
	switch task.Kind {
	case tunnel.BenchTaskPath:
		out.Path = e.path
		out.Path.Bytes = 3*task.Plan.Cap + task.Plan.HoldCap
	case tunnel.BenchTaskLoad:
		out.Load = e.load
	case tunnel.BenchTaskAwait:
		m := e.metrics(t)
		out.Metrics = tunnel.BenchMetrics{TCP: m.TCP, UDP: m.UDP, Error: m.Error, SetupMs: 120}
		if t.HasInterface() && e.fits > 0 {
			out.DevMTU, out.Metrics.PacketMTU = 1476, min(e.fits, 1476)
			if t.Settings.MTU > 0 {
				out.DevMTU, out.Metrics.PacketMTU = t.Settings.MTU, min(e.fits, t.Settings.MTU)
			}
		}
	case tunnel.BenchTaskMeasure:
		phase(tunnel.BenchPhaseDownload)
		if e.block != "" && nameOf(t) == e.block {
			<-ctx.Done()
			out.Metrics.Error = "cancelled"
			return out
		}
		time.Sleep(3 * time.Millisecond)
		out.Metrics = e.metrics(t)
		out.Metrics.Bytes = planBytes(task.Plan)
	case tunnel.BenchTaskSustain:
		out.Hold = tunnel.BenchHold{State: tunnel.BenchHoldOK, Seconds: 20, StartMbps: 20, EndMbps: 20}
		if e.hold != nil {
			out.Hold = e.hold(t)
		}
		out.Hold.Bytes = task.Plan.HoldCap
	case tunnel.BenchTaskIdle:
		out.Hold = tunnel.BenchHold{Idle: tunnel.BenchIdleOK, IdleSeconds: task.Plan.Hold.Seconds()}
	case tunnel.BenchTaskReconnect:
		phase(tunnel.BenchPhaseReconnect)
		out.Hold.ReconnectMs = 900
	}
	return out
}

func (e *fakeBenchEngine) openFirewall(peer []netip.Addr, _ int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.firewall = peer
	return nil
}

func (e *fakeBenchEngine) closeFirewall() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed++
}

func (*fakeBenchEngine) portsFree(int) error { return nil }
func (*fakeBenchEngine) hasBackPack() bool   { return true }
func (*fakeBenchEngine) cleanup()            {}

func (e *fakeBenchEngine) ephemeralPorts() [2]int {
	if e.ephemeral == ([2]int{}) {
		return [2]int{32768, 60999}
	}
	return e.ephemeral
}

func carries(tcp, udp float64) tunnel.BenchMetrics {
	return tunnel.BenchMetrics{
		TCP: true, UDP: true, LatencyMs: 40, DownMbps: tcp, UpMbps: tcp, LoadDownMbps: tcp, LoadUpMbps: tcp, Streams: 4,
		UDPLatencyMs: 40, UDPDownMbps: udp, UDPUpMbps: udp, Bytes: 1 << 20,
	}
}

// pathMetrics is a path between the two servers as each tunnel would carry it.
func pathMetrics(t tunnel.Tunnel) tunnel.BenchMetrics {
	switch nameOf(t) {
	case "gre":
		return carries(100, 80)
	case "l3:xdi:client":
		return carries(150, 120)
	case "reverse:tcpmux":
		m := carries(180, 20)
		m.UDPLoss = 30
		return m
	case "reverse:udp":
		return tunnel.BenchMetrics{UDP: true, UDPLatencyMs: 38, UDPDownMbps: 200, UDPUpMbps: 200, Warning: "TCP: no TCP connection crossed the tunnel"}
	}
	return tunnel.BenchMetrics{Error: "the tunnel carried no connection within 15s"}
}

func benchSelfOf() benchSelf { return benchSelf{Version: "0.22.0", Edition: "full"} }

func addrsAt(v4 string) func() (string, string) { return func() (string, string) { return v4, "" } }

// peerServer serves a host's peer operations the way the panel's API does for the bench token.
func peerServer(t *testing.T, host *benchState) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op, ok := strings.CutPrefix(r.URL.Path, "/panel/api/tunnels/bench/peer/")
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !host.tokenMatches(token) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		obj, err := host.peer(op, body)
		if errors.Is(err, ErrTunnelBenchGone) {
			w.WriteHeader(http.StatusGone)
		}
		out := map[string]any{"success": err == nil, "obj": obj}
		if err != nil {
			out["msg"] = err.Error()
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newBenchPair(t *testing.T) (relay, origin *benchState, relayEngine, originEngine *fakeBenchEngine, link *TunnelBenchLink) {
	t.Helper()
	initTunnelDB(t)
	relayEngine, originEngine = newFakeBenchEngine(), newFakeBenchEngine()
	relayEngine.metrics = pathMetrics
	relay = &benchState{
		engine: relayEngine, self: benchSelfOf, addrs: addrsAt("198.51.100.7"), now: time.Now, idle: time.Minute,
		pollEvery: 5 * time.Millisecond,
	}
	srv := peerServer(t, relay)
	origin = &benchState{
		engine: originEngine, self: benchSelfOf, addrs: addrsAt("203.0.113.10"), now: time.Now, idle: time.Minute,
		pollEvery: 5 * time.Millisecond,
		client:    func(string) *http.Client { return srv.Client() },
	}
	link, err := relay.makeLink(TunnelBenchLinkRequest{Role: tunnel.RoleServer, Url: srv.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopBench(relay) })
	return relay, origin, relayEngine, originEngine, link
}

// stopBench ends a link the test left open and waits out its watcher, which would otherwise
// save its report into a later test's database a minute on.
func stopBench(b *benchState) {
	b.mu.Lock()
	b.closeHostLocked(BenchCancelled, "the test ended")
	b.mu.Unlock()
	b.watching.Wait()
}

func waitBench(t *testing.T, b *benchState) TunnelBenchReport {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		run, last := b.run, b.last
		b.mu.Unlock()
		if run == nil && last != nil {
			return *last
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the test did not finish")
	return TunnelBenchReport{}
}

// A link made on the relay and run from the origin: every candidate is tried, the best are
// measured in full and tuned, and both servers end with the same picks and nothing running.
func TestTunnelBenchRunsEveryCandidateAndPicksTheBest(t *testing.T) {
	relay, origin, relayEngine, originEngine, link := newBenchPair(t)
	relayEngine.refuse[tunnel.KindIPIP] = errors.New("tunnel: ip link add mfx4 type ipip: exit status 2 (Error: Unknown device type.)")

	keys := []string{"gre", "ipip", "reverse:tcpmux", "reverse:udp", "l3:xdi:client"}
	// The origin is behind a mapped address: the one given wins over the one detected.
	req := TunnelBenchStartRequest{Code: link.Code, Profile: "standard", Keys: keys, Addr4: "203.0.113.20"}
	if _, err := origin.start(req); err != nil {
		t.Fatal(err)
	}
	got := waitBench(t, origin)

	if got.State != BenchDone || !got.Initiator || got.Role != tunnel.RoleClient || got.Peer != "198.51.100.7" {
		t.Fatalf("report %+v", got)
	}
	want := map[string]string{"best": "l3:xdi:client", "tcp": "reverse:tcpmux", "udp": "reverse:udp"}
	if got.Best == nil || got.BestTCP == nil || got.BestUDP == nil ||
		got.Best.Key != want["best"] || got.BestTCP.Key != want["tcp"] || got.BestUDP.Key != want["udp"] {
		t.Fatalf("picks %+v %+v %+v, want %v", got.Best, got.BestTCP, got.BestUDP, want)
	}
	if got.Best.RemoteAddr != "198.51.100.7" || got.Best.Dialer != tunnel.RoleClient {
		t.Fatalf("best %+v, want l3 dialled from the client at the relay", got.Best)
	}
	// One list, best first: what worked by its score, then what failed, then what was skipped.
	var order []string
	for _, r := range got.Results {
		order = append(order, r.Key)
	}
	if want := "l3:xdi:client reverse:tcpmux gre reverse:udp ipip"; strings.Join(order, " ") != want {
		t.Fatalf("listed %v, want %s", order, want)
	}
	byKey := map[string]tunnel.BenchResult{}
	for _, r := range got.Results {
		byKey[r.Key] = r
	}
	if r := byKey["ipip"]; r.State != tunnel.BenchSkipped || r.Reason != tunnel.BenchNoKernel || r.Where != tunnel.RoleServer {
		t.Fatalf("ipip %s: %q", r.State, r.Error)
	}
	if r := byKey["l3:xdi:client"]; r.Stage != tunnel.BenchStageFull || r.Rounds < 3 || r.Hold.State != tunnel.BenchHoldOK ||
		r.Hold.Idle != tunnel.BenchIdleOK || r.Hold.ReconnectMs != 900 {
		t.Fatalf("the best was not measured in full and held: %+v", r)
	}
	if strings.Join(got.Findings, " ") != tunnel.BenchPathClean || got.Path == nil || got.Path.DownMbps != 200 {
		t.Fatalf("the path reads as %v, %+v", got.Findings, got.Path)
	}
	// The relay holds the same outcome as its own and has nothing of the test running.
	relayLast := waitBench(t, relay)
	if relayLast.Initiator || relayLast.Role != tunnel.RoleServer || relayLast.Peer != "203.0.113.20" ||
		relayLast.State != BenchDone || relayLast.Best == nil || relayLast.Best.Key != want["best"] ||
		relayLast.Addr4 != "198.51.100.7" || relayLast.PeerAddr4 != "203.0.113.20" || got.PeerAddr4 != "198.51.100.7" {
		t.Fatalf("relay's report %+v", relayLast)
	}
	for name, e := range map[string]*fakeBenchEngine{"relay": relayEngine, "origin": originEngine} {
		if len(e.running) != 0 || e.stopped != len(e.started) || e.closed == 0 {
			t.Fatalf("%s: %d ends still run, %d of %d stopped, firewall closed %d times", name, len(e.running), e.stopped, len(e.started), e.closed)
		}
	}
	if !originEngine.listened || originEngine.serving || relayEngine.listened {
		t.Fatalf("the origin answers measurements, the relay makes them: %v %v %v", originEngine.listened, originEngine.serving, relayEngine.listened)
	}
	if fw := relayEngine.firewall; len(fw) != 1 || fw[0].String() != "203.0.113.20" {
		t.Fatalf("the relay's firewall was opened for %v", fw)
	}
	if relay.tokenMatches(strings.Repeat("0", 64)) || relay.host != nil {
		t.Fatal("the relay still holds the link after the test")
	}
	var rows []model.TunnelBench
	database.GetDB().Order("id").Find(&rows)
	if len(rows) != 2 || rows[0].Initiator == rows[1].Initiator || rows[0].Best != want["best"] || rows[1].Best != want["best"] {
		t.Fatalf("history rows %+v", rows)
	}
}

// The link's token reaches the test once: a second server cannot take it over.
func TestTunnelBenchLinkServesOneServer(t *testing.T) {
	relay, _, _, _, link := newBenchPair(t)
	inv, err := tunnel.ParseBenchInvite(link.Code, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	hello := func(key string) error {
		raw, _ := json.Marshal(benchHello{ID: inv.ID, Proto: tunnel.BenchProto, Kinds: catalogueID(), Role: tunnel.RoleClient, Addr4: "203.0.113.10", Key: key})
		_, err := relay.peer(BenchPeerHello, raw)
		return err
	}
	first, second := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	if err := hello(first); err != nil {
		t.Fatal(err)
	}
	if err := hello(first); err != nil {
		t.Fatalf("the same server greeting again was refused: %v", err)
	}
	if err := hello(second); err == nil || !strings.Contains(err.Error(), "used by another server") {
		t.Fatalf("another server took the link: %v", err)
	}
	// An end no test tries is refused before anything runs.
	for want, req := range map[string]benchEndRequest{
		"not a tunnel this server's test knows": {Key: "vxlan"},
		"MTU 9000":                              {Key: "gre", Tuning: tunnel.BenchTuning{MTU: 9000}},
		"MTU 1300":                              {Key: "reverse:tcpmux", Tuning: tunnel.BenchTuning{MTU: 1300}},
		"not ones the test tries":               {Key: "reverse:tcpmux", Tuning: tunnel.BenchTuning{Stripe: 31}},
		"holds at most":                         {Key: "gre", Slot: 4000},
	} {
		req.Op, req.PairID, req.Token = "start", tunnel.NewPairID(), tunnel.NewToken()
		raw, _ := json.Marshal(req)
		if _, err := relay.peer(BenchPeerEnd, raw); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", req, err, want)
		}
	}
}

// Links drew their ports from 30000 to 54999, inside the range outgoing connections take
// theirs from, so on a busy server one held a port of the span and the test could not start.
// Above those, one link in thirty held Xray's API port, which every full panel listens on: the
// server that makes the link does not see it on the other, and the test could not start there.
func TestTunnelBenchLinkKeepsItsPortsOffBusyRanges(t *testing.T) {
	panelOwn := map[int]string{
		tunnel.HealthPort: "the health check", defaultXrayAPIPort: "Xray's API", panelEgressBasePort: "the panel's egress",
		amneziawgnet.EgressBasePort: "AmneziaWG's egress",
	}
	for id := 1; id <= 1000; id++ {
		panelOwn[nodeEgressBasePort+id] = "a node's egress"
		panelOwn[tuic.SOCKSPortForInbound(id)] = "a TUIC relay"
		panelOwn[amneziawgnet.SOCKSPortForInbound(id)] = "an AmneziaWG relay"
	}
	cases := []struct {
		name      string
		ephemeral [2]int
		within    [2]int
	}{
		{"above outgoing connections and the inbound forms' random ports", [2]int{32768, 60999}, [2]int{61000, 65535}},
		{"below both servers' outgoing connections", [2]int{61000, 65535}, [2]int{10000, 32767}},
		{"anywhere when outgoing connections take every port", [2]int{1024, 65535}, [2]int{10000, 65535}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			initTunnelDB(t)
			engine := newFakeBenchEngine()
			engine.ephemeral = c.ephemeral
			b := &benchState{engine: engine, self: benchSelfOf, addrs: addrsAt("198.51.100.7"), now: time.Now, idle: time.Minute}
			t.Cleanup(func() {
				_ = b.cancel()
				b.watching.Wait()
			})
			for range 50 {
				link, err := b.makeLink(TunnelBenchLinkRequest{Role: tunnel.RoleServer, Url: "https://relay.example.com:2053/"})
				if err != nil {
					t.Fatal(err)
				}
				first, last := link.Port, link.Port+tunnel.BenchPortSpan-1
				if first < c.within[0] || last > c.within[1] {
					t.Fatalf("the link's ports %d to %d are outside %d to %d", first, last, c.within[0], c.within[1])
				}
				for port, what := range panelOwn {
					if port >= first && port <= last {
						t.Fatalf("the link's ports %d to %d hold %d, %s of the other panel", first, last, port, what)
					}
				}
			}
		})
	}
}

// A driver that goes quiet leaves nothing running on the other server.
func TestTunnelBenchEndsWhenTheOtherServerGoesQuiet(t *testing.T) {
	relay, _, relayEngine, _, link := newBenchPair(t)
	relay.idle = 50 * time.Millisecond
	inv, _ := tunnel.ParseBenchInvite(link.Code, time.Now())
	raw, _ := json.Marshal(benchHello{ID: inv.ID, Proto: tunnel.BenchProto, Kinds: catalogueID(), Role: tunnel.RoleClient, Addr4: "203.0.113.10", Key: strings.Repeat("ab", 32)})
	if _, err := relay.peer(BenchPeerHello, raw); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(benchEndRequest{Op: "start", Slot: 0, Key: "gre", PairID: tunnel.NewPairID(), Token: tunnel.NewToken()})
	if _, err := relay.peer(BenchPeerEnd, raw); err != nil {
		t.Fatal(err)
	}
	last := waitBench(t, relay)
	if last.State != BenchFailed || !strings.Contains(last.Error, "stopped talking") {
		t.Fatalf("report %+v", last)
	}
	if len(relayEngine.running) != 0 || relayEngine.closed != 1 {
		t.Fatalf("after the driver went quiet %d ends run, firewall closed %d times", len(relayEngine.running), relayEngine.closed)
	}
}

// Cancelled on the relay, the test stops on the origin too, with the reason.
func TestTunnelBenchCancelledOnTheOtherServerStopsTheDriver(t *testing.T) {
	relay, origin, relayEngine, originEngine, link := newBenchPair(t)
	relayEngine.block = "reverse:tcpmux"
	if _, err := origin.start(TunnelBenchStartRequest{Code: link.Code, Profile: "quick", Keys: []string{"gre", "reverse:tcpmux", "l3:xdi:client"}}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; {
		if s := origin.view(); s.Active != nil && s.Active.Current == "reverse:tcpmux" && s.Active.Phase == tunnel.BenchPhaseDownload {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the test never reached the blocked candidate")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := relay.cancel(); err != nil {
		t.Fatal(err)
	}
	got := waitBench(t, origin)
	if got.State != BenchFailed || !strings.Contains(got.Error, "no longer holds this test") {
		t.Fatalf("origin's report %+v", got)
	}
	if len(originEngine.running) != 0 || originEngine.serving {
		t.Fatal("the origin kept its side of the test")
	}
	if relayLast := waitBench(t, relay); relayLast.State != BenchCancelled {
		t.Fatalf("relay's report %+v", relayLast)
	}
}
