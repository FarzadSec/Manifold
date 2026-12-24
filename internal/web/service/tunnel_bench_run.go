package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
)

// Start runs a test from the other server's link in the background; State follows it.
func (s TunnelBenchService) Start(req TunnelBenchStartRequest) (*TunnelBenchReport, error) {
	return s.state().start(req)
}

func selectCandidates(keys []string) ([]tunnel.BenchCandidate, error) {
	cat := tunnel.BenchCatalogue()
	if len(keys) == 0 {
		return cat, nil
	}
	for _, k := range keys {
		if _, ok := tunnel.BenchCandidateByKey(k); !ok {
			return nil, common.NewErrorf("%q is not a tunnel the test knows", k)
		}
	}
	return slices.DeleteFunc(cat, func(c tunnel.BenchCandidate) bool { return !slices.Contains(keys, c.Key) }), nil
}

func (b *benchState) start(req TunnelBenchStartRequest) (*TunnelBenchReport, error) {
	inv, err := tunnel.ParseBenchInvite(req.Code, b.now())
	if err != nil {
		return nil, common.NewError(err.Error())
	}
	name := req.Profile
	if name == "" {
		name = "standard"
	}
	prof, ok := profileNamed(name)
	if !ok {
		return nil, common.NewErrorf("%q is not a test profile", req.Profile)
	}
	cands, err := selectCandidates(req.Keys)
	if err != nil {
		return nil, err
	}
	if len(cands) == 0 {
		return nil, common.NewError("choose at least one tunnel to test")
	}
	if req.Addr4 != "" || req.Addr6 != "" {
		if err := parseSideAddrs(strings.TrimSpace(req.Addr4), strings.TrimSpace(req.Addr6)); err != nil {
			return nil, common.NewError(err.Error())
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.run != nil || b.host != nil {
		return nil, errBenchBusy
	}
	if err := b.engine.portsFree(inv.Port); err != nil {
		return nil, common.NewError(err.Error() + "; make a new link on the other server")
	}
	b.grant, b.partner = nil, nil
	ctx, cancel := context.WithCancel(context.Background())
	run := &benchRun{cancel: cancel, done: make(chan struct{}), report: TunnelBenchReport{
		Id: inv.ID, Proto: tunnel.BenchProto, State: BenchRunning, Stage: tunnel.BenchStagePath, Initiator: true,
		Role: tunnel.Opposite(inv.Role), Peer: firstNonEmpty(inv.Addr4, inv.Addr6), Profile: prof.name, Total: len(cands),
		MaxBytes: prof.baseBytes(len(cands)) + int64(len(cands))*planBytes(prof.screen), Port: inv.Port,
		Results: []tunnel.BenchResult{}, Tuning: []tunnel.BenchResult{}, Findings: []string{}, Notes: []TunnelBenchNote{},
		Warnings: []string{}, StartedAt: b.now().UnixMilli(),
	}}
	b.run = run
	d := &benchDriver{
		b: b, run: run, inv: inv, prof: prof, role: run.report.Role, kick: make(chan struct{}, 1),
		peer:  benchPeer{base: inv.URL, token: inv.Token, client: b.client(inv.Pin)},
		addr4: strings.TrimSpace(req.Addr4), addr6: strings.TrimSpace(req.Addr6), began: time.Now(),
	}
	go d.drive(ctx, cands)
	r := copyReport(run.report)
	return &r, nil
}

// benchDriver runs one test from the server that imported the link.
type benchDriver struct {
	b          *benchState
	run        *benchRun
	inv        tunnel.BenchInvite
	prof       benchProfile
	peer       benchPeer
	role       string
	addr4      string
	addr6      string
	self       tunnel.BenchSide
	other      tunnel.BenchSide
	key        []byte
	net4, net6 netip.Prefix
	selfBP     bool
	peerBP     bool
	kick       chan struct{}
	slots      slotPool
	clock      benchClock
	began      time.Time
	// greeted and fatal are read by the pusher as well.
	greeted atomic.Bool
	// unheard is set while reports do not get through to the other server.
	unheard atomic.Bool
	fatalMu sync.Mutex
	fatal   error

	// What the stages hand on: every candidate's row, its short look and its full rounds.
	results []tunnel.BenchResult
	short   map[string]tunnel.BenchMetrics
	rounds  map[int][]tunnel.BenchMetrics
	path    tunnel.BenchPath
	// missing says, by role and helper program, why it could not be had there.
	missing map[string]map[string]string
}

// slotPool hands out the test's slots, the longest unused first: a port just closed may
// still hold a filter's or a firewall's memory of the candidate before.
type slotPool struct {
	mu   sync.Mutex
	free []int
}

func (p *slotPool) take(ctx context.Context) (int, error) {
	for {
		p.mu.Lock()
		if len(p.free) > 0 {
			n := p.free[0]
			p.free = p.free[1:]
			p.mu.Unlock()
			return n, nil
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (p *slotPool) give(n int) {
	p.mu.Lock()
	p.free = append(p.free, n)
	p.mu.Unlock()
}

// benchClock says how long a test still takes: what each stage has left, at the pace that
// stage has gone so far, or as planned before it began.
type benchClock struct {
	each map[string]float64
	left map[string]int
	seen map[string]int
	last time.Time
}

func (c *benchClock) remaining() (units int, seconds float64) {
	for stage, n := range c.left {
		units, seconds = units+n, seconds+float64(n)*c.each[stage]
	}
	return units, seconds
}

func (c *benchClock) finished(stage string, now time.Time) {
	took := min(now.Sub(c.last).Seconds(), 4*c.each[stage]+20)
	c.last = now
	n := float64(min(c.seen[stage], 8) + 2)
	c.each[stage] += (took - c.each[stage]) / n
	c.seen[stage]++
	c.left[stage] = max(c.left[stage]-1, 0)
}

func (d *benchDriver) plan(stage string, units int, each float64) {
	d.update(func(r *TunnelBenchReport) {
		if d.clock.left == nil {
			d.clock = benchClock{each: map[string]float64{}, left: map[string]int{}, seen: map[string]int{}, last: time.Now()}
		}
		d.clock.left[stage] = units
		if d.clock.seen[stage] == 0 {
			d.clock.each[stage] = each
		}
		d.tellTimeLocked(r)
	})
}

func (d *benchDriver) unitDone(stage string) {
	d.update(func(r *TunnelBenchReport) {
		r.Done++
		d.clock.finished(stage, time.Now())
		d.tellTimeLocked(r)
	})
	d.push()
}

func (d *benchDriver) tellTimeLocked(r *TunnelBenchReport) {
	units, seconds := d.clock.remaining()
	r.Total, r.LeftSeconds = r.Done+units, int(seconds)
}

func (d *benchDriver) tuneSeconds() float64 {
	return float64(d.prof.tries*tuneRuns) * planSeconds(d.prof.tune)
}

// benchWork is work the plan did not count: n more candidates looked at again.
type benchWork struct {
	bytes   int64
	seconds float64
}

// lateWork is measuring n candidates in full and holding them; holdWork is holding them alone.
func (p benchProfile) lateWork(n int) benchWork {
	return benchWork{int64(n) * p.lateBytes(), float64(n) * p.lateSeconds()}
}

func (p benchProfile) holdWork(n int) benchWork {
	return benchWork{int64(n) * p.hold.HoldCap, float64(n) * p.holdSeconds()}
}

// affords says whether such work still fits what the test said it may move, and ends within
// faultyTimes the time it said it takes.
func (d *benchDriver) affords(w benchWork) bool {
	r := d.snapshot()
	stated := d.prof.baseSeconds(len(r.Results)) + float64(len(r.Results))*d.prof.screenSeconds()
	return r.Bytes+w.bytes <= r.MaxBytes && time.Since(d.began).Seconds()+w.seconds <= faultyTimes*stated
}

func (d *benchDriver) enter(stage string) {
	d.update(func(r *TunnelBenchReport) {
		r.Stage, r.Round, r.Rounds = stage, 0, 0
		d.clock.last = time.Now()
	})
	d.push()
}

func (d *benchDriver) setFatal(err error) {
	d.fatalMu.Lock()
	defer d.fatalMu.Unlock()
	if d.fatal == nil {
		d.fatal = err
	}
}

func (d *benchDriver) fatalErr() error {
	d.fatalMu.Lock()
	defer d.fatalMu.Unlock()
	return d.fatal
}

func (d *benchDriver) drive(ctx context.Context, cands []tunnel.BenchCandidate) {
	defer close(d.run.done)
	pushCtx, stopPush := context.WithCancel(ctx)
	pushed := make(chan struct{})
	go func() {
		defer close(pushed)
		d.pusher(pushCtx)
	}()
	err := d.execute(ctx, cands)
	stopPush()
	<-pushed
	state, msg, code := BenchDone, "", ""
	switch {
	case ctx.Err() != nil:
		state, msg, code = BenchCancelled, "cancelled on the server that ran the test", benchErrCancelled
	case err != nil:
		state, msg, code = BenchFailed, err.Error(), errorCodeOf(err)
	}
	d.finish(state, msg, code)
}

var (
	errBenchNothing = errors.New("no tunnel carried anything between the two servers; see each tunnel's reason")
	errBenchAddress = errors.New("this server's public address could not be found; enter it")
)

func errorCodeOf(err error) string {
	switch {
	case errors.Is(err, errBenchPeerGone):
		return benchErrGone
	case errors.Is(err, errBenchNothing):
		return benchErrNothing
	case errors.Is(err, errBenchAddress):
		return benchErrAddress
	case errors.Is(err, tunnel.ErrBenchVersion), strings.Contains(err.Error(), tunnel.ErrBenchVersion.Error()):
		return benchErrVersion
	}
	return benchErrOther
}

// update changes the report under the state's lock.
func (d *benchDriver) update(change func(r *TunnelBenchReport)) {
	d.b.mu.Lock()
	change(&d.run.report)
	d.b.mu.Unlock()
}

func (d *benchDriver) snapshot() TunnelBenchReport {
	d.b.mu.Lock()
	defer d.b.mu.Unlock()
	return copyReport(d.run.report)
}

// note keeps what the admin should know; the same thing about the same server is kept once,
// at its worst.
func (d *benchDriver) note(n TunnelBenchNote) {
	d.update(func(r *TunnelBenchReport) {
		i := slices.IndexFunc(r.Notes, func(o TunnelBenchNote) bool { return o.Code == n.Code && o.Side == n.Side })
		switch {
		case i < 0:
			r.Notes = append(r.Notes, n)
		case n.Value > r.Notes[i].Value:
			r.Notes[i] = n
		}
	})
}

// pusher keeps the other server's copy of the report current, and the test alive there
// while this server measures on its own.
func (d *benchDriver) pusher(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.kick:
		case <-ticker.C:
		}
		if !d.greeted.Load() {
			continue
		}
		r := d.snapshot()
		err := d.peer.call(ctx, BenchPeerReport, r, nil)
		d.unheard.Store(err != nil)
		if errors.Is(err, errBenchPeerGone) {
			d.setFatal(err)
		}
	}
}

func (d *benchDriver) push() {
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

func (d *benchDriver) setPhase(phase string) {
	d.update(func(r *TunnelBenchReport) { r.Phase = phase })
	d.push()
}

func (d *benchDriver) greet(ctx context.Context) error {
	self := d.b.self()
	if d.addr4 == "" && d.addr6 == "" {
		d.addr4, d.addr6 = d.b.addrs()
	}
	if d.addr4 == "" && d.addr6 == "" {
		return errBenchAddress
	}
	d.self = tunnel.BenchSide{Role: d.role, Addr4: d.addr4, Addr6: d.addr6}
	d.key = make([]byte, 32)
	_, _ = rand.Read(d.key)
	used := make([]string, 0, len(self.Used))
	for _, p := range self.Used {
		used = append(used, p.String())
	}
	var hello benchHelloReply
	err := d.peer.call(ctx, BenchPeerHello, benchHello{
		ID: d.inv.ID, Proto: tunnel.BenchProto, Kinds: catalogueID(), Version: self.Version, Role: d.role,
		Addr4: d.addr4, Addr6: d.addr6, Key: hex.EncodeToString(d.key), Used: used,
	}, &hello)
	if err != nil {
		return fmt.Errorf("the other server: %w", err)
	}
	d.greeted.Store(true)
	d.net4, _ = netip.ParsePrefix(hello.Net4)
	d.net6, _ = netip.ParsePrefix(hello.Net6)
	if !fromPool(d.net4, benchPool4, 24) || !fromPool(d.net6, benchPool6, 64) {
		return errors.New("the other server sent no tunnel addresses for the test")
	}
	d.other = tunnel.BenchSide{Role: d.inv.Role, Addr4: firstNonEmpty(hello.Addr4, d.inv.Addr4), Addr6: firstNonEmpty(hello.Addr6, d.inv.Addr6)}
	if err := parseSideAddrs(d.other.Addr4, d.other.Addr6); err != nil {
		return err
	}
	d.selfBP, d.peerBP = d.b.engine.hasBackPack(), hello.BackPack
	d.update(func(r *TunnelBenchReport) {
		r.PeerVersion, r.Peer = hello.Version, firstNonEmpty(d.other.Addr4, d.other.Addr6)
		r.Addr4, r.Addr6, r.PeerAddr4, r.PeerAddr6 = d.self.Addr4, d.self.Addr6, d.other.Addr4, d.other.Addr6
		r.Notes = append(r.Notes, hello.Notes...)
	})
	return nil
}

func (d *benchDriver) execute(ctx context.Context, cands []tunnel.BenchCandidate) error {
	if err := d.greet(ctx); err != nil {
		return err
	}
	if err := d.b.engine.openFirewall(sideAddrs(d.other), d.inv.Port); err != nil {
		d.note(TunnelBenchNote{Code: benchNoteFirewall, Side: d.role, Text: err.Error()})
	}
	defer d.b.engine.closeFirewall()
	if d.role == tunnel.RoleClient {
		srv, err := d.b.engine.listen(d.inv.Port, d.key, benchAllows(d.net4, d.net6, d.other))
		if err != nil {
			return err
		}
		defer srv.Close()
	}
	for n := range tunnel.BenchSlots {
		d.slots.free = append(d.slots.free, n)
	}
	d.results = make([]tunnel.BenchResult, len(cands))
	for i := range d.results {
		d.results[i] = tunnel.BenchResult{BenchCandidate: cands[i], State: tunnel.BenchPending, Stage: tunnel.BenchStageScreen}
	}
	d.short, d.rounds = map[string]tunnel.BenchMetrics{}, map[int][]tunnel.BenchMetrics{}
	n := len(cands)
	finals := min(d.prof.finalists+extraFinalists, n)
	d.plan(tunnel.BenchStagePath, 1, 6+4*d.prof.path.Phase.Seconds()+d.prof.path.Hold.Seconds())
	d.plan(tunnel.BenchStageScreen, n, planSeconds(d.prof.screen)+1)
	d.plan(tunnel.BenchStageTune, min(d.prof.tuned, n), d.tuneSeconds())
	d.plan(tunnel.BenchStageFull, finals*d.prof.rounds, planSeconds(d.prof.full))
	d.plan(tunnel.BenchStageHold, min(d.prof.held, n), d.prof.hold.Hold.Seconds()+6)
	d.push()

	d.readyHelpers(ctx)
	for _, stage := range []func(context.Context) error{d.lookAtPath, d.screen, d.holdLooks, d.tune, d.measureFinalists, d.holdBest} {
		if err := stage(ctx); err != nil {
			return err
		}
		if err := d.stop(ctx); err != nil {
			return err
		}
	}
	return d.conclude()
}

// stop reports why the test must end now: it was cancelled, or the other server left it.
func (d *benchDriver) stop(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return d.fatalErr()
}

// record shows the results so far, scored against each other on one scale.
func (d *benchDriver) record() {
	tunnel.CalibrateBench(d.results, d.short)
	tunnel.AssumeBenchHolds(d.results, d.path.Hold)
	tunnel.RankBench(d.results)
	d.update(func(r *TunnelBenchReport) {
		r.Results = slices.Clone(d.results)
		r.Findings = tunnel.DiagnoseBench(d.path, d.results)
	})
	d.push()
}

func (d *benchDriver) conclude() error {
	tunnel.CalibrateBench(d.results, d.short)
	tunnel.AssumeBenchHolds(d.results, d.path.Hold)
	tunnel.RankBench(d.results)
	picks := tunnel.SettleBench(d.results)
	relay := d.other
	if d.role == tunnel.RoleServer {
		relay = d.self
	}
	pick := func(i int, score func(tunnel.BenchResult) float64) *TunnelBenchPick {
		if i < 0 {
			return nil
		}
		return pickFor(d.results[i], score(d.results[i]), relay)
	}
	d.update(func(r *TunnelBenchReport) {
		r.Best = pick(picks.Best, func(r tunnel.BenchResult) float64 { return r.Score })
		r.BestTCP = pick(picks.TCP, func(r tunnel.BenchResult) float64 { return r.TCPScore })
		r.BestUDP = pick(picks.UDP, func(r tunnel.BenchResult) float64 { return r.UDPScore })
		r.Findings = tunnel.DiagnoseBench(d.path, d.results)
		if picks.Best >= 0 {
			// The pick of a tie is listed first among its equals.
			best := d.results[picks.Best]
			d.results = append([]tunnel.BenchResult{best}, slices.Delete(slices.Clone(d.results), picks.Best, picks.Best+1)...)
		}
		tunnel.SortBench(d.results)
		r.Results = slices.Clone(d.results)
		r.Total, r.LeftSeconds = r.Done, 0
	})
	if picks.Best < 0 {
		return errBenchNothing
	}
	return nil
}

// tellEnd has the other server end the test. A path that swallows full packets lets no report
// through, so without an answer it is told once more in a call that fits one.
func (d *benchDriver) tellEnd(req benchCloseRequest) bool {
	call := func(patience time.Duration) error {
		ctx, cancel := context.WithTimeout(context.Background(), patience)
		defer cancel()
		return d.peer.call(ctx, BenchPeerClose, req, nil)
	}
	patience := 10 * time.Second
	if d.unheard.Load() {
		patience = 2 * time.Second
	}
	if call(patience) == nil {
		return true
	}
	req.Report = nil
	err := call(10 * time.Second)
	return err == nil || errors.Is(err, errBenchPeerGone)
}

// finish keeps the report here and hands it to the other server, which then takes its end down.
func (d *benchDriver) finish(state, msg, code string) {
	d.b.mu.Lock()
	r := &d.run.report
	r.State, r.Error, r.ErrorCode, r.Current, r.Phase, r.LeftSeconds = state, msg, code, "", "", 0
	r.FinishedAt = d.b.now().UnixMilli()
	final := copyReport(*r)
	d.b.run, d.b.last = nil, &final
	d.b.mu.Unlock()
	saveBenchReport(final)
	if !d.greeted.Load() || errors.Is(d.fatalErr(), errBenchPeerGone) {
		return
	}
	if d.tellEnd(benchCloseRequest{State: state, Error: msg, Report: &final}) && state == BenchDone && d.inv.Allow {
		d.b.mu.Lock()
		d.b.partner = &benchPartner{id: d.inv.ID, peer: d.peer, self: d.self, other: d.other, until: d.b.now().Add(benchGrantFor)}
		d.b.mu.Unlock()
	}
}
