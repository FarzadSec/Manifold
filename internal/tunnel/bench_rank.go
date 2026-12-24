package tunnel

import (
	"cmp"
	"math"
	"slices"
)

// States of a candidate's result; a pending one has not been measured yet.
const (
	BenchOK      = "ok"
	BenchFailed  = "failed"
	BenchSkipped = "skipped"
	BenchPending = "pending"
)

// Stages of a test: the bare path, a short look at every candidate, settings tried on the
// best, the best measured in turn over several rounds, and what lasts.
const (
	BenchStagePath   = "path"
	BenchStageScreen = "screen"
	BenchStageTune   = "tune"
	BenchStageFull   = "full"
	BenchStageHold   = "hold"
)

// Why a candidate did not work, for the page to say in the admin's language with what to do.
const (
	BenchNoKernel   = "noKernel"
	BenchLinkExists = "linkExists"
	BenchNoBackPack = "noBackpack"
	BenchNoHelper   = "noHelper"
	BenchNoIPv6     = "noIpv6"
	BenchNoAnswer   = "noAnswer"
	BenchStopped    = "stopped"
	BenchStalled    = "stalled"
	BenchRefused    = "refused"
)

// BenchResult is how one candidate did with the settings it did best with. Every score is
// out of 100 against the best of the whole test, so any two rows can be compared.
type BenchResult struct {
	BenchCandidate
	BenchMetrics
	State string `json:"state" example:"ok"`
	// Reason names why it did not work and Where which end, client or server, it is about.
	Reason string `json:"reason,omitempty" example:""`
	Where  string `json:"where,omitempty" example:""`
	// Stage is the round that measured it: a short look, or the full rounds.
	Stage    string  `json:"stage" example:"full"`
	Score    float64 `json:"score" example:"87.4"`
	TCPScore float64 `json:"tcpScore" example:"91.2"`
	UDPScore float64 `json:"udpScore" example:"80.5"`
	// Rounds is how many times it was measured in full, FailedRounds how many of them carried
	// nothing, and Spread how far its rate moved between them, in percent.
	Rounds       int       `json:"rounds" example:"3"`
	FailedRounds int       `json:"failedRounds" example:"0"`
	Spread       float64   `json:"spread" example:"6.5"`
	Hold         BenchHold `json:"hold"`
	// Estimated says the score was worked out from the short look alone.
	Estimated bool `json:"estimated,omitempty" example:"false"`
	// Tuned says a setting beat the kind's default when both were measured in turn.
	Tuned bool `json:"tuned,omitempty" example:"true"`
	// Why names the condition a tuning row was tried for.
	Why string `json:"why,omitempty" example:""`
	// scale brings a short look's rates to what a full round would have read.
	scale benchScale
	// assumed is how a row not held yet is taken to last, after what became of its like.
	assumed BenchHold
}

type benchScale struct{ tcp, udp float64 }

func (s benchScale) of(v float64) float64 {
	if v <= 0 {
		return 1
	}
	return v
}

// Throughput weighs one stream each way and the loaded streams into one figure in Mbps.
func (m BenchMetrics) Throughput() float64 {
	if m.Streams == 0 {
		return 0.5*m.DownMbps + 0.5*m.UpMbps
	}
	return 0.3*m.DownMbps + 0.3*m.UpMbps + 0.2*m.LoadDownMbps + 0.2*m.LoadUpMbps
}

// UDPRate is the rate UDP held, the mean of both ways, in Mbps.
func (m BenchMetrics) UDPRate() float64 { return 0.5*m.UDPDownMbps + 0.5*m.UDPUpMbps }

func (r BenchResult) udpLoss() float64 { return max(r.UDPLoss, (r.UDPDownLoss+r.UDPUpLoss)/2) }

func loadedLatency(m BenchMetrics) float64 {
	if m.LoadLatencyMs > 0 {
		return m.LoadLatencyMs
	}
	return m.LatencyMs
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	v = slices.Clone(v)
	slices.Sort(v)
	if n := len(v); n%2 == 0 {
		return (v[n/2-1] + v[n/2]) / 2
	}
	return v[len(v)/2]
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// MergeBenchRounds folds a candidate's rounds into one figure each: the median of the rates
// and latencies, so one bad moment decides nothing, and the mean of losses, so none is hidden.
func MergeBenchRounds(runs []BenchMetrics) (m BenchMetrics, failed int, spread float64) {
	var ok []BenchMetrics
	fault := ""
	for _, r := range runs {
		if r.Error != "" {
			failed++
			fault = "a round carried nothing: " + r.Error
			continue
		}
		ok = append(ok, r)
	}
	if len(ok) == 0 {
		if len(runs) > 0 {
			m = runs[len(runs)-1]
		}
		return m, failed, 0
	}
	mid := func(use func(BenchMetrics) bool, get func(BenchMetrics) float64) float64 {
		var v []float64
		for _, r := range ok {
			if use(r) {
				v = append(v, get(r))
			}
		}
		return round2(median(v))
	}
	mean := func(use func(BenchMetrics) bool, get func(BenchMetrics) float64) float64 {
		sum, n := 0.0, 0
		for _, r := range ok {
			if use(r) {
				sum, n = sum+get(r), n+1
			}
		}
		if n == 0 {
			return 0
		}
		return round2(sum / float64(n))
	}
	tcp := func(r BenchMetrics) bool { return r.TCP }
	udp := func(r BenchMetrics) bool { return r.UDP }
	any := func(BenchMetrics) bool { return true }
	loaded := func(r BenchMetrics) bool { return r.TCP && r.Streams > 0 }
	m = ok[len(ok)-1]
	m.TCP, m.UDP = slices.ContainsFunc(ok, tcp), slices.ContainsFunc(ok, udp)
	m.SetupMs = mid(any, func(r BenchMetrics) float64 { return r.SetupMs })
	m.LatencyMs = mid(tcp, func(r BenchMetrics) float64 { return r.LatencyMs })
	m.JitterMs = mid(tcp, func(r BenchMetrics) float64 { return r.JitterMs })
	m.Loss = mean(tcp, func(r BenchMetrics) float64 { return r.Loss })
	m.DownMbps = mid(tcp, func(r BenchMetrics) float64 { return r.DownMbps })
	m.UpMbps = mid(tcp, func(r BenchMetrics) float64 { return r.UpMbps })
	m.LoadDownMbps = mid(loaded, func(r BenchMetrics) float64 { return r.LoadDownMbps })
	m.LoadUpMbps = mid(loaded, func(r BenchMetrics) float64 { return r.LoadUpMbps })
	m.LoadLatencyMs = mid(loaded, func(r BenchMetrics) float64 { return r.LoadLatencyMs })
	m.UDPLatencyMs = mid(udp, func(r BenchMetrics) float64 { return r.UDPLatencyMs })
	m.UDPJitterMs = mid(udp, func(r BenchMetrics) float64 { return r.UDPJitterMs })
	m.UDPLoss = mean(udp, func(r BenchMetrics) float64 { return r.UDPLoss })
	m.UDPDownMbps = mid(udp, func(r BenchMetrics) float64 { return r.UDPDownMbps })
	m.UDPDownLoss = mean(udp, func(r BenchMetrics) float64 { return r.UDPDownLoss })
	m.UDPUpMbps = mid(udp, func(r BenchMetrics) float64 { return r.UDPUpMbps })
	m.UDPUpLoss = mean(udp, func(r BenchMetrics) float64 { return r.UDPUpLoss })
	m.StreamErrors, m.Streams, m.Bytes, m.Warning, m.PacketMTU = 0, 0, 0, fault, 0
	for _, r := range ok {
		m.StreamErrors += r.StreamErrors
		m.Streams = max(m.Streams, r.Streams)
		m.Bytes += r.Bytes
		m.Warning = cmp.Or(m.Warning, r.Warning)
		m.PacketMTU = max(m.PacketMTU, r.PacketMTU)
	}
	rate := func(r BenchMetrics) float64 {
		if m.TCP {
			return r.Throughput()
		}
		return r.UDPRate()
	}
	lo, hi := math.Inf(1), 0.0
	var rates []float64
	for _, r := range ok {
		v := rate(r)
		lo, hi, rates = min(lo, v), max(hi, v), append(rates, v)
	}
	if mid := median(rates); mid > 0 && len(rates) > 1 {
		spread = round1(100 * (hi - lo) / mid)
	}
	return m, failed, spread
}

// CalibrateBench puts the rows only looked at briefly on the scale of the ones measured in
// full: short is each row's short look, and what the full rows gained since is what they get.
func CalibrateBench(results []BenchResult, short map[string]BenchMetrics) {
	var tcp, udp []float64
	for _, r := range results {
		s, ok := short[r.Key]
		if r.State != BenchOK || r.Stage != BenchStageFull || !ok || r.Tuned {
			continue
		}
		if a, b := s.Throughput(), r.Throughput(); r.TCP && a > 0 && b > 0 {
			tcp = append(tcp, b/a)
		}
		if a, b := s.UDPRate(), r.UDPRate(); r.UDP && a > 0 && b > 0 {
			udp = append(udp, b/a)
		}
	}
	for i := range results {
		r := &results[i]
		r.scale, r.Estimated = benchScale{}, false
		if r.State == BenchOK && r.Stage == BenchStageScreen {
			r.scale, r.Estimated = benchScale{tcp: median(tcp), udp: median(udp)}, len(tcp)+len(udp) > 0
		}
	}
}

// Lasted reports whether the row was held and its long flow came to its end unharmed.
func (r BenchResult) Lasted() bool { return r.Hold.State == BenchHoldOK }

// AssumeBenchHolds has a row that was not held share the fate of those a filter cannot tell
// from it, unless one of them lasted; plain TCP shares the bare path's until one was held.
func AssumeBenchHolds(results []BenchResult, path BenchHold) {
	fate := map[string]BenchHold{}
	for _, r := range results {
		if look := r.BenchLook(); r.State == BenchOK && r.Hold.State != "" && fate[look].State != BenchHoldOK {
			fate[look] = r.Hold
		}
	}
	if _, held := fate[ProtoTCP]; !held {
		fate[ProtoTCP] = path
	}
	for i := range results {
		results[i].assumed = BenchHold{}
		if h := fate[results[i].BenchLook()]; h.State != BenchHoldOK {
			results[i].assumed = BenchHold{State: h.State, StartMbps: h.StartMbps, EndMbps: h.EndMbps}
		}
	}
}

// BenchPicks are indexes into the results, or -1: the best tunnel for every inbound, and
// the best for TCP inbounds and for UDP inbounds alone.
type BenchPicks struct {
	Best int
	TCP  int
	UDP  int
}

// Weights of the overall score: TCP serves most inbounds, UDP serves WireGuard, L2TP and
// OpenVPN over UDP, and a tunnel that carries only one loses the other's share.
const (
	tcpShare = 0.6
	udpShare = 0.4
	// ipv6Share is what is left to a tunnel no user on IPv4 can come through.
	ipv6Share = 0.4
)

// kept says how much of its rate and of its steadiness a tunnel keeps once it lasts: a flow
// that is cut or slowed, a dead idle connection and rounds that failed all cost it.
func (r BenchResult) kept() (rate, steady float64) {
	rate, steady = 1, 1
	hold := r.Hold
	if hold.State == "" {
		hold = r.assumed
		if r.DownMbps > 0 {
			// Its own rate may have been read after it was slowed already.
			hold.StartMbps = min(hold.StartMbps, r.DownMbps)
		}
	}
	switch hold.State {
	case BenchHoldSlowed:
		steady = 0.5
		if hold.StartMbps > 0 {
			rate = min(hold.EndMbps/hold.StartMbps, 1)
		}
	case BenchHoldCut:
		rate, steady = 0.3, 0
	}
	if r.Hold.Idle == BenchIdleDead {
		steady *= 0.5
	}
	switch back := r.Hold.ReconnectMs / 1000; {
	case back < 0:
		steady *= 0.5
	case back > 5:
		// A minute without users after every break costs a fifth of what steadiness gives.
		steady *= 1 - 0.2*min(back/60, 1)
	}
	steady *= 1 - 0.5*min(r.Spread/100, 1)
	if r.Rounds > 0 && r.FailedRounds > 0 {
		share := float64(r.Rounds-r.FailedRounds) / float64(r.Rounds)
		rate, steady = rate*share, steady*share
	}
	return rate, steady
}

// RankBench scores every result and picks the best. Throughput weighs most; loss, broken
// streams, an unsteady rate and queueing under load take away what a fast path would gain.
func RankBench(results []BenchResult) BenchPicks {
	var maxT, maxU float64
	minLat, minLoad, minUDP := math.Inf(1), math.Inf(1), math.Inf(1)
	tcpRate := func(r BenchResult) float64 {
		rate, _ := r.kept()
		return r.Throughput() * r.scale.of(r.scale.tcp) * rate
	}
	udpRate := func(r BenchResult) float64 {
		rate, _ := r.kept()
		return r.UDPRate() * r.scale.of(r.scale.udp) * rate
	}
	for _, r := range results {
		if r.State != BenchOK {
			continue
		}
		if r.TCP {
			maxT = max(maxT, tcpRate(r))
			minLat = min(minLat, max(r.LatencyMs, benchLatencyFloor))
			if r.Streams > 0 {
				minLoad = min(minLoad, max(loadedLatency(r.BenchMetrics), benchLatencyFloor))
			}
		}
		if r.UDP {
			maxU = max(maxU, udpRate(r))
			minUDP = min(minUDP, max(r.UDPLatencyMs, benchLatencyFloor))
		}
	}
	for i := range results {
		r := &results[i]
		r.Score, r.TCPScore, r.UDPScore = 0, 0, 0
		if r.State != BenchOK {
			continue
		}
		_, steady := r.kept()
		if r.TCP {
			var tRel float64
			if maxT > 0 {
				tRel = tcpRate(*r) / maxT
			}
			lRel := minLat / max(r.LatencyMs, benchLatencyFloor)
			// A short look runs no load; its queueing is taken to be as its latency is.
			qRel := lRel
			if r.Streams > 0 {
				qRel = min(minLoad/max(loadedLatency(r.BenchMetrics), benchLatencyFloor), 1)
			}
			keep := 1 - min(r.Loss, 100)/100
			broken := 0.0
			if streams := (r.Streams + 2) * max(r.Rounds, 1); r.StreamErrors > 0 {
				broken = min(float64(r.StreamErrors)/float64(streams), 1)
			}
			r.TCPScore = round1(100 * (0.50*tRel + 0.15*lRel + 0.10*qRel + 0.25*keep*keep*(1-broken)*steady))
		}
		if r.UDP {
			var uRel float64
			if maxU > 0 {
				uRel = udpRate(*r) / maxU
			}
			lRel := minUDP / max(r.UDPLatencyMs, benchLatencyFloor)
			keep := 1 - min(r.udpLoss(), 100)/100
			r.UDPScore = round1(100 * (0.50*uRel + 0.15*lRel + 0.35*keep*keep*steady))
		}
		if r.CarriesIPv6Only() {
			r.TCPScore, r.UDPScore = round1(ipv6Share*r.TCPScore), round1(ipv6Share*r.UDPScore)
		}
		r.Score = round1(tcpShare*r.TCPScore + udpShare*r.UDPScore)
	}
	overall, tcp, udp := scoreFields()
	return BenchPicks{Best: topOf(results, overall), TCP: topOf(results, tcp), UDP: topOf(results, udp)}
}

// benchLatencyFloor is the round trip, in ms, below which a shorter one is no better:
// between two servers in one building a tenth of a millisecond would decide the score.
const benchLatencyFloor = 5.0

type scoreField func(*BenchResult) *float64

func scoreFields() (overall, tcp, udp scoreField) {
	return func(r *BenchResult) *float64 { return &r.Score },
		func(r *BenchResult) *float64 { return &r.TCPScore },
		func(r *BenchResult) *float64 { return &r.UDPScore }
}

func topOf(results []BenchResult, field scoreField) int {
	best := -1
	for i := range results {
		if v := *field(&results[i]); v > 0 && (best < 0 || v > *field(&results[best])) {
			best = i
		}
	}
	return best
}

// BenchTie is how far apart two scores must be before the test calls one better: two runs
// of one tunnel over one path differ by about as much.
const BenchTie = 2.0

// SettleBench ends a ranking: a row never measured in full stays below the best one that
// was, and rows within the test's accuracy of the best share its score, the first listed first.
func SettleBench(results []BenchResult) BenchPicks {
	settle := func(field scoreField) int {
		full := -1
		for i := range results {
			if v := *field(&results[i]); v > 0 && results[i].Stage == BenchStageFull && (full < 0 || v > *field(&results[full])) {
				full = i
			}
		}
		if full < 0 {
			return topOf(results, field)
		}
		best := *field(&results[full])
		var tied []int
		sum := 0.0
		for i := range results {
			v := field(&results[i])
			switch {
			case results[i].Stage != BenchStageFull:
				*v = min(*v, max(round1(best-BenchTie), 0))
			case *v > 0 && *v >= best-BenchTie:
				tied, sum = append(tied, i), sum+*v
			}
		}
		if len(tied) > 1 {
			for _, i := range tied {
				*field(&results[i]) = round1(sum / float64(len(tied)))
			}
		}
		// What was seen to last goes before what was not looked at.
		if at := slices.IndexFunc(tied, func(i int) bool { return results[i].Lasted() }); at > 0 && results[tied[0]].Hold.State == "" {
			return tied[at]
		}
		return tied[0]
	}
	overall, tcp, udp := scoreFields()
	return BenchPicks{Best: settle(overall), TCP: settle(tcp), UDP: settle(udp)}
}

var benchStateOrder = map[string]int{BenchOK: 0, BenchPending: 1, BenchFailed: 2, BenchSkipped: 3}

// SortBench lists results best first, then what failed and what was skipped; equal ones keep
// their order, so the pick of a tie stays first.
func SortBench(results []BenchResult) {
	slices.SortStableFunc(results, func(a, b BenchResult) int {
		return cmp.Or(cmp.Compare(benchStateOrder[a.State], benchStateOrder[b.State]), cmp.Compare(b.Score, a.Score))
	})
}

// BenchBeats reports whether the rounds of a changed candidate beat those of its base, both
// measured in turn: in every pair but one at most, and by more than either moved by itself.
func BenchBeats(base, changed []BenchMetrics) (won bool, baseScore, changedScore float64) {
	n := min(len(base), len(changed))
	if n == 0 {
		return false, 0, 0
	}
	row := func(m BenchMetrics) BenchResult {
		r := BenchResult{BenchMetrics: m, State: BenchOK, Rounds: 1}
		if m.Error != "" {
			r.State = BenchFailed
		}
		return r
	}
	wins := 0
	var gaps, b, c []float64
	for i := range n {
		pair := []BenchResult{row(base[i]), row(changed[i])}
		RankBench(pair)
		if pair[1].Score > pair[0].Score {
			wins++
		}
		gaps = append(gaps, pair[1].Score-pair[0].Score)
		b, c = append(b, pair[0].Score), append(c, pair[1].Score)
	}
	noise := 3.0
	if n > 1 {
		_, _, s1 := MergeBenchRounds(base[:n])
		_, _, s2 := MergeBenchRounds(changed[:n])
		// Half of a rate's spread is about what it moves a score, since throughput weighs half.
		noise = max(noise, min(s1, s2)/2*0.5)
	}
	return wins >= n-n/3 && median(gaps) >= noise, round1(median(b)), round1(median(c))
}
