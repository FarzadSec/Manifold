package tunnel

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
)

// BenchTuning is what a test varies on one candidate; the tunnel made from a result gets
// the same values. An empty field leaves the kind's own default.
type BenchTuning struct {
	MTU        int    `json:"mtu,omitempty" example:"1360"`
	Preset     string `json:"preset,omitempty" example:"aggressive"`
	Encryption string `json:"encryption,omitempty" example:"stealth"`
	Stripe     int    `json:"stripe,omitempty" example:"8"`
	FECData    int    `json:"fecData,omitempty" example:"10"`
	FECParity  int    `json:"fecParity,omitempty" example:"5"`
}

func (t BenchTuning) apply(s *TunnelSettings) {
	if t.MTU != 0 {
		s.MTU = t.MTU
	}
	if t.Preset != "" {
		s.Preset = t.Preset
	}
	if t.Encryption != "" {
		s.Encryption = t.Encryption
	}
	if t.Stripe != 0 {
		s.Stripe = t.Stripe
	}
	if t.FECParity != 0 {
		s.FECData, s.FECParity = t.FECData, t.FECParity
	}
}

// The values a test tries; the other server refuses any other in a request.
const (
	benchStripe     = 8
	benchEncryption = "stealth"
	benchMinMTU     = 576
)

// CheckTuning refuses settings no test tries for this candidate, since they arrive from the other server.
func (c BenchCandidate) CheckTuning() error {
	t := c.BenchTuning
	switch {
	case t.MTU != 0 && (!c.HasInterface() || t.MTU < benchMinMTU || t.MTU > 1500):
		return fmt.Errorf("MTU %d is not one the test tries for %s", t.MTU, c.Key)
	case t.Stripe != 0 && t.Stripe != benchStripe,
		t.Encryption != "" && t.Encryption != benchEncryption,
		t.Preset != "" && !slices.Contains([]string{PresetBalance, PresetTurbo, PresetAggressive, PresetThroughput}, t.Preset),
		t.FECData < 0 || t.FECData > 32 || t.FECParity < 0 || t.FECParity > 32 || (t.FECData == 0) != (t.FECParity == 0):
		return errors.New("the settings asked for are not ones the test tries")
	}
	return nil
}

// What the path did to the test, as findings the page puts in one sentence.
const (
	BenchPathClean      = "clean"
	BenchPathLoss       = "loss"
	BenchPathPerFlow    = "perFlow"
	BenchPathUDPBlocked = "udpBlocked"
	BenchPathTCPBlocked = "tcpBlocked"
	BenchPathNarrow     = "narrowMtu"
	BenchPathCuts       = "cutsFlows"
	BenchPathSlows      = "slowsFlows"
	BenchPathUnsteady   = "unsteady"
	BenchPathUnknown    = "unknown"
)

// BenchOuter is what a candidate looks like on the path: tcp, udp, icmp, or ip for a
// protocol of its own, which decides what a filter does to it.
func (c BenchCandidate) BenchOuter() string {
	name := cmp.Or(c.Transport, c.Carrier)
	switch {
	case IsKernel(c.Kind):
		return "ip"
	case slices.Contains([]string{"kcp", "quic", "udp", CarrierMASQUE, CarrierAWG, CarrierFOUGRE, CarrierGUEIPIP}, name):
		return ProtoUDP
	case name == CarrierXDI:
		return "icmp"
	case name == CarrierXGRE:
		return "ip"
	}
	return ProtoTCP
}

// benchLooks names the kinds a filter cannot tell from each other; any other is a look of its own.
var benchLooks = map[string]string{
	"tcp": ProtoTCP, "tcpmux": ProtoTCP, "ws": "http", "wsmux": "http", "wss": "tls", "wssmux": "tls",
	"kcp": ProtoUDP, "udp": ProtoUDP, "quic": "quic", CarrierMASQUE: "quic", KindGRETAP: KindGRE, CarrierXGRE: KindGRE,
}

// BenchLook is what a filter on the path sees of a candidate: two of one look share a fate.
func (c BenchCandidate) BenchLook() string {
	name := cmp.Or(c.Transport, c.Carrier, c.Kind)
	look := cmp.Or(benchLooks[name], name)
	if c.Encryption != "" {
		look += "+" + c.Encryption
	}
	return look
}

const (
	// A path or a tunnel that lost this many percent of paced datagrams loses packets for real.
	benchLossy = 1.0
	// Together the streams must carry this many times one alone before each counts as held back.
	benchPerFlow = 2.2
	// A path MTU under this one is narrow: a full-sized packet of a common uplink does not cross.
	benchFullMTU = 1500
)

// DiagnoseBench names what the path between the servers does, from the bare probe and, for
// what it could not see, from how the candidates did.
func DiagnoseBench(p BenchPath, results []BenchResult) []string {
	var out []string
	worked, tried := map[string]int{}, map[string]int{}
	var losses, single, loaded, spreads []float64
	hold := p.Hold.State
	for _, r := range results {
		if r.State != BenchOK && r.State != BenchFailed {
			continue
		}
		outer := r.BenchOuter()
		tried[outer]++
		if r.State != BenchOK {
			continue
		}
		worked[outer]++
		if r.UDP {
			losses = append(losses, r.UDPLoss)
		}
		if r.TCP && r.Streams > 0 {
			single, loaded = append(single, r.DownMbps), append(loaded, r.LoadDownMbps)
		}
		if r.Rounds > 1 {
			spreads = append(spreads, r.Spread)
		}
	}
	if !p.TCP && !p.UDP && len(worked) == 0 {
		return []string{BenchPathUnknown}
	}
	udpGone := (p.TCP && !p.UDP && worked[ProtoUDP] == 0) || (!p.TCP && !p.UDP && tried[ProtoUDP] > 1 && worked[ProtoUDP] == 0 && worked[ProtoTCP] > 0)
	tcpGone := (p.UDP && !p.TCP && worked[ProtoTCP] == 0) || (!p.TCP && !p.UDP && tried[ProtoTCP] > 1 && worked[ProtoTCP] == 0 && worked[ProtoUDP] > 0)
	if udpGone {
		out = append(out, BenchPathUDPBlocked)
	}
	if tcpGone {
		out = append(out, BenchPathTCPBlocked)
	}
	switch hold {
	case BenchHoldCut:
		out = append(out, BenchPathCuts)
	case BenchHoldSlowed:
		out = append(out, BenchPathSlows)
	}
	if p.holdsEachFlow() ||
		(!p.TCP && len(single) > 0 && median(loaded) >= benchPerFlow*median(single)) {
		out = append(out, BenchPathPerFlow)
	}
	loss := p.Loss
	if !p.UDP && len(losses) > 0 {
		loss = median(losses)
	}
	if loss >= benchLossy {
		out = append(out, BenchPathLoss)
	}
	if p.MTU > 0 && p.MTU < benchFullMTU {
		out = append(out, BenchPathNarrow)
	}
	if len(spreads) > 0 && median(spreads) > 40 {
		out = append(out, BenchPathUnsteady)
	}
	if len(out) == 0 {
		out = append(out, BenchPathClean)
	}
	return out
}

// holdsEachFlow tells a path that gives several streams much more than one from a lossy one,
// where a single stream is slow by bad luck and the one the other way is not.
func (p BenchPath) holdsEachFlow() bool {
	alone := p.DownMbps
	if p.Loss >= benchLossy {
		alone = max(alone, p.UpMbps)
	}
	return alone > 0 && p.SumDownMbps >= benchPerFlow*alone && p.LoneIsSlow()
}

// LoneIsSlow tells a stream the path holds back from one that is fast enough for any user,
// or that a long round trip limits to the 4 MiB in flight Linux gives one stream.
func (p BenchPath) LoneIsSlow() bool {
	window := math.Inf(1)
	if p.LatencyMs > 0 {
		window = 4 * 8 * 1.048576 / (p.LatencyMs / 1000)
	}
	return p.DownMbps < min(300, 0.7*window)
}

// UDPStart is the rate every tunnel's UDP is first tried at: what the path carries, so that
// each is offered the same; 0 when the path was not measured.
func (p BenchPath) UDPStart() float64 {
	return min(max(p.DownMbps, p.UpMbps, p.SumDownMbps), udpMaxMbps)
}

// BenchVariant is one change of settings worth measuring against a candidate's own.
type BenchVariant struct {
	BenchTuning
	Why string
}

// BenchWhyCut is the reason of the settings that hide a flow from a filter.
const BenchWhyCut = BenchPathCuts

// BenchEvidence is what the test knows of the path when it chooses what to try.
type BenchEvidence struct {
	Findings  []string
	LossPct   float64
	LatencyMs float64
}

func (e BenchEvidence) has(finding string) bool { return slices.Contains(e.Findings, finding) }

// TuningSteps are the settings worth trying on a working candidate, one factor each and the
// most likely to matter first. Only what the path calls for is tried, never a grid.
func (c BenchCandidate) TuningSteps(e BenchEvidence, m BenchMetrics) []BenchVariant {
	if c.Engine != EngineV2 {
		return nil
	}
	var out []BenchVariant
	try := func(why string, change func(*BenchTuning)) {
		t := c.BenchTuning
		change(&t)
		if t != c.BenchTuning {
			out = append(out, BenchVariant{BenchTuning: t, Why: why})
		}
	}
	tr, _ := transportOfV2(c.Transport)
	if slices.Contains(tr.encryptions, benchEncryption) && !tr.tls && (e.has(BenchPathCuts) || e.has(BenchPathSlows)) {
		try(BenchWhyCut, func(t *BenchTuning) { t.Encryption = benchEncryption })
	}
	loss := e.LossPct
	if c.BenchOuter() != ProtoTCP {
		// Inside a stream, lost datagrams are its full queue and say nothing of the path.
		loss = max(loss, m.UDPLoss)
	}
	perFlow := e.has(BenchPathPerFlow) || (m.Streams > 0 && m.LoadDownMbps >= benchPerFlow*m.DownMbps)
	if tr.stripe && (perFlow || loss >= benchLossy) {
		try("perFlow", func(t *BenchTuning) { t.Stripe = benchStripe })
	}
	if carrierV2(c.Carrier).datagram && loss >= benchLossy {
		// Half as many spare packets repair bursts of a third; past 5 % they come in numbers.
		parity := 5
		if loss >= 5 {
			parity = 8
		}
		try("loss", func(t *BenchTuning) { t.FECData, t.FECParity = 10, parity })
	}
	// Turbo's buffers hold 4 MiB in flight; a longer, faster path needs Aggressive's.
	inFlight := max(m.LoadDownMbps, m.DownMbps, m.LoadUpMbps, m.UpMbps) * 1e6 / 8 * max(m.LatencyMs, e.LatencyMs) / 1000
	switch {
	case c.Transport == "kcp" && loss < 5:
		try("bandwidth", func(t *BenchTuning) { t.Preset = PresetThroughput })
	case inFlight > 4<<20 || loss >= 3:
		try("inFlight", func(t *BenchTuning) { t.Preset = PresetAggressive })
	}
	return out
}

// StartMTU is the MTU a kernel link needs on a path narrower than this server's uplink; the
// kernel sizes a link by the uplink alone. 0 leaves the default, which BackPack measures.
func (c BenchCandidate) StartMTU(pathMTU int) int {
	if !IsKernel(c.Kind) || pathMTU <= 0 || pathMTU >= benchFullMTU || c.NeedsIPv6() {
		return 0
	}
	return max(pathMTU-encapOverhead(c.Kind, 1), benchMinMTU)
}

// Solo names what two candidates cannot share at one time between the same two servers: the
// kernel takes one IPIP and one SIT link, and a raw-socket carrier reads its twin's packets.
func (c BenchCandidate) Solo() string {
	switch name := cmp.Or(c.Transport, c.Carrier); {
	case c.Kind == KindIPIP, c.Kind == KindSIT:
		return c.Kind
	case slices.Contains([]string{CarrierPCK, CarrierSNI, CarrierXDI, CarrierFOUGRE, CarrierGUEIPIP, CarrierXGRE}, name):
		return name
	}
	return ""
}
