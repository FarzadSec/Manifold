package service

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

func runBench(t *testing.T, origin *benchState, link *TunnelBenchLink, profile string, keys ...string) TunnelBenchReport {
	t.Helper()
	if _, err := origin.start(TunnelBenchStartRequest{Code: link.Code, Profile: profile, Keys: keys}); err != nil {
		t.Fatal(err)
	}
	return waitBench(t, origin)
}

func resultOf(t *testing.T, r TunnelBenchReport, key string) tunnel.BenchResult {
	t.Helper()
	i := slices.IndexFunc(r.Results, func(x tunnel.BenchResult) bool { return x.Key == key })
	if i < 0 {
		t.Fatalf("%s is not in the report", key)
	}
	return r.Results[i]
}

func (e *fakeBenchEngine) asked(kind string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, task := range e.tasks {
		if name, ok := strings.CutPrefix(task, kind+" "); ok {
			out = append(out, name)
		}
	}
	return out
}

// Finalists were each measured once, one after the other, so whoever met the path's bad
// minute lost. They now take turns, and never two at a time, while the next one connects.
func TestTunnelBenchMeasuresFinalistsInTurnWhileTheNextConnects(t *testing.T) {
	_, origin, engine, _, link := newBenchPair(t)
	runBench(t, origin, link, "standard", "gre", "reverse:tcpmux", "l3:xdi:client")
	asked := engine.asked(tunnel.BenchTaskMeasure)
	if len(asked) < 12 {
		t.Fatalf("measured %v, want a short look and three rounds of three", asked)
	}
	for round := range 3 {
		if got := strings.Join(asked[3+3*round:6+3*round], " "); got != "gre reverse:tcpmux l3:xdi:client" {
			t.Fatalf("round %d measured %q; all: %v", round+1, got, asked)
		}
	}
	if engine.together != 1 || engine.sideBySide < 2 {
		t.Fatalf("%d measured at once with %d up; want one measured and the next already up", engine.together, engine.sideBySide)
	}
}

// A moment's fault while a candidate was screened used to rule it out for good.
func TestTunnelBenchTriesAFailedCandidateAgain(t *testing.T) {
	_, origin, engine, _, link := newBenchPair(t)
	tries := 0
	engine.metrics = func(tt tunnel.Tunnel) tunnel.BenchMetrics {
		engine.mu.Lock()
		defer engine.mu.Unlock()
		if nameOf(tt) == "l3:xdi:client" {
			if tries++; tries == 1 {
				return tunnel.BenchMetrics{Error: "the tunnel carried no connection within 15s"}
			}
		}
		return pathMetrics(tt)
	}
	got := runBench(t, origin, link, "quick", "gre", "l3:xdi:client", "reverse:kcp")
	if got.Best == nil || got.Best.Key != "l3:xdi:client" {
		t.Fatalf("picked %+v, want the candidate that failed once", got.Best)
	}
	if r := resultOf(t, got, "reverse:kcp"); r.State != tunnel.BenchFailed || r.Reason != tunnel.BenchNoAnswer {
		t.Fatalf("a dead candidate reads as %+v", r)
	}
}

// A path narrower than the uplink let a link connect and swallowed every full packet, and
// the test then named the link broken.
func TestTunnelBenchFitsAnInterfaceToThePath(t *testing.T) {
	_, origin, engine, _, link := newBenchPair(t)
	engine.fits, engine.path.MTU = 1398, 1430
	engine.metrics = func(tt tunnel.Tunnel) tunnel.BenchMetrics {
		return carries(100, 100)
	}
	got := runBench(t, origin, link, "quick", "gre", "l3:xdi:client", "reverse:tcpmux")
	// GRE on a 1430-byte path starts at 1430 less 28; BackPack's interface is made again to fit.
	for key, want := range map[string]int{"gre": 1398, "l3:xdi:client": 1398, "reverse:tcpmux": 0} {
		if r := resultOf(t, got, key); r.MTU != want {
			t.Errorf("%s ended with MTU %d, want %d", key, r.MTU, want)
		}
	}
	if !slices.Contains(got.Findings, tunnel.BenchPathNarrow) {
		t.Errorf("findings %v name no narrow path", got.Findings)
	}
}

// The fastest tunnel is cut after some seconds: a short test called it the best.
func TestTunnelBenchDoesNotPickATunnelWhoseFlowsAreCut(t *testing.T) {
	_, origin, engine, _, link := newBenchPair(t)
	engine.metrics = func(tt tunnel.Tunnel) tunnel.BenchMetrics {
		if nameOf(tt) == "reverse:tcp" {
			return carries(190, 190)
		}
		return pathMetrics(tt)
	}
	engine.hold = func(tt tunnel.Tunnel) tunnel.BenchHold {
		if nameOf(tt) == "reverse:tcp" {
			return tunnel.BenchHold{State: tunnel.BenchHoldCut, Seconds: 6, StartMbps: 20, Error: "the stream stopped carrying data for 5s"}
		}
		return tunnel.BenchHold{State: tunnel.BenchHoldOK, Seconds: 20, StartMbps: 20, EndMbps: 20}
	}
	got := runBench(t, origin, link, "quick", "gre", "reverse:tcp", "l3:xdi:client")
	if got.Best == nil || got.Best.Key != "l3:xdi:client" {
		t.Fatalf("picked %+v", got.Best)
	}
	if r := resultOf(t, got, "reverse:tcp"); r.Hold.State != tunnel.BenchHoldCut || r.Score >= resultOf(t, got, "l3:xdi:client").Score {
		t.Fatalf("the cut tunnel reads as %+v", r)
	}
	// Every pick has been through the long flow.
	for _, p := range []*TunnelBenchPick{got.Best, got.BestTCP, got.BestUDP} {
		if r := resultOf(t, got, p.Key); r.Hold.State != tunnel.BenchHoldOK {
			t.Errorf("%s is recommended without a long flow through it: %+v", p.Key, r.Hold)
		}
	}
}

// Of three tunnels too close to tell apart the first of the catalogue is recommended, and it
// was not among the two that had been held.
func TestTunnelBenchHoldsTheOneItRecommendsOfATie(t *testing.T) {
	_, origin, engine, _, link := newBenchPair(t)
	engine.metrics = func(tt tunnel.Tunnel) tunnel.BenchMetrics {
		rate := map[string]float64{"gre": 100, "gretap": 101, "ipip": 102}[nameOf(tt)]
		return carries(rate, rate)
	}
	engine.hold = func(tunnel.Tunnel) tunnel.BenchHold {
		return tunnel.BenchHold{State: tunnel.BenchHoldOK, Seconds: 12, StartMbps: 20, EndMbps: 20}
	}
	got := runBench(t, origin, link, "quick", "gre", "gretap", "ipip")
	if got.Best == nil || got.Best.Key != "gre" {
		t.Fatalf("picked %+v", got.Best)
	}
	if r := resultOf(t, got, "gre"); !r.Lasted() {
		t.Errorf("the recommended tunnel was not held: %+v", r.Hold)
	}
}

// When a filter cuts the long flows of every finalist, the next in line is measured in full
// and held as well, instead of a cut tunnel being recommended.
func TestTunnelBenchGoesOnToTheNextInLineWhenTheLeadersAreCut(t *testing.T) {
	_, origin, engine, _, link := newBenchPair(t)
	engine.metrics = func(tt tunnel.Tunnel) tunnel.BenchMetrics {
		if rate := map[string]float64{"reverse:tcp": 100, "reverse:tcpmux": 90, "reverse:ws": 95}[nameOf(tt)]; rate > 0 {
			return carries(rate, rate)
		}
		return carries(60, 60)
	}
	engine.hold = func(tt tunnel.Tunnel) tunnel.BenchHold {
		if nameOf(tt) != "gre" {
			return tunnel.BenchHold{State: tunnel.BenchHoldCut, Seconds: 6, StartMbps: 20}
		}
		return tunnel.BenchHold{State: tunnel.BenchHoldOK, Seconds: 20, StartMbps: 20, EndMbps: 20}
	}
	got := runBench(t, origin, link, "quick", "reverse:tcp", "reverse:tcpmux", "reverse:ws", "gre")
	gre := resultOf(t, got, "gre")
	if got.Best == nil || got.Best.Key != "gre" || got.Results[0].Key != "gre" || gre.Stage != tunnel.BenchStageFull || gre.Hold.State != tunnel.BenchHoldOK {
		t.Fatalf("picked %+v; gre %+v", got.Best, gre)
	}
}

// On a path that cuts flows, tunnels nobody held stood first with the score of a path that
// lets them live. One of each look is now held before the rounds, and the rest share its fate.
func TestTunnelBenchFindsTheOneLookAFilterSpares(t *testing.T) {
	_, origin, engine, _, link := newBenchPair(t)
	engine.path.Hold = tunnel.BenchHold{State: tunnel.BenchHoldCut, Seconds: 4, StartMbps: 60}
	engine.metrics = func(tt tunnel.Tunnel) tunnel.BenchMetrics {
		if nameOf(tt) == "reverse:quic" {
			return carries(40, 40)
		}
		return carries(90, 90)
	}
	engine.hold = func(tt tunnel.Tunnel) tunnel.BenchHold {
		if nameOf(tt) == "reverse:quic" {
			return tunnel.BenchHold{State: tunnel.BenchHoldOK, Seconds: 12, StartMbps: 20, EndMbps: 20}
		}
		return tunnel.BenchHold{State: tunnel.BenchHoldCut, Seconds: 4, StartMbps: 20}
	}
	got := runBench(t, origin, link, "quick", "reverse:tcp", "reverse:tcpmux", "reverse:ws", "reverse:wss", "reverse:wssmux", "reverse:kcp", "reverse:quic", "l3:awg:client")
	quic := resultOf(t, got, "reverse:quic")
	if got.Best == nil || got.Best.Key != "reverse:quic" || quic.Stage != tunnel.BenchStageFull {
		t.Fatalf("picked %+v; quic %+v", got.Best, quic)
	}
	for _, r := range got.Results {
		if r.Key != "reverse:quic" && r.Score > quic.Score-20 {
			t.Errorf("%s, held %q, scores %v beside the one that lasts with %v", r.Key, r.Hold.State, r.Score, quic.Score)
		}
	}
	// A filter cannot tell these pairs apart, so holding one of each is enough.
	for _, twins := range [][2]string{{"reverse:tcp", "reverse:tcpmux"}, {"reverse:wss", "reverse:wssmux"}} {
		if a, b := resultOf(t, got, twins[0]).Hold.State, resultOf(t, got, twins[1]).Hold.State; (a == "") == (b == "") {
			t.Errorf("%s held %q and %s held %q, want one of the two", twins[0], a, twins[1], b)
		}
	}
}

// When nothing lasts as it is, the best are held once more with their flows encrypted.
func TestTunnelBenchHidesAFlowTheFilterCuts(t *testing.T) {
	_, origin, engine, _, link := newBenchPair(t)
	engine.path.Hold = tunnel.BenchHold{State: tunnel.BenchHoldCut, Seconds: 4, StartMbps: 60}
	engine.metrics = func(tunnel.Tunnel) tunnel.BenchMetrics { return carries(90, 90) }
	engine.hold = func(tt tunnel.Tunnel) tunnel.BenchHold {
		if tt.Settings.Encryption == "stealth" {
			return tunnel.BenchHold{State: tunnel.BenchHoldOK, Seconds: 12, StartMbps: 20, EndMbps: 20}
		}
		return tunnel.BenchHold{State: tunnel.BenchHoldCut, Seconds: 4, StartMbps: 20}
	}
	got := runBench(t, origin, link, "quick", "reverse:tcp", "reverse:tcpmux", "reverse:wss", "reverse:kcp")
	if got.Best == nil {
		t.Fatalf("no pick: %+v", got)
	}
	if r := resultOf(t, got, got.Best.Key); r.Encryption != "stealth" || !r.Tuned || !r.Lasted() || r.Stage != tunnel.BenchStageFull {
		t.Fatalf("picked %+v", r)
	}
}

// One round that carried nothing used to be the end of a finalist.
func TestTunnelBenchKeepsAFinalistThatFailsOneRound(t *testing.T) {
	_, origin, engine, _, link := newBenchPair(t)
	seen := 0
	engine.metrics = func(tt tunnel.Tunnel) tunnel.BenchMetrics {
		engine.mu.Lock()
		defer engine.mu.Unlock()
		if nameOf(tt) == "l3:xdi:client" {
			// Await and short look, then the first full round's await fails.
			if seen++; seen == 3 {
				return tunnel.BenchMetrics{Error: "the tunnel carried no connection within 15s"}
			}
		}
		return pathMetrics(tt)
	}
	got := runBench(t, origin, link, "standard", "gre", "l3:xdi:client")
	if r := resultOf(t, got, "l3:xdi:client"); r.State != tunnel.BenchOK || r.Rounds < 3 || r.FailedRounds != 1 {
		t.Fatalf("a finalist that failed once reads as %+v", r)
	}
}

// A BackPack link of the kernel's keeps running and retrying without the kernel's modules;
// it used to read as a path that drops everything.
func TestStoppedFaultTellsAMissingKernelModule(t *testing.T) {
	missing := stoppedFault(tunnel.RoleServer, tunnel.ErrBenchNoLink.Error()+": ip fou add: No such file or directory")
	if missing.state != tunnel.BenchSkipped || missing.reason != tunnel.BenchNoKernel || missing.where != tunnel.RoleServer {
		t.Errorf("a missing module reads as %+v", missing)
	}
	if broke := stoppedFault(tunnel.RoleClient, "backpack stopped: bad token"); broke.state != tunnel.BenchFailed || broke.reason != tunnel.BenchStopped {
		t.Errorf("a stopped end reads as %+v", broke)
	}
}

func TestTunnelBenchWarnsOfABusyServer(t *testing.T) {
	_, origin, engine, originEngine, link := newBenchPair(t)
	engine.load = tunnel.BenchHostLoad{RxMbps: 60, TxMbps: 25, CPU: 20}
	originEngine.load = tunnel.BenchHostLoad{RxMbps: 1, CPU: 96}
	got := runBench(t, origin, link, "quick", "gre")
	want := map[string]float64{"busyNet server": 85, "busyCpu client": 96}
	for _, n := range got.Notes {
		if v, ok := want[n.Code+" "+n.Side]; !ok || v != n.Value {
			t.Errorf("unexpected note %+v", n)
		}
		delete(want, n.Code+" "+n.Side)
	}
	if len(want) > 0 {
		t.Errorf("no note for %v in %+v", want, got.Notes)
	}
}

// fullPacketsLost is a path that carries small calls and swallows any that need a full packet.
type fullPacketsLost struct{ under http.RoundTripper }

func (p fullPacketsLost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.ContentLength > 1200 {
		return nil, errors.New("no answer")
	}
	return p.under.RoundTrip(r)
}

// On a narrow path the report never arrived, and the other server kept its firewall open and
// refused any new test until its watchdog ended the old one.
func TestTunnelBenchEndsOnBothServersWithoutItsReport(t *testing.T) {
	relay, origin, engine, _, link := newBenchPair(t)
	client := origin.client("")
	origin.client = func(string) *http.Client {
		return &http.Client{Transport: fullPacketsLost{client.Transport}}
	}
	if got := runBench(t, origin, link, "quick", "gre", "reverse:tcpmux"); got.State != BenchDone {
		t.Fatalf("the test ended %s: %s", got.State, got.Error)
	}
	for start := time.Now(); time.Since(start) < 2*time.Second; time.Sleep(10 * time.Millisecond) {
		relay.mu.Lock()
		ended := relay.host == nil
		relay.mu.Unlock()
		if ended {
			break
		}
	}
	relay.mu.Lock()
	host, last := relay.host, relay.last
	relay.mu.Unlock()
	engine.mu.Lock()
	closed := engine.closed
	engine.mu.Unlock()
	if host != nil || last == nil || last.State != BenchDone || closed == 0 {
		t.Fatalf("the other server: test still there %v, last %+v, firewall closed %d times", host != nil, last, closed)
	}
}

// An older peer used to fail in the middle, one candidate after another.
func TestTunnelBenchRefusesAnotherVersionAtTheStart(t *testing.T) {
	relay, origin, _, originEngine, link := newBenchPair(t)
	inv, err := tunnel.ParseBenchInvite(link.Code, relay.now())
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		version int
		want    string
	}{"older": {1, "update that one"}, "newer": {tunnel.BenchProto + 1, "update this one"}} {
		other := inv
		other.Version = tc.version
		code, _ := other.Code()
		if _, err := origin.start(TunnelBenchStartRequest{Code: code}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("a link of an %s panel: %v, want %q", name, err, tc.want)
		}
	}
	raw := []byte(`{"id":"` + inv.ID + `","version":"0.27.0","role":"client","addr4":"203.0.113.10","key":"` + strings.Repeat("ab", 32) + `"}`)
	if _, err := relay.peer(BenchPeerHello, raw); !errors.Is(err, tunnel.ErrBenchVersion) || !strings.Contains(err.Error(), "0.27.0") {
		t.Fatalf("an older panel's greeting: %v", err)
	}
	if errorCodeOf(errors.New("the other server: "+tunnel.ErrBenchVersion.Error()+": Manifold 0.28.0 here")) != benchErrVersion {
		t.Fatal("the refusal, come back over the network, is not told apart")
	}
	if len(originEngine.started) != 0 {
		t.Fatalf("%d ends were started", len(originEngine.started))
	}
}

// A path that cuts every flow has the test go on to the next in line, try encryption and
// measure again; none of it may pass the volume the admin was told before the start.
func TestTunnelBenchNeverMovesMoreThanItSaid(t *testing.T) {
	for _, profile := range []string{"quick", "standard"} {
		t.Run(profile, func(t *testing.T) {
			_, origin, engine, _, link := newBenchPair(t)
			engine.path.Loss, engine.path.DownMbps, engine.path.SumDownMbps = 3, 10, 40
			engine.metrics = func(tunnel.Tunnel) tunnel.BenchMetrics { return carries(50, 50) }
			engine.hold = func(tunnel.Tunnel) tunnel.BenchHold {
				return tunnel.BenchHold{State: tunnel.BenchHoldCut, Seconds: 6, StartMbps: 20}
			}
			got := runBench(t, origin, link, profile, "gre", "gretap", "reverse:tcp", "reverse:tcpmux", "reverse:ws", "reverse:wsmux", "reverse:kcp", "l3:xdi:server", "l3:sni:server")
			if got.State != BenchDone || got.Bytes > got.MaxBytes || got.Bytes < got.MaxBytes/3 {
				t.Errorf("%s: %s after %d of at most %d bytes", profile, got.State, got.Bytes, got.MaxBytes)
			}
		})
	}
}

// The page says a faulty path may take twice the time told; a test that keeps finding cut
// tunnels stops looking for another before that, however little data it has moved.
func TestTunnelBenchStopsLookingAtTwiceItsTime(t *testing.T) {
	prof, _ := profileNamed("quick")
	r := TunnelBenchReport{Results: make([]tunnel.BenchResult, 10), MaxBytes: prof.baseBytes(10)}
	d := &benchDriver{b: &benchState{}, run: &benchRun{report: r}, prof: prof, began: time.Now()}
	if !d.affords(prof.lateWork(1)) || !d.affords(prof.lateWork(lateFinalists)) {
		t.Error("a test that has just begun has no time for the next in line")
	}
	stated := time.Duration((prof.baseSeconds(10) + 10*prof.screenSeconds()) * float64(time.Second))
	d.began = time.Now().Add(-faultyTimes * stated)
	if d.affords(prof.holdWork(1)) {
		t.Errorf("another candidate begins after %s, twice what was told", faultyTimes*stated)
	}
}

func TestTunnelBenchSaysHowLongIsLeftAndHowMuchItMayMove(t *testing.T) {
	clock := benchClock{each: map[string]float64{"screen": 8, "full": 20}, left: map[string]int{"screen": 10, "full": 15}, seen: map[string]int{}}
	if units, secs := clock.remaining(); units != 25 || secs != 380 {
		t.Fatalf("planned %d units in %v s", units, secs)
	}
	now := clock.last
	// Candidates that take 2 seconds each bring the estimate down to their pace.
	for range 8 {
		now = now.Add(2e9)
		clock.finished("screen", now)
	}
	if units, secs := clock.remaining(); units != 17 || secs > 310 || secs < 303 {
		t.Fatalf("after eight quick ones %d units in %v s, want about 304", units, secs)
	}
	// The page adds one share per candidate to the base: together they are what the whole
	// catalogue is said to take, and a test of a few is never said to take more.
	n := len(tunnel.BenchCatalogue())
	for _, p := range benchProfiles {
		v := p.view(n)
		if v.BaseBytes+int64(n)*v.CandidateBytes != v.MaxBytes {
			t.Errorf("%s: %d + %d x %d is not %d", p.name, v.BaseBytes, n, v.CandidateBytes, v.MaxBytes)
		}
		if few := p.baseBytes(2) + 2*planBytes(p.screen); few >= v.MaxBytes/3*2 {
			t.Errorf("%s: two candidates may move %d of %d bytes", p.name, few, v.MaxBytes)
		}
	}
}

// BackPack's gue-ipip is an ipip link that names both addresses, and the kernel gives it what arrives for the
// tunnel customers are on, which names one: testing it cut that tunnel for as long as the test had it up.
func TestTunnelBenchLeavesALinkInUseAlone(t *testing.T) {
	for where, peer := range map[string]string{tunnel.RoleClient: "198.51.100.7", tunnel.RoleServer: "203.0.113.10"} {
		t.Run("in use on the "+where, func(t *testing.T) {
			_, origin, relayEngine, originEngine, link := newBenchPair(t)
			if _, err := (&TunnelService{}).Add(TunnelRequest{Name: "in use", Kind: tunnel.KindIPIP, Role: where, Enable: true, Settings: tunnel.TunnelSettings{
				RemoteAddr: peer, LocalIP: "10.90.0.1/30", PeerIP: "10.90.0.2",
			}}); err != nil {
				t.Fatal(err)
			}
			got := runBench(t, origin, link, "quick", "l3:gue-ipip:server", "reverse:tcpmux")
			r := resultOf(t, got, "l3:gue-ipip:server")
			var made []string
			for _, end := range append(relayEngine.started, originEngine.started...) {
				if end.Settings.Carrier == tunnel.CarrierGUEIPIP && end.Role == where {
					made = append(made, end.Role)
				}
			}
			if r.State != tunnel.BenchSkipped || r.Reason != tunnel.BenchLinkExists || r.Where != where || len(made) > 0 {
				t.Fatalf("gue-ipip is %s for %q on %q, made on %v", r.State, r.Reason, r.Where, made)
			}
			if r := resultOf(t, got, "reverse:tcpmux"); r.State != tunnel.BenchOK {
				t.Fatalf("the others are not tested: %+v", r)
			}
		})
	}
}
