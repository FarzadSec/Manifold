package tunnel

import (
	"context"
	"io"
	"math"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
)

var benchTestKey = []byte("0123456789abcdef0123456789abcdef")

func benchOrigin(t *testing.T) string {
	t.Helper()
	port := benchFreePort(t)
	srv, err := ListenBench(port, benchTestKey, loopbackOnly)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return "127.0.0.1:" + strconv.Itoa(port)
}

// faultyPath forwards TCP to target the way a filtered path carries it: each connection
// stops, or slows to slowTo bytes a second, once it has carried so many bytes back.
type faultyPath struct {
	target            string
	cutAt, slowAt     int64
	slowTo            int
	rate, upRate      int
	closed, idleKills atomic.Bool
	mu                sync.Mutex
	conns             []net.Conn
}

func (f *faultyPath) listen(t *testing.T, addr string) string {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			if f.closed.Load() {
				_ = in.Close()
				continue
			}
			go f.carry(in)
		}
	}()
	return l.Addr().String()
}

func (f *faultyPath) carry(in net.Conn) {
	defer in.Close()
	out, err := net.Dial("tcp", f.target)
	if err != nil {
		return
	}
	defer out.Close()
	f.mu.Lock()
	f.conns = append(f.conns, in, out)
	f.mu.Unlock()
	go func() {
		buf := make([]byte, 4<<10)
		for {
			n, err := in.Read(buf)
			if err != nil {
				return
			}
			if f.idleKills.Load() {
				continue
			}
			if f.upRate > 0 {
				time.Sleep(time.Duration(float64(n) / float64(f.upRate) * float64(time.Second)))
			}
			if _, err := out.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 4<<10)
	var carried int64
	for {
		n, err := out.Read(buf)
		if err != nil {
			return
		}
		carried += int64(n)
		rate := f.rate
		switch {
		case f.cutAt > 0 && carried > f.cutAt:
			_, _ = io.Copy(io.Discard, out)
			return
		case f.slowAt > 0 && carried > f.slowAt:
			rate = f.slowTo
		}
		if rate > 0 {
			time.Sleep(time.Duration(float64(n) / float64(rate) * float64(time.Second)))
		}
		if _, err := in.Write(buf[:n]); err != nil {
			return
		}
	}
}

func (f *faultyPath) dropAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		_ = c.Close()
	}
	f.conns = nil
}

// A flow that starts at full speed and is slowed or cut after some megabytes looked perfect
// to the short transfers the test used to stop at.
func TestSustainTellsAFlowThatLastsFromOneSlowedOrCut(t *testing.T) {
	target := benchOrigin(t)
	const mbit = 1e6 / 8
	for _, tc := range []struct {
		name          string
		cutAt, slowAt int64
		want          string
	}{
		{"lasts", 0, 0, BenchHoldOK},
		{"slowed", 0, 6 * mbit, BenchHoldSlowed},
		{"cut", 6 * mbit, 0, BenchHoldCut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &faultyPath{target: target, cutAt: tc.cutAt, slowAt: tc.slowAt, slowTo: 3 * mbit}
			h := Sustain(context.Background(), BenchPlan{
				Dial: f.listen(t, "127.0.0.1:0"), Key: benchTestKey, Hold: 8 * time.Second, Rate: 8,
			}, nil)
			if h.State != tc.want || h.Seconds > 8.5 {
				t.Fatalf("got %+v, want %q within the 8 seconds asked", h, tc.want)
			}
			if h.StartMbps < 7 || h.StartMbps > 8 {
				t.Errorf("paced at 8 Mbps, the flow started at %v", h.StartMbps)
			}
			switch tc.want {
			case BenchHoldSlowed:
				if h.EndMbps < 2 || h.EndMbps > 4.5 {
					t.Errorf("slowed to 3 Mbps, the flow ended at %v", h.EndMbps)
				}
			case BenchHoldCut:
				if h.Bytes < 600_000 || h.Bytes > 760_000 || h.Error == "" {
					t.Errorf("cut after 750 kB, the report says %+v", h)
				}
			}
		})
	}
}

func TestKeepIdleTellsAConnectionThatDiedWhileIdle(t *testing.T) {
	target := benchOrigin(t)
	for _, tc := range []struct {
		name string
		kill bool
		want string
	}{{"kept", false, BenchIdleOK}, {"forgotten on the way", true, BenchIdleDead}} {
		t.Run(tc.name, func(t *testing.T) {
			f := &faultyPath{target: target}
			dial := f.listen(t, "127.0.0.1:0")
			if tc.kill {
				time.AfterFunc(time.Second, func() { f.idleKills.Store(true) })
			}
			h := KeepIdle(context.Background(), BenchPlan{Dial: dial, Key: benchTestKey, Hold: 2 * time.Second})
			if h.Idle != tc.want {
				t.Fatalf("got %+v, want idle %q", h, tc.want)
			}
		})
	}
}

func TestReconnectMeasuresHowLongTheTunnelCarriedNothing(t *testing.T) {
	f := &faultyPath{target: benchOrigin(t)}
	dial := f.listen(t, "127.0.0.1:0")
	started := make(chan struct{}, 1)
	go func() {
		<-started
		time.Sleep(300 * time.Millisecond)
		f.closed.Store(true)
		f.dropAll()
		time.Sleep(1500 * time.Millisecond)
		f.closed.Store(false)
	}()
	h := Reconnect(context.Background(), BenchPlan{Dial: dial, Key: benchTestKey}, func(p string) {
		if p != BenchPhaseReconnect {
			t.Errorf("phase %q", p)
		}
		started <- struct{}{}
	})
	if h.ReconnectMs < 1000 || h.ReconnectMs > 2500 {
		t.Fatalf("down for 1.5 s, measured %v ms", h.ReconnectMs)
	}
}

// smallDatagrams forwards UDP and swallows any packet larger than mtu, saying nothing, as a
// path with a narrow link and filtered ICMP does.
func smallDatagrams(t *testing.T, target string, mtu int) string {
	t.Helper()
	in, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	dst, _ := net.ResolveUDPAddr("udp4", target)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := in.ReadFrom(buf)
			if err != nil {
				return
			}
			if n+28 > mtu {
				continue
			}
			out, err := net.DialUDP("udp4", nil, dst)
			if err != nil {
				return
			}
			req := slices.Clone(buf[:n])
			go func() {
				defer out.Close()
				reply := make([]byte, 4096)
				_, _ = out.Write(req)
				_ = out.SetReadDeadline(time.Now().Add(time.Second))
				if n, err := out.Read(reply); err == nil {
					_, _ = in.WriteTo(reply[:n], from)
				}
			}()
		}
	}()
	return in.LocalAddr().String()
}

// The MTU used to be guessed from 1400, 1360 and 1280; the packet the path really carries
// is now found to within two bytes.
func TestProbePacketMTUFindsTheLargestPacketThatCrosses(t *testing.T) {
	target := benchOrigin(t)
	for _, tc := range []struct{ path, most, low, high int }{
		{9000, 1500, 1500, 1500},
		{1412, 1500, 1410, 1412},
		{1240, 1476, 1238, 1240},
		{900, 1500, 0, 0},
	} {
		got := probePacketMTU(context.Background(), smallDatagrams(t, target, tc.path), benchTestKey, tc.most)
		if got < tc.low || got > tc.high {
			t.Errorf("a path of %d bytes under an interface of %d measured %d", tc.path, tc.most, got)
		}
	}
}

// A slow start or a cap reached early used to be averaged into the rate.
func TestRateIsReadOnceATransferHasSettled(t *testing.T) {
	m := &rateMeter{}
	at := time.Unix(1, 0)
	for i := range 40 {
		n := 125_000 // 20 Mbps over 50 ms
		if i < 10 {
			n = 12_500 * i
		}
		m.add(max(n, 1), at.Add(time.Duration(i)*50*time.Millisecond+time.Millisecond))
	}
	if got := m.settled(5 * time.Second); math.Abs(got-20) > 1.5 {
		t.Fatalf("a transfer that settled at 20 Mbps read as %v", got)
	}
}

// One straggler whose lost packet came again seconds later used to stretch the time four
// streams were measured over: 80 Mbps read as 5, and a path that slows single flows as clean.
func TestAStragglerDoesNotSlowTheOthersDown(t *testing.T) {
	m := &rateMeter{}
	at := time.Unix(1, 0)
	for i := range 30 {
		m.add(500_000, at.Add(time.Duration(i)*50*time.Millisecond+time.Millisecond)) // 80 Mbps
	}
	m.add(1400, at.Add(3400*time.Millisecond))
	if got := m.settled(1500 * time.Millisecond); got < 55 || got > 85 {
		t.Fatalf("four streams of 80 Mbps together read as %v", got)
	}
}

// The streams that share a budget end together; the one still waiting for its first byte
// used to be waited for, and to count as broken.
func TestStreamsEndWhenTheirBudgetIsSpent(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	origin := benchOrigin(t)
	var n atomic.Int32
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	go func() {
		for {
			c, err := proxy.Accept()
			if err != nil {
				return
			}
			to := origin
			if n.Add(1) == 1 {
				to = silent.Addr().String()
			}
			go func() {
				defer c.Close()
				up, err := net.Dial("tcp", to)
				if err != nil {
					return
				}
				defer up.Close()
				go func() { _, _ = io.Copy(up, c) }()
				_, _ = io.Copy(c, up)
			}()
		}
	}()
	var m rateMeter
	p := BenchPlan{Dial: proxy.Addr().String(), Key: benchTestKey, Phase: 20 * time.Second, Cap: 8 << 20}
	began := time.Now()
	if errs := benchDownloads(context.Background(), p, 4, &m); len(errs) != 0 {
		t.Errorf("streams that ended with the budget count as broken: %v", errs)
	}
	if took := time.Since(began); took > 3*time.Second || m.total < 8<<20 {
		t.Errorf("%d bytes in %s", m.total, took)
	}
}

func TestEveryTunnelIsOfferedTheSameUDP(t *testing.T) {
	for _, tc := range []struct{ path, tcp, want float64 }{
		{80, 0, 80},   // a tunnel without TCP was offered 50 whatever the path carried
		{80, 78, 80},  // and one with TCP exactly what one stream of it had reached
		{80, 300, 80}, // so the faster TCP, the better its UDP looked
		{80, 5, 20},
		{0, 30, 30},
		{0, 0, 50},
	} {
		if got := udpStart(tc.path, tc.tcp); got != tc.want {
			t.Errorf("path %v, TCP %v: offered %v, want %v", tc.path, tc.tcp, got, tc.want)
		}
	}
}

// Behind a slow path the buffers on the way hold seconds of data; the test used to wait for
// all of it, 26 seconds for a look meant to take six.
func TestAStreamIsNotFollowedPastItsPhase(t *testing.T) {
	target := benchOrigin(t)
	slow := &faultyPath{target: target, rate: 1e6 / 8, upRate: 1e6 / 8}
	p := BenchPlan{Dial: slow.listen(t, "127.0.0.1:0"), Key: benchTestKey}
	start := time.Now()
	down := &rateMeter{}
	if err := benchDownload(context.Background(), p, time.Second, 0, nil, func(n int, at time.Time) { down.add(n, at) }); err != nil {
		t.Fatal(err)
	}
	n, up, err := benchUpload(context.Background(), p, time.Second, nil)
	if err != nil || n == 0 {
		t.Fatalf("uploaded %d bytes: %v", n, err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("two phases of a second took %s", took)
	}
	if down.settled(time.Second) < 0.7 || down.settled(time.Second) > 1.4 || up < 0.7 || up > 1.4 {
		t.Errorf("a 1 Mbps path read as %v down and %v up", down.settled(time.Second), up)
	}
}

func fullRow(key string, mbps float64) BenchResult {
	return BenchResult{
		BenchCandidate: BenchCandidate{Key: key}, State: BenchOK, Stage: BenchStageFull, Rounds: 3,
		BenchMetrics: BenchMetrics{
			TCP: true, UDP: true, DownMbps: mbps, UpMbps: mbps, LoadDownMbps: mbps, LoadUpMbps: mbps, Streams: 8,
			LatencyMs: 40, LoadLatencyMs: 40, UDPLatencyMs: 40, UDPDownMbps: mbps, UDPUpMbps: mbps,
		},
	}
}

func shortRow(key string, mbps float64) BenchResult {
	r := fullRow(key, mbps)
	r.Stage, r.Rounds, r.Streams, r.LoadDownMbps, r.LoadUpMbps, r.LoadLatencyMs = BenchStageScreen, 0, 0, 0, 0, 0
	return r
}

// The finalists were scored against each other and the rest kept the score of their short
// look, so a candidate at half the speed of a finalist was listed above it.
func TestEveryRowOfATestIsScoredOnOneScale(t *testing.T) {
	// A short look reads a third of what a full round does on this path.
	short := map[string]BenchMetrics{
		"a": shortRow("a", 60).BenchMetrics, "b": shortRow("b", 50).BenchMetrics,
		"c": shortRow("c", 40).BenchMetrics, "d": shortRow("d", 20).BenchMetrics,
	}
	results := []BenchResult{shortRow("d", 20), shortRow("c", 40), fullRow("b", 150), fullRow("a", 180)}
	CalibrateBench(results, short)
	RankBench(results)
	picks := SettleBench(results)
	if results[picks.Best].Key != "a" {
		t.Fatalf("picked %s", results[picks.Best].Key)
	}
	SortBench(results)
	var order []string
	for _, r := range results {
		order = append(order, r.Key)
	}
	if strings.Join(order, "") != "abcd" {
		t.Fatalf("listed %v, want a b c d", order)
	}
	// c would have carried 120 of a's 180 Mbps in full: half of its score is throughput.
	if got, want := results[2].Score, 100*(0.5*120.0/180+0.5); math.Abs(got-want) > 1 || !results[2].Estimated {
		t.Fatalf("c scored %v (estimated %v), want about %v", got, results[2].Estimated, want)
	}
}

func TestARowNeverMeasuredInFullStaysBelowTheBestThatWas(t *testing.T) {
	results := []BenchResult{shortRow("lucky", 500), fullRow("proven", 100)}
	CalibrateBench(results, map[string]BenchMetrics{"proven": shortRow("proven", 100).BenchMetrics})
	RankBench(results)
	if results[0].Score <= results[1].Score {
		t.Fatalf("the short look scored %v, not above %v", results[0].Score, results[1].Score)
	}
	picks := SettleBench(results)
	if results[picks.Best].Key != "proven" || results[picks.TCP].Key != "proven" || results[0].Score >= results[1].Score {
		t.Fatalf("picks %+v with scores %v and %v", picks, results[0].Score, results[1].Score)
	}
}

// Two runs of one path differ by a point or two; the pick must not flip between two tunnels
// that are as good as each other.
func TestScoresWithinTheTestsAccuracyShareTheFirstPlace(t *testing.T) {
	for _, pair := range [][2]float64{{100, 102}, {102, 100}} {
		results := []BenchResult{fullRow("gre", pair[0]), fullRow("gretap", pair[1]), fullRow("slow", 60)}
		RankBench(results)
		picks := SettleBench(results)
		if results[picks.Best].Key != "gre" || results[0].Score != results[1].Score || results[2].Score >= results[0].Score {
			t.Fatalf("at %v Mbps picked %s with scores %v %v %v", pair, results[picks.Best].Key, results[0].Score, results[1].Score, results[2].Score)
		}
	}
}

func TestWhatDoesNotLastCostsATunnelItsPlace(t *testing.T) {
	with := func(change func(*BenchResult)) BenchResult {
		r := fullRow("fast", 100)
		change(&r)
		return r
	}
	for name, fast := range map[string]BenchResult{
		"cut":           with(func(r *BenchResult) { r.Hold.State = BenchHoldCut }),
		"slowed":        with(func(r *BenchResult) { r.Hold = BenchHold{State: BenchHoldSlowed, StartMbps: 20, EndMbps: 5} }),
		"failed rounds": with(func(r *BenchResult) { r.FailedRounds = 1 }),
	} {
		results := []BenchResult{fast, fullRow("steady", 80)}
		if picks := RankBench(results); results[picks.Best].Key != "steady" {
			t.Errorf("%s: the faster tunnel still won with %v to %v", name, results[0].Score, results[1].Score)
		}
	}
	// A dead idle connection or a rate that jumps costs points, though not the place by itself.
	for name, r := range map[string]BenchResult{
		"idle":                       with(func(r *BenchResult) { r.Hold.Idle = BenchIdleDead }),
		"spread":                     with(func(r *BenchResult) { r.Spread = 80 }),
		"never back after a restart": with(func(r *BenchResult) { r.Hold.ReconnectMs = -1 }),
		"back after a minute":        with(func(r *BenchResult) { r.Hold.ReconnectMs = 60000 }),
	} {
		results := []BenchResult{r, fullRow("same", 100)}
		RankBench(results)
		if results[0].Score > results[1].Score-5 {
			t.Errorf("%s: scored %v against %v", name, results[0].Score, results[1].Score)
		}
	}
}

func TestMergeBenchRoundsIsNotMovedByOneBadRound(t *testing.T) {
	good := fullRow("x", 100).BenchMetrics
	bad := fullRow("x", 8).BenchMetrics
	bad.UDPLoss = 30
	m, failed, spread := MergeBenchRounds([]BenchMetrics{good, bad, good, {Error: "nothing"}})
	if m.DownMbps != 100 || m.UDPDownMbps != 100 || failed != 1 {
		t.Fatalf("merged to %v down, %v UDP, %d failed", m.DownMbps, m.UDPDownMbps, failed)
	}
	if spread != 92 || m.UDPLoss != 10 {
		t.Fatalf("spread %v%% and loss %v%%, want 92 and the mean 10", spread, m.UDPLoss)
	}
}

func TestBenchBeatsAsksForMoreThanNoise(t *testing.T) {
	rounds := func(rates ...float64) []BenchMetrics {
		var out []BenchMetrics
		for _, r := range rates {
			out = append(out, fullRow("x", r).BenchMetrics)
		}
		return out
	}
	for _, tc := range []struct {
		name          string
		base, changed []BenchMetrics
		want          bool
	}{
		{"clearly faster", rounds(50, 52), rounds(100, 98), true},
		{"a few points faster", rounds(100, 100), rounds(103, 103), false},
		{"faster once", rounds(100, 100), rounds(150, 90), false},
		{"faster on a path that jumps as much", rounds(60, 140, 100), rounds(110, 150, 80), false},
		{"a changed end that carried nothing", rounds(50, 50), []BenchMetrics{{Error: "x"}, {Error: "x"}}, false},
	} {
		if got, b, c := BenchBeats(tc.base, tc.changed); got != tc.want {
			t.Errorf("%s: %v (%v to %v)", tc.name, got, b, c)
		}
	}
}

func TestDiagnoseBenchNamesWhatThePathDoes(t *testing.T) {
	clean := BenchPath{TCP: true, UDP: true, LatencyMs: 80, MTU: 1500, DownMbps: 180, UpMbps: 180, SumDownMbps: 190}
	with := func(change func(*BenchPath)) BenchPath {
		p := clean
		change(&p)
		return p
	}
	udp := BenchCandidate{Key: "u", Kind: KindReverse, Transport: "kcp"}
	udp2 := BenchCandidate{Key: "u2", Kind: KindReverse, Transport: "quic"}
	tcp := BenchCandidate{Key: "t", Kind: KindReverse, Transport: "tcpmux"}
	for _, tc := range []struct {
		name    string
		path    BenchPath
		results []BenchResult
		want    string
	}{
		{"clean", clean, nil, "clean"},
		{"loss", with(func(p *BenchPath) { p.Loss = 3 }), nil, "loss"},
		{"one stream held at a tenth", with(func(p *BenchPath) { p.DownMbps, p.SumDownMbps = 12, 47 }), nil, "perFlow"},
		{"one stream slowed by the loss, the other not", with(func(p *BenchPath) { p.Loss, p.DownMbps, p.UpMbps, p.SumDownMbps = 7, 42, 155, 147 }), nil, "loss"},
		{"loss, and both streams held", with(func(p *BenchPath) { p.Loss, p.DownMbps, p.UpMbps, p.SumDownMbps = 2, 19, 19, 76 }), nil, "perFlow loss"},
		{"one stream fast enough", with(func(p *BenchPath) { p.LatencyMs, p.DownMbps, p.SumDownMbps = 1, 900, 3000 }), nil, "clean"},
		{"UDP blocked", with(func(p *BenchPath) { p.UDP, p.MTU = false, 0 }), nil, "udpBlocked"},
		{"narrow and cutting", with(func(p *BenchPath) { p.MTU, p.Hold.State = 1420, BenchHoldCut }), nil, "cutsFlows narrowMtu"},
		{"nothing crossed", BenchPath{}, []BenchResult{{BenchCandidate: tcp, State: BenchFailed}}, "unknown"},
		{
			"the origin is behind NAT and only TCP tunnels work",
			BenchPath{},
			[]BenchResult{{BenchCandidate: tcp, State: BenchOK}, {BenchCandidate: udp, State: BenchFailed}, {BenchCandidate: udp2, State: BenchFailed}},
			"udpBlocked",
		},
	} {
		if got := strings.Join(DiagnoseBench(tc.path, tc.results), " "); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTuningTriesOnlyWhatThePathCallsFor(t *testing.T) {
	mux := BenchCandidate{Key: "reverse:tcpmux", Kind: KindReverse, Transport: "tcpmux", Engine: EngineV2}
	xdi := BenchCandidate{Key: "l3:xdi:server", Kind: KindL3, Carrier: "xdi", Dialer: RoleServer, Engine: EngineV2}
	gre := BenchCandidate{Key: "gre", Kind: KindGRE}
	m := BenchMetrics{TCP: true, UDP: true, Streams: 8, DownMbps: 40, UpMbps: 40, LoadDownMbps: 50, LoadUpMbps: 50, LatencyMs: 80}
	for _, tc := range []struct {
		name string
		c    BenchCandidate
		e    BenchEvidence
		m    BenchMetrics
		want []BenchTuning
	}{
		{"a clean path asks for nothing", mux, BenchEvidence{Findings: []string{BenchPathClean}}, m, nil},
		{"a connection held back is spread", mux, BenchEvidence{Findings: []string{BenchPathPerFlow}}, m, []BenchTuning{{Stripe: 8}}},
		{"a cut connection is hidden", mux, BenchEvidence{Findings: []string{BenchPathCuts}}, m, []BenchTuning{{Encryption: "stealth"}}},
		{"loss is repaired on a datagram carrier", xdi, BenchEvidence{LossPct: 3}, m, []BenchTuning{{FECData: 10, FECParity: 5}, {Preset: PresetAggressive}}},
		{"a kernel link has none of these", gre, BenchEvidence{Findings: []string{BenchPathCuts, BenchPathPerFlow}, LossPct: 9}, m, nil},
	} {
		var got []BenchTuning
		for _, v := range tc.c.TuningSteps(tc.e, tc.m) {
			got = append(got, v.BenchTuning)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// A tunnel made from a test worked in the test, whose firewall opening then went away with
// it: behind ufw the dialled end never answered.
func TestAnEndThatNamesTheOtherServerIsLetThroughTheFirewall(t *testing.T) {
	opened, closed := map[string]egress.InputOpening{}, []string{}
	prevOpen, prevClose := openHealthInput, closeHealthInput
	openHealthInput = func(owner string, o egress.InputOpening) error { opened[owner] = o; return nil }
	closeHealthInput = func(owner string) { closed = append(closed, owner) }
	t.Cleanup(func() { openHealthInput, closeHealthInput = prevOpen, prevClose })
	end := func(id int, dialer, peer string) *entry {
		return &entry{t: Tunnel{ID: id, Kind: KindReverse, Role: RoleServer, Settings: TunnelSettings{
			Transport: "tcpmux", Port: 61003, Dialer: dialer, PeerAddr: peer,
			ReverseForwards: []PortForward{{Listen: "9090", Proto: ProtoTCP}},
		}}}
	}
	m := &Manager{entries: map[int]*entry{
		1: end(1, RoleClient, "203.0.113.10"),
		2: end(2, RoleServer, "203.0.113.10"),
		3: end(3, RoleClient, ""),
	}}
	m.openPeersLocked()
	want := egress.InputOpening{From: []netip.Addr{netip.MustParseAddr("203.0.113.10")}, FirstPort: 61003, LastPort: 61004}
	if len(opened) != 1 || !reflect.DeepEqual(opened["tp1"], want) {
		t.Fatalf("opened %+v, want only the end that is dialled and names the other server, with its return port", opened)
	}
	delete(m.entries, 1)
	m.openPeersLocked()
	if !slices.Equal(closed, []string{"tp1"}) {
		t.Fatalf("closed %v after the tunnel went", closed)
	}
}

// A filter that drops a flow leaves both ends waiting. Following a dead stream for longer
// than its phase and a moment more once cost each candidate 5 seconds a stream.
func TestADeadStreamCostsLittleMoreThanItsPhase(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name      string
		last, end time.Duration
		want      time.Duration
	}{
		{"silent since early in a long phase", 0, 20 * time.Second, benchStall},
		{"silent near the end of the phase", 2 * time.Second, 5 * time.Second, 5 * time.Second},
		{"silent only just before the end", 5 * time.Second, 5 * time.Second, 5*time.Second + benchQuiet},
		{"silent through a short phase", 500 * time.Millisecond, 2 * time.Second, 500*time.Millisecond + benchQuiet},
	} {
		if got := benchWait(now.Add(c.last), now.Add(c.end)).Sub(now); got != c.want {
			t.Errorf("%s: waited until %s, want %s", c.name, got, c.want)
		}
	}
}

// A tunnel made on the port of one just closed used to stay down for a minute: BackPack's
// raw-socket listener finds the old connections on it and takes the port for occupied.
func TestAPortWithConnectionsJustClosedIsNotIdle(t *testing.T) {
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	served, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	// The side that closes first keeps the port in TIME_WAIT.
	_ = served.Close()
	_, _ = io.Copy(io.Discard, c)
	_ = c.Close()
	_ = l.Close()
	if PortIdle(port) {
		t.Error("a port with a connection closed a moment ago counts as free")
	}
	if free := benchFreePort(t); !PortIdle(free) {
		t.Errorf("port %d, which nothing has, does not count as free", free)
	}
}

// SIT was recommended as the fastest tunnel, and then no user got through it: it carries
// IPv6 alone, and a relay's users come over IPv4.
func TestATunnelForIPv6UsersAloneIsNotRecommended(t *testing.T) {
	row := func(key string, rate float64) BenchResult {
		c, ok := BenchCandidateByKey(key)
		if !ok {
			t.Fatalf("%s left the catalogue", key)
		}
		m := BenchMetrics{TCP: true, UDP: true, LatencyMs: 40, UDPLatencyMs: 40, DownMbps: rate, UpMbps: rate, UDPDownMbps: rate, UDPUpMbps: rate}
		return BenchResult{BenchCandidate: c, BenchMetrics: m, State: BenchOK, Stage: BenchStageFull}
	}
	results := []BenchResult{row("sit", 200), row("reverse:ws", 60)}
	picks := RankBench(results)
	if picks.Best != 1 || picks.TCP != 1 || picks.UDP != 1 {
		t.Fatalf("picked %+v of %+v", picks, results)
	}
}

// A path that slows a flow after 5 MB did so before a short download had settled: the flow
// was then held at that slower pace, lasted, and the path was called one that limits each flow.
func TestAFlowSlowedWhileItIsMeasuredIsSeen(t *testing.T) {
	meter := func(rates ...float64) *rateMeter {
		m := &rateMeter{}
		at := time.Unix(1, 0)
		for i, r := range rates {
			for j := range 5 {
				m.add(int(r*1e6/8/50), at.Add(time.Duration(i*5+j)*20*time.Millisecond+time.Millisecond))
			}
		}
		return m
	}
	many := func(r float64, n int) []float64 { return slices.Repeat([]float64{r}, n) }
	for name, tc := range map[string]struct {
		rates []float64
		want  bool
	}{
		"slowed after 5 MB":                 {append(many(96, 4), many(3, 11)...), true},
		"steady":                            {many(96, 15), false},
		"held to 12 Mbps after a burst":     {append(many(30, 1), many(12, 14)...), false},
		"a slow start":                      {append([]float64{5, 20, 60}, many(96, 12)...), false},
		"a little slower for the last part": {append(many(96, 8), many(60, 7)...), false},
	} {
		if early, late, got := meter(tc.rates...).fell(1500 * time.Millisecond); got != tc.want {
			t.Errorf("%s: early %v, late %v, slowed %v", name, early, late, got)
		}
	}
}
