package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// benchUp is a candidate whose two ends run and which carried something.
type benchUp struct {
	cand  tunnel.BenchCandidate
	slot  int
	mine  tunnel.Tunnel
	end   benchEnd
	ready tunnel.BenchMetrics
}

// benchFault is why a candidate could not be brought up.
type benchFault struct {
	state, reason, where, msg string
}

// endFault says whether an end that would not start means the candidate cannot run between
// these servers at all (skipped) or that it broke (failed); where is the end's role.
func endFault(err error, where, kind string) *benchFault {
	text := err.Error()
	switch {
	case strings.Contains(text, "Unknown device type"):
		return &benchFault{tunnel.BenchSkipped, tunnel.BenchNoKernel, where, "the kernel has no " + kind + " support"}
	case strings.Contains(text, "File exists") || strings.Contains(text, errBenchLinkInUse.Error()):
		return &benchFault{tunnel.BenchSkipped, tunnel.BenchLinkExists, where, "a " + kind + " link to the other server exists already"}
	case errors.Is(err, tunnel.ErrNoBackPack) || strings.Contains(text, tunnel.ErrNoBackPack.Error()):
		return &benchFault{tunnel.BenchSkipped, tunnel.BenchNoBackPack, where, "BackPack is missing"}
	}
	return &benchFault{tunnel.BenchFailed, tunnel.BenchRefused, where, text}
}

var errBenchLinkInUse = errors.New("a tunnel in use here has this link to the other server")

// linkInUse refuses a test's end that would get the packets of a tunnel of this server's own.
func linkInUse(end tunnel.Tunnel) error {
	var rows []model.TunnelEnd
	if err := database.GetDB().Where("enable = ?", true).Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		if t, err := tunnelFromRow(&rows[i]); err == nil {
			if _, same := tunnel.SameLink(end, t); same {
				return errBenchLinkInUse
			}
		}
	}
	return nil
}

func usesBackPack(c tunnel.BenchCandidate) bool { return !tunnel.IsKernel(c.Kind) }

// bringUp starts both ends of a candidate and waits until something crosses it. An interface
// larger than what really crosses is made again at the size that does.
func (d *benchDriver) bringUp(ctx context.Context, c tunnel.BenchCandidate, setup time.Duration) (*benchUp, *benchFault) {
	switch {
	case usesBackPack(c) && !d.selfBP:
		return nil, &benchFault{tunnel.BenchSkipped, tunnel.BenchNoBackPack, d.role, "BackPack is missing on this server"}
	case usesBackPack(c) && !d.peerBP:
		return nil, &benchFault{tunnel.BenchSkipped, tunnel.BenchNoBackPack, d.other.Role, "BackPack is missing on the other server"}
	}
	for _, role := range []string{d.role, d.other.Role} {
		for _, tool := range c.Helpers(role) {
			if why := d.missing[role][tool]; why != "" {
				return nil, &benchFault{tunnel.BenchSkipped, tunnel.BenchNoHelper, role, why}
			}
		}
	}
	for again := false; ; again = true {
		up, out, fault := d.startEnds(ctx, c, setup)
		if fault != nil {
			return nil, fault
		}
		fits := out.Metrics.PacketMTU
		if again || fits == 0 || out.DevMTU == 0 || fits >= out.DevMTU || !c.HasInterface() {
			return up, nil
		}
		d.takeDown(up)
		c.MTU = fits
	}
}

func (d *benchDriver) startEnds(ctx context.Context, c tunnel.BenchCandidate, setup time.Duration) (*benchUp, tunnel.BenchOutcome, *benchFault) {
	var none tunnel.BenchOutcome
	n, err := d.slots.take(ctx)
	if err != nil {
		return nil, none, &benchFault{tunnel.BenchFailed, "", "", err.Error()}
	}
	refuse := func(f *benchFault) (*benchUp, tunnel.BenchOutcome, *benchFault) {
		d.slots.give(n)
		return nil, none, f
	}
	slot, err := tunnel.BenchSlotAt(n, d.inv.Port, d.net4, d.net6)
	if err != nil {
		return refuse(&benchFault{tunnel.BenchFailed, tunnel.BenchRefused, d.role, err.Error()})
	}
	pairID, token := tunnel.NewPairID(), tunnel.NewToken()
	mine, _, err := tunnel.BuildBenchPair(c, slot, d.self, d.other, pairID, token)
	if errors.Is(err, tunnel.ErrBenchNoIPv6) {
		return refuse(&benchFault{tunnel.BenchSkipped, tunnel.BenchNoIPv6, "", "both servers need a public IPv6 address for this kind"})
	}
	if err != nil {
		return refuse(&benchFault{tunnel.BenchFailed, tunnel.BenchRefused, d.role, err.Error()})
	}
	if err := linkInUse(mine); err != nil {
		return refuse(endFault(err, d.role, c.Kind))
	}
	req := benchEndRequest{Op: "start", Slot: n, Key: c.Key, Tuning: c.BenchTuning, PairID: pairID, Token: token}
	if err := d.peer.call(ctx, BenchPeerEnd, req, nil); err != nil {
		if errors.Is(err, errBenchPeerGone) {
			d.setFatal(err)
		}
		// The call may have been lost on its way back, after the end there started.
		_ = d.stopPeerEnd(n)
		return refuse(endFault(err, d.other.Role, c.Kind))
	}
	up := &benchUp{cand: c, slot: n, mine: mine}
	if up.end, err = d.b.engine.startEnd(mine); err != nil {
		_ = d.stopPeerEnd(n)
		return refuse(endFault(err, d.role, c.Kind))
	}
	out, err := d.task(ctx, up, tunnel.BenchTask{Kind: tunnel.BenchTaskAwait, Plan: tunnel.BenchPlan{Setup: setup}}, nil)
	up.ready = out.Metrics
	if err == nil && up.ready.Error == "" {
		return up, out, nil
	}
	fault := &benchFault{state: tunnel.BenchFailed, reason: tunnel.BenchNoAnswer, msg: up.ready.Error}
	if err != nil {
		fault.reason, fault.where, fault.msg = tunnel.BenchRefused, d.other.Role, err.Error()
	}
	own := up.end.Err()
	if there := d.takeDown(up); there != "" {
		fault = stoppedFault(d.other.Role, there)
	}
	if own != nil {
		fault = stoppedFault(d.role, own.Error())
	}
	return nil, out, fault
}

// stoppedFault is an end that failed by itself: for want of a kernel module it cannot run
// there at all, otherwise it broke.
func stoppedFault(where, msg string) *benchFault {
	if strings.Contains(msg, tunnel.ErrBenchNoLink.Error()) {
		return &benchFault{tunnel.BenchSkipped, tunnel.BenchNoKernel, where, msg}
	}
	return &benchFault{tunnel.BenchFailed, tunnel.BenchStopped, where, msg}
}

// stopPeerEnd takes down the other server's end, even once the test is being cancelled, and
// says why that end had stopped by itself, if it had.
func (d *benchDriver) stopPeerEnd(slot int) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var reply benchEndReply
	_ = d.peer.call(ctx, BenchPeerEnd, benchEndRequest{Op: "stop", Slot: slot}, &reply)
	return reply.Stopped
}

func (d *benchDriver) takeDown(up *benchUp) string {
	var both sync.WaitGroup
	both.Go(up.end.Stop)
	there := d.stopPeerEnd(up.slot)
	both.Wait()
	d.slots.give(up.slot)
	return there
}

// task has the relay do one piece of work through a tunnel that is up, or, without one, on
// the bare path: here when this server is the relay, else on the other one.
func (d *benchDriver) task(ctx context.Context, up *benchUp, t tunnel.BenchTask, phase func(string)) (tunnel.BenchOutcome, error) {
	slot, mine := -1, tunnel.Tunnel{}
	if up != nil {
		slot, mine = up.slot, up.mine
	}
	if phase == nil {
		phase = func(string) {}
	}
	if d.role == tunnel.RoleServer {
		fillPlan(&t, mine, d.other, d.inv.Port, d.key)
		return d.b.engine.run(ctx, t, phase), nil
	}
	return d.remoteTask(ctx, slot, t, phase)
}

// remoteTask has the other server do a task and follows it.
func (d *benchDriver) remoteTask(ctx context.Context, slot int, t tunnel.BenchTask, phase func(string)) (tunnel.BenchOutcome, error) {
	var none tunnel.BenchOutcome
	if t.Plan.Setup == 0 {
		t.Plan.Setup = 5 * time.Second
	}
	gone := func(err error) bool {
		if errors.Is(err, errBenchPeerGone) {
			d.setFatal(err)
			return true
		}
		return false
	}
	if err := d.peer.call(ctx, BenchPeerTask, benchTaskRequest{Op: "start", Slot: slot, Task: t}, nil); err != nil {
		gone(err)
		return none, err
	}
	deadline := time.Now().Add(2*t.Plan.Setup + 10*t.Plan.Phase + 2*t.Plan.Hold + 90*time.Second)
	poll := benchTaskRequest{Op: "poll", Slot: slot, Task: tunnel.BenchTask{Kind: t.Kind}}
	failures, last := 0, ""
	for {
		select {
		case <-ctx.Done():
			return none, ctx.Err()
		case <-time.After(d.b.pollEvery):
		}
		var r benchTaskReply
		if err := d.peer.call(ctx, BenchPeerTask, poll, &r); err != nil {
			if failures++; gone(err) || failures >= 10 {
				return none, err
			}
			continue
		}
		failures = 0
		if r.Phase != "" && r.Phase != last {
			last = r.Phase
			phase(r.Phase)
		}
		if r.Done {
			return r.Outcome, nil
		}
		if time.Now().After(deadline) {
			return none, errors.New("the measurement took too long")
		}
	}
}

// line brings candidates up side by side, width at a time, and hands them to use one by one:
// what waits only connects. Unless ordered, as they get ready, so a dead one holds nobody up.
func (d *benchDriver) line(ctx context.Context, cands []tunnel.BenchCandidate, width int, ordered bool, setup time.Duration, use func(i int, up *benchUp, fault *benchFault)) error {
	type arrival struct {
		up    *benchUp
		fault *benchFault
	}
	ctx, cancel := context.WithCancel(ctx)
	var ends sync.WaitGroup
	defer ends.Wait()
	defer cancel()
	arrived := make([]chan arrival, len(cands))
	gone := make([]chan struct{}, len(cands))
	for i := range cands {
		arrived[i], gone[i] = make(chan arrival, 1), make(chan struct{})
	}
	ready := make(chan int, len(cands))
	places := make(chan struct{}, width)
	ends.Go(func() {
		last := map[string]int{}
		for i, c := range cands {
			select {
			case places <- struct{}{}:
			case <-ctx.Done():
				arrived[i] <- arrival{fault: &benchFault{state: tunnel.BenchFailed, msg: ctx.Err().Error()}}
				ready <- i
				continue
			}
			before, shared := last[c.Solo()], c.Solo() != ""
			_, waits := last[c.Solo()]
			if shared {
				last[c.Solo()] = i
			}
			ends.Go(func() {
				if shared && waits {
					select {
					case <-gone[before]:
					case <-ctx.Done():
					}
				}
				up, fault := d.bringUp(ctx, c, setup)
				arrived[i] <- arrival{up, fault}
				ready <- i
			})
		}
	})
	var failed error
	for n := range cands {
		i := n
		if !ordered {
			i = <-ready
		}
		a := <-arrived[i]
		if failed == nil {
			if failed = d.stop(ctx); failed == nil {
				use(i, a.up, a.fault)
				failed = d.stop(ctx)
			}
			if failed != nil {
				cancel()
			}
		}
		if a.up == nil {
			close(gone[i])
			releasePlace(places)
			continue
		}
		ends.Go(func() {
			d.takeDown(a.up)
			close(gone[i])
			releasePlace(places)
		})
	}
	return failed
}

func releasePlace(places chan struct{}) {
	select {
	case <-places:
	default:
	}
}

// measure runs one measurement through a tunnel that is up and counts what it moved.
func (d *benchDriver) measure(ctx context.Context, up *benchUp, plan tunnel.BenchPlan) tunnel.BenchMetrics {
	d.update(func(r *TunnelBenchReport) { r.Current = up.cand.Key })
	plan.Carries, plan.UDPStart = carriesOnly(up.ready), d.path.UDPStart()
	out, err := d.task(ctx, up, tunnel.BenchTask{Kind: tunnel.BenchTaskMeasure, Plan: plan}, d.setPhase)
	m := out.Metrics
	if err != nil {
		m = tunnel.BenchMetrics{Error: err.Error()}
	}
	m.SetupMs, m.PacketMTU = up.ready.SetupMs, up.ready.PacketMTU
	if own := up.end.Err(); own != nil && m.Error != "" {
		m.Error += "; on this server " + own.Error()
	}
	d.update(func(r *TunnelBenchReport) { r.Bytes += m.Bytes })
	return m
}

func carriesOnly(m tunnel.BenchMetrics) string {
	switch {
	case m.TCP && !m.UDP:
		return tunnel.ProtoTCP
	case m.UDP && !m.TCP:
		return tunnel.ProtoUDP
	}
	return ""
}

// helperWait is how long the test waits for helper programs to download before it begins.
const helperWait = 90 * time.Second

// readyHelpers has both servers fetch what the chosen candidates need beside BackPack, so
// that nothing downloads while the path is measured; a candidate without is skipped.
func (d *benchDriver) readyHelpers(ctx context.Context) {
	need := func(role string) []string {
		var tools []string
		for _, r := range d.results {
			for _, tool := range r.Helpers(role) {
				if !slices.Contains(tools, tool) {
					tools = append(tools, tool)
				}
			}
		}
		return tools
	}
	d.missing = map[string]map[string]string{}
	task := func(role string) tunnel.BenchTask {
		return tunnel.BenchTask{Kind: tunnel.BenchTaskHelpers, Tools: need(role), Plan: tunnel.BenchPlan{Setup: time.Second, Hold: helperWait}}
	}
	var there tunnel.BenchOutcome
	var err error
	var wg sync.WaitGroup
	if t := task(d.other.Role); len(t.Tools) > 0 {
		wg.Go(func() { there, err = d.remoteTask(ctx, -1, t, d.setPhase) })
	}
	if t := task(d.role); len(t.Tools) > 0 {
		d.missing[d.role] = d.b.engine.run(ctx, t, d.setPhase).Missing
	}
	wg.Wait()
	d.missing[d.other.Role] = there.Missing
	if err != nil {
		d.missing[d.other.Role] = map[string]string{}
		for _, tool := range need(d.other.Role) {
			d.missing[d.other.Role][tool] = err.Error()
		}
	}
}

// lookAtPath asks what the path does without a tunnel, and whether either server is busy
// with something else that the test would mistake for the path.
func (d *benchDriver) lookAtPath(ctx context.Context) error {
	d.enter(tunnel.BenchStagePath)
	idle := d.loads(ctx)
	out, err := d.task(ctx, nil, tunnel.BenchTask{Kind: tunnel.BenchTaskPath, Plan: d.prof.path}, d.setPhase)
	if err != nil {
		if stop := d.stop(ctx); stop != nil {
			return stop
		}
		out.Path.Error = err.Error()
	}
	d.path = out.Path
	d.noteLoads(idle)
	if !d.path.TCP && !d.path.UDP {
		d.note(TunnelBenchNote{Code: benchNoteNoPath, Side: tunnel.RoleClient})
	}
	if d.path.MTU > 0 && d.path.MTU < 1500 {
		d.note(TunnelBenchNote{Code: benchNoteNarrow, Value: float64(d.path.MTU)})
	}
	for i := range d.results {
		c := &d.results[i].BenchCandidate
		c.MTU = c.StartMTU(d.path.MTU)
	}
	d.update(func(r *TunnelBenchReport) {
		path := d.path
		r.Path, r.Bytes = &path, r.Bytes+path.Bytes
	})
	d.unitDone(tunnel.BenchStagePath)
	d.record()
	return nil
}

// loads samples both servers at once while the test itself is quiet.
func (d *benchDriver) loads(ctx context.Context) map[string]tunnel.BenchHostLoad {
	t := tunnel.BenchTask{Kind: tunnel.BenchTaskLoad, Plan: tunnel.BenchPlan{Setup: time.Second, Phase: 1500 * time.Millisecond}}
	out := map[string]tunnel.BenchHostLoad{}
	var there tunnel.BenchOutcome
	var err error
	var wg sync.WaitGroup
	wg.Go(func() { there, err = d.remoteTask(ctx, -1, t, func(string) {}) })
	mine := t
	fillPlan(&mine, tunnel.Tunnel{}, d.other, d.inv.Port, d.key)
	out[d.role] = d.b.engine.run(ctx, mine, func(string) {}).Load
	wg.Wait()
	if err == nil {
		out[d.other.Role] = there.Load
	}
	return out
}

// noteLoads warns of traffic that is a real share of what the path carries, or of a
// processor that has little left for the test.
func (d *benchDriver) noteLoads(loads map[string]tunnel.BenchHostLoad) {
	enough := max(10, 0.15*max(d.path.DownMbps, d.path.UpMbps, d.path.SumDownMbps))
	for side, l := range loads {
		if busy := l.RxMbps + l.TxMbps; busy >= enough {
			d.note(TunnelBenchNote{Code: benchNoteBusyNet, Side: side, Value: busy})
		}
		if l.CPU >= 70 {
			d.note(TunnelBenchNote{Code: benchNoteBusyCPU, Side: side, Value: l.CPU})
		}
	}
}

const (
	screenWidth = 4
	retryWidth  = 6
	// Two beside each other in the measured rounds: the one measured and the next connecting.
	roundWidth = 2
)

// screen takes a short look at every candidate; what failed is tried once more at the end,
// since a moment's fault on the path is no reason to rule a tunnel out.
func (d *benchDriver) screen(ctx context.Context) error {
	d.enter(tunnel.BenchStageScreen)
	look := func(order []int, width int, setup time.Duration) error {
		cands := make([]tunnel.BenchCandidate, len(order))
		for j, i := range order {
			cands[j] = d.results[i].BenchCandidate
		}
		return d.line(ctx, cands, width, false, setup, func(j int, up *benchUp, fault *benchFault) {
			r := &d.results[order[j]]
			retried := r.State == tunnel.BenchFailed
			if fault != nil {
				r.State, r.Reason, r.Where, r.Error = fault.state, fault.reason, fault.where, fault.msg
			} else {
				m := d.measure(ctx, up, d.prof.screen)
				r.BenchCandidate, r.BenchMetrics = up.cand, m
				r.State, r.Reason, r.Where = tunnel.BenchOK, "", ""
				if m.Error != "" {
					r.State, r.Reason = tunnel.BenchFailed, tunnel.BenchStalled
				} else {
					d.short[r.Key] = m
				}
			}
			d.record()
			if !retried {
				d.unitDone(tunnel.BenchStageScreen)
			}
		})
	}
	all := make([]int, len(d.results))
	for i := range all {
		all[i] = i
	}
	if err := look(all, screenWidth, d.prof.screen.Setup); err != nil {
		return err
	}
	var again []int
	for i, r := range d.results {
		hopeless := r.BenchOuter() == tunnel.ProtoUDP && d.path.TCP && !d.path.UDP
		if r.State == tunnel.BenchFailed && !hopeless {
			again = append(again, i)
		}
	}
	return look(again, retryWidth, min(d.prof.screen.Setup, 10*time.Second))
}

// leaders are the n best rows by one score among those that worked.
func leaders(results []tunnel.BenchResult, n int, score func(tunnel.BenchResult) float64) []int {
	var order []int
	for i, r := range results {
		if r.State == tunnel.BenchOK && score(r) > 0 {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int {
		switch sa, sb := score(results[a]), score(results[b]); {
		case sa > sb:
			return -1
		case sa < sb:
			return 1
		}
		return 0
	})
	return order[:min(n, len(order))]
}

func overallScore(r tunnel.BenchResult) float64 { return r.Score }
func tcpScore(r tunnel.BenchResult) float64     { return r.TCPScore }
func udpScore(r tunnel.BenchResult) float64     { return r.UDPScore }

func appendNew(list []int, more ...int) []int {
	for _, i := range more {
		if !slices.Contains(list, i) {
			list = append(list, i)
		}
	}
	return list
}

func (d *benchDriver) evidence() tunnel.BenchEvidence {
	return tunnel.BenchEvidence{Findings: tunnel.DiagnoseBench(d.path, d.results), LossPct: d.path.Loss, LatencyMs: d.path.LatencyMs}
}

// shortSteps are the settings a short measurement can judge; what outlives a filter shows
// only in a long flow, and hideCut looks at that.
func (d *benchDriver) shortSteps(e tunnel.BenchEvidence, i int) []tunnel.BenchVariant {
	r := d.results[i]
	return slices.DeleteFunc(r.TuningSteps(e, r.BenchMetrics), func(v tunnel.BenchVariant) bool { return v.Why == tunnel.BenchWhyCut })
}

// tune tries on the best candidates the settings the path calls for, one at a time against
// what they had, both measured in turn; a setting stays only when it wins beyond the noise.
func (d *benchDriver) tune(ctx context.Context) error {
	d.enter(tunnel.BenchStageTune)
	e := d.evidence()
	var order []int
	for _, i := range appendNew(leaders(d.results, d.prof.tuned+2, overallScore), append(leaders(d.results, 1, tcpScore), leaders(d.results, 1, udpScore)...)...) {
		if len(order) < d.prof.tuned && len(d.shortSteps(e, i)) > 0 {
			order = append(order, i)
		}
	}
	d.plan(tunnel.BenchStageTune, len(order), d.tuneSeconds())
	for _, i := range order {
		r := &d.results[i]
		tried := map[string]bool{}
		for range d.prof.tries {
			steps := d.shortSteps(e, i)
			at := slices.IndexFunc(steps, func(v tunnel.BenchVariant) bool { return !tried[v.Why] })
			if at < 0 {
				break
			}
			tried[steps[at].Why] = true
			if err := d.tryVariant(ctx, r, steps[at]); err != nil {
				return err
			}
		}
		d.unitDone(tunnel.BenchStageTune)
	}
	d.record()
	return nil
}

func (d *benchDriver) tryVariant(ctx context.Context, r *tunnel.BenchResult, v tunnel.BenchVariant) error {
	changed := r.BenchCandidate
	changed.BenchTuning = v.BenchTuning
	cands := []tunnel.BenchCandidate{r.BenchCandidate, changed, r.BenchCandidate, changed}
	runs := make([]tunnel.BenchMetrics, len(cands))
	err := d.line(ctx, cands, roundWidth, true, d.prof.tune.Setup, func(i int, up *benchUp, fault *benchFault) {
		if fault != nil {
			runs[i] = tunnel.BenchMetrics{Error: fault.msg}
			return
		}
		runs[i] = d.measure(ctx, up, d.prof.tune)
	})
	if err != nil {
		return err
	}
	base, other := []tunnel.BenchMetrics{runs[0], runs[2]}, []tunnel.BenchMetrics{runs[1], runs[3]}
	won, baseScore, otherScore := tunnel.BenchBeats(base, other)
	row := func(c tunnel.BenchCandidate, runs []tunnel.BenchMetrics, score float64, kept bool) tunnel.BenchResult {
		m, failed, spread := tunnel.MergeBenchRounds(runs)
		out := tunnel.BenchResult{
			BenchCandidate: c, BenchMetrics: m, State: tunnel.BenchOK, Stage: tunnel.BenchStageTune, Score: score,
			Rounds: len(runs), FailedRounds: failed, Spread: spread, Tuned: kept, Why: v.Why,
		}
		if failed == len(runs) {
			out.State = tunnel.BenchFailed
		}
		return out
	}
	d.update(func(rep *TunnelBenchReport) {
		rep.Tuning = append(rep.Tuning, row(r.BenchCandidate, base, baseScore, !won), row(changed, other, otherScore, won))
	})
	if won {
		r.BenchCandidate, r.Tuned = changed, true
	}
	d.push()
	return nil
}

// fold puts a finalist's rounds so far into its row.
func (d *benchDriver) fold(i int) {
	r, runs := &d.results[i], d.rounds[i]
	m, failed, spread := tunnel.MergeBenchRounds(runs)
	r.BenchMetrics, r.Stage, r.Rounds, r.FailedRounds, r.Spread = m, tunnel.BenchStageFull, len(runs), failed, spread
	r.State, r.Reason = tunnel.BenchOK, ""
	if failed == len(runs) {
		r.State, r.Reason = tunnel.BenchFailed, tunnel.BenchStalled
	}
}

// playRounds measures candidates in full in turn, A B C and again A B C, so that a path
// that changes by the minute changes for all of them; what falls far behind drops out.
func (d *benchDriver) playRounds(ctx context.Context, order []int, rounds int) error {
	d.plan(tunnel.BenchStageFull, len(order)*rounds, planSeconds(d.prof.full))
	for round := range rounds {
		d.noteLoads(d.loads(ctx))
		d.update(func(r *TunnelBenchReport) { r.Round, r.Rounds = round+1, rounds })
		cands := make([]tunnel.BenchCandidate, len(order))
		for j, i := range order {
			cands[j] = d.results[i].BenchCandidate
		}
		err := d.line(ctx, cands, roundWidth, true, d.prof.full.Setup, func(j int, up *benchUp, fault *benchFault) {
			i := order[j]
			if fault != nil {
				d.rounds[i] = append(d.rounds[i], tunnel.BenchMetrics{Error: fault.msg})
			} else {
				d.rounds[i] = append(d.rounds[i], d.measure(ctx, up, d.prof.full))
				if up.cand.MTU != 0 {
					d.results[i].MTU = up.cand.MTU
				}
			}
			d.fold(i)
			d.record()
			d.unitDone(tunnel.BenchStageFull)
		})
		if err != nil {
			return err
		}
		order = d.stillInIt(order)
		d.plan(tunnel.BenchStageFull, len(order)*(rounds-round-1), planSeconds(d.prof.full))
	}
	return nil
}

// farBehind is how many points under the best a finalist may be in every ranking before
// more rounds of it are only time and data spent.
const farBehind = 25

func (d *benchDriver) stillInIt(order []int) []int {
	var best tunnel.BenchResult
	for _, r := range d.results {
		best.Score, best.TCPScore, best.UDPScore = max(best.Score, r.Score), max(best.TCPScore, r.TCPScore), max(best.UDPScore, r.UDPScore)
	}
	first := leaders(d.results, 2, overallScore)
	return slices.DeleteFunc(slices.Clone(order), func(i int) bool {
		r := d.results[i]
		// One round that carried nothing is a moment's fault until the next one says otherwise.
		if r.Rounds == 1 && r.FailedRounds == 1 {
			return false
		}
		return !slices.Contains(first, i) && r.Score < best.Score-farBehind && r.TCPScore < best.TCPScore-farBehind && r.UDPScore < best.UDPScore-farBehind
	})
}

func (d *benchDriver) tops() []int {
	return appendNew(leaders(d.results, 1, overallScore), append(leaders(d.results, 1, tcpScore), leaders(d.results, 1, udpScore)...)...)
}

// measureFinalists measures the best few in full. A close finish gets more rounds, and a
// candidate whose short look still outranks every one measured in full is measured too.
func (d *benchDriver) measureFinalists(ctx context.Context) error {
	d.enter(tunnel.BenchStageFull)
	order := leaders(d.results, d.prof.finalists, overallScore)
	order = appendNew(order, leaders(d.results, extraFinalists, tcpScore)...)
	order = appendNew(order, leaders(d.results, extraFinalists, udpScore)...)
	if len(order) == 0 {
		return errBenchNothing
	}
	slices.Sort(order)
	if err := d.playRounds(ctx, order, d.prof.rounds); err != nil {
		return err
	}
	for range 3 {
		late := slices.DeleteFunc(d.tops(), func(i int) bool { return d.results[i].Stage == tunnel.BenchStageFull })
		if len(late) == 0 || !d.affords(d.prof.lateWork(len(late))) {
			break
		}
		if err := d.playRounds(ctx, late, lateRounds); err != nil {
			return err
		}
	}
	for range d.prof.runoff {
		first := leaders(d.results, 2, overallScore)
		if len(first) < 2 || d.results[first[0]].Score-d.results[first[1]].Score > tunnel.BenchTie {
			break
		}
		if err := d.playRounds(ctx, first, 1); err != nil {
			return err
		}
	}
	return nil
}

// moreAfterHold is how many times the test goes on to the next in line when what led it did
// not last; on a path that cuts everything, trying every tunnel would take an hour.
const moreAfterHold = 4

// picks are the rows the test would recommend now, overall and for TCP and UDP services: of
// rows too close to tell apart, the first of the catalogue.
func (d *benchDriver) picks() []int {
	p := tunnel.SettleBench(slices.Clone(d.results))
	return slices.DeleteFunc(appendNew(nil, p.Best, p.TCP, p.UDP), func(i int) bool { return i < 0 })
}

func (d *benchDriver) cutByPath() bool {
	return d.path.Hold.State == tunnel.BenchHoldCut || d.path.Hold.State == tunnel.BenchHoldSlowed
}

func (d *benchDriver) notHeld(order []int) []int {
	return slices.DeleteFunc(slices.Clone(order), func(i int) bool {
		return d.results[i].State != tunnel.BenchOK || d.results[i].Hold.State != ""
	})
}

// looks are the best candidate of each look that no held one has: what a filter does to one
// tells nothing of another look, and everything of the rest of its own.
func (d *benchDriver) looks() []int {
	seen := map[string]bool{}
	for _, r := range d.results {
		if r.Hold.State != "" {
			seen[r.BenchLook()] = true
		}
	}
	return slices.DeleteFunc(leaders(d.results, len(d.results), overallScore), func(i int) bool {
		look := d.results[i].BenchLook()
		had := seen[look]
		seen[look] = true
		return had
	})
}

// hold puts as many of the candidates as the test can afford through a long flow.
func (d *benchDriver) hold(ctx context.Context, order []int) error {
	for len(order) > 0 && !d.affords(d.prof.holdWork(len(order))) {
		order = order[:len(order)-1]
	}
	if len(order) == 0 {
		return nil
	}
	d.enter(tunnel.BenchStageHold)
	d.plan(tunnel.BenchStageHold, len(order), d.prof.holdSeconds())
	if err := d.holdTogether(ctx, order); err != nil {
		return err
	}
	d.record()
	return nil
}

// holdLooks finds out, on a path that cuts or slows long flows, which looks are spared,
// before the slow rounds are spent on tunnels nobody could use.
func (d *benchDriver) holdLooks(ctx context.Context) error {
	if !d.cutByPath() {
		return nil
	}
	return d.hold(ctx, d.looks())
}

func (d *benchDriver) anyLasted() bool {
	return slices.ContainsFunc(d.results, tunnel.BenchResult.Lasted)
}

// holdBest checks what lasts: a long flow, a connection left idle and the way back after a
// restart. Whatever ends up first must have been through it, and have been measured in full.
func (d *benchDriver) holdBest(ctx context.Context) error {
	todo := d.notHeld(appendNew(d.picks(), leaders(d.results, d.prof.held, overallScore)...))
	for range moreAfterHold + 1 {
		held := len(d.notHeld(todo))
		if err := d.hold(ctx, todo); err != nil {
			return err
		}
		if held > 0 && len(d.notHeld(todo)) == held {
			break
		}
		// What lasted after no more than a short look is measured as the others were.
		var late []int
		for i, r := range d.results {
			if r.Lasted() && r.Stage != tunnel.BenchStageFull && d.affords(d.prof.lateWork(len(late)+1)) {
				late = append(late, i)
			}
		}
		if len(late) > 0 {
			d.enter(tunnel.BenchStageFull)
			if err := d.playRounds(ctx, late, lateRounds); err != nil {
				return err
			}
		}
		if todo = d.notHeld(d.picks()); !d.anyLasted() {
			todo = appendNew(todo, d.looks()...)
		}
		if len(todo) == 0 {
			break
		}
	}
	if d.anyLasted() {
		return nil
	}
	return d.hideCut(ctx)
}

// holdWidth keeps the idle connections of a batch within what the origin waits for one.
const holdWidth = 8

// holdTogether brings the candidates up side by side, so that while one carries its long
// flow the idle connections of the others sit through it.
func (d *benchDriver) holdTogether(ctx context.Context, order []int) error {
	for len(order) > 0 {
		var batch, rest []int
		solo := map[string]bool{}
		for _, i := range order {
			if s := d.results[i].Solo(); s != "" && solo[s] || len(batch) == holdWidth {
				rest = append(rest, i)
				continue
			} else if s != "" {
				solo[s] = true
			}
			batch = append(batch, i)
		}
		if err := d.holdBatch(ctx, batch); err != nil {
			return err
		}
		order = rest
	}
	return nil
}

func (d *benchDriver) holdBatch(ctx context.Context, batch []int) error {
	ups := make([]*benchUp, len(batch))
	var starting sync.WaitGroup
	for j, i := range batch {
		starting.Go(func() {
			up, fault := d.bringUp(ctx, d.results[i].BenchCandidate, d.prof.hold.Setup)
			if fault != nil {
				up = nil
			}
			ups[j] = up
		})
	}
	starting.Wait()
	defer func() {
		var stopping sync.WaitGroup
		for _, up := range ups {
			if up != nil {
				stopping.Go(func() { d.takeDown(up) })
			}
		}
		stopping.Wait()
	}()
	plan := d.prof.hold
	idlePlan := plan
	idlePlan.Hold = max(time.Duration(len(batch))*(plan.Hold+time.Second), minIdle)
	idle := make([]tunnel.BenchHold, len(batch))
	idleCtx, giveUp := context.WithCancel(ctx)
	var waiting sync.WaitGroup
	for j, up := range ups {
		if up == nil {
			continue
		}
		waiting.Go(func() {
			p := idlePlan
			p.Carries = carriesOnly(up.ready)
			out, _ := d.task(idleCtx, up, tunnel.BenchTask{Kind: tunnel.BenchTaskIdle, Plan: p}, nil)
			idle[j] = out.Hold
		})
	}
	defer waiting.Wait()
	defer giveUp()
	for j, i := range batch {
		if err := d.stop(ctx); err != nil {
			return err
		}
		r, up := &d.results[i], ups[j]
		if up == nil {
			// It worked in every round before; one that does not come up now is not to be relied on.
			r.Hold = tunnel.BenchHold{State: tunnel.BenchHoldCut, Error: "the tunnel did not come up again"}
			d.unitDone(tunnel.BenchStageHold)
			continue
		}
		p := plan
		p.Carries = carriesOnly(up.ready)
		carried := r.DownMbps
		if p.Carries == tunnel.ProtoUDP {
			carried = r.UDPDownMbps
		}
		p.Rate = tunnel.HoldRate(carried, p.Hold, p.HoldCap)
		d.update(func(rep *TunnelBenchReport) { rep.Current = r.Key })
		out, err := d.task(ctx, up, tunnel.BenchTask{Kind: tunnel.BenchTaskSustain, Plan: p}, d.setPhase)
		if err == nil {
			r.Hold = out.Hold
		} else {
			r.Hold = tunnel.BenchHold{State: tunnel.BenchHoldCut, Error: err.Error()}
		}
		d.update(func(rep *TunnelBenchReport) { rep.Bytes += out.Hold.Bytes })
		d.unitDone(tunnel.BenchStageHold)
	}
	if !slices.ContainsFunc(batch, func(i int) bool { return d.results[i].Lasted() }) {
		giveUp()
	}
	waiting.Wait()
	for j, i := range batch {
		// How a tunnel idles and comes back says nothing once its flows are cut.
		if ups[j] == nil || d.results[i].Hold.State == tunnel.BenchHoldCut {
			continue
		}
		h := &d.results[i].Hold
		h.Idle, h.IdleSeconds = idle[j].Idle, idle[j].IdleSeconds
		if h.Error == "" {
			h.Error = idle[j].Error
		}
		if err := d.stop(ctx); err != nil {
			return err
		}
		d.reconnect(ctx, ups[j], h)
	}
	d.record()
	return nil
}

// minIdle is the least a connection is left idle: middle boxes forget one within a minute.
const minIdle = 40 * time.Second

// reconnect restarts this server's end under the relay's eyes and notes how long the tunnel
// was gone, as after a restart of the panel or a break on the path.
func (d *benchDriver) reconnect(ctx context.Context, up *benchUp, h *tunnel.BenchHold) {
	d.update(func(r *TunnelBenchReport) { r.Current = up.cand.Key })
	var once sync.Once
	var restarting sync.WaitGroup
	plan := tunnel.BenchPlan{Setup: d.prof.hold.Setup, Carries: carriesOnly(up.ready)}
	out, err := d.task(ctx, up, tunnel.BenchTask{Kind: tunnel.BenchTaskReconnect, Plan: plan}, func(phase string) {
		d.setPhase(phase)
		once.Do(func() {
			restarting.Go(func() {
				up.end.Stop()
				if end, err := d.b.engine.startEnd(up.mine); err == nil {
					up.end = end
				}
			})
		})
	})
	restarting.Wait()
	if err == nil {
		h.ReconnectMs = out.Hold.ReconnectMs
	}
}

// hiddenTries is how many cut candidates are tried encrypted.
const hiddenTries = 2

// hideCut answers a filter that let no long flow through: the best candidates it caught are
// held again with their connections encrypted, and stay that way when they then last.
func (d *benchDriver) hideCut(ctx context.Context) error {
	e := d.evidence()
	e.Findings = append(e.Findings, tunnel.BenchPathCuts)
	tried := 0
	for _, i := range leaders(d.results, len(d.results), overallScore) {
		r := d.results[i]
		steps := r.TuningSteps(e, r.BenchMetrics)
		at := slices.IndexFunc(steps, func(v tunnel.BenchVariant) bool { return v.Why == tunnel.BenchWhyCut })
		if r.Hold.State == "" || at < 0 {
			continue
		}
		if tried++; tried > hiddenTries || !d.affords(d.prof.lateWork(1)) {
			break
		}
		before, runs := r, d.rounds[i]
		d.results[i].BenchTuning, d.results[i].Hold = steps[at].BenchTuning, tunnel.BenchHold{}
		if err := d.hold(ctx, []int{i}); err != nil {
			return err
		}
		if d.results[i].Lasted() {
			d.enter(tunnel.BenchStageFull)
			d.rounds[i] = nil
			if err := d.playRounds(ctx, []int{i}, lateRounds); err != nil {
				return err
			}
		}
		after := d.results[i]
		won := after.State == tunnel.BenchOK && after.Lasted()
		pair := []tunnel.BenchResult{before, after}
		pair[0].Stage, pair[0].Why, pair[0].Tuned = tunnel.BenchStageTune, steps[at].Why, !won
		pair[1].Stage, pair[1].Why, pair[1].Tuned = tunnel.BenchStageTune, steps[at].Why, won
		d.update(func(rep *TunnelBenchReport) { rep.Tuning = append(rep.Tuning, pair...) })
		if won {
			d.results[i].Tuned = true
			break
		}
		d.results[i], d.rounds[i] = before, runs
	}
	d.record()
	return nil
}
