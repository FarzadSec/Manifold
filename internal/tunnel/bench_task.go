package tunnel

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// BenchPlan is how one candidate is measured from the relay.
type BenchPlan struct {
	// Dial reaches the origin's test port through the tunnel; Echo, when set, is the origin's
	// tunnel address, pinged for the loss a stream protocol would hide, and Dev the interface.
	Dial string `json:"-"`
	Echo string `json:"-"`
	Dev  string `json:"-"`
	Key  []byte `json:"-"`

	Setup   time.Duration `json:"setup"`
	Phase   time.Duration `json:"phase"`
	Cap     int64         `json:"cap"`
	Streams int           `json:"streams"`
	// Pings, UDPPings and UDPSteps default to 20, 50 and 3; UDPCap, each way, to Cap.
	Pings    int   `json:"pings"`
	UDPPings int   `json:"udpPings"`
	UDPSteps int   `json:"udpSteps"`
	UDPCap   int64 `json:"udpCap"`
	// UDPStart is the rate in Mbps UDP is first sent at: the same for every tunnel, or a
	// slow TCP stream would decide how much UDP a tunnel is offered.
	UDPStart float64 `json:"udpStart"`
	// Hold is how long a flow or an idle connection must last, HoldCap the most a held flow
	// may carry and Rate its pace in Mbps.
	Hold    time.Duration `json:"hold"`
	HoldCap int64         `json:"holdCap"`
	Rate    float64       `json:"rate"`
	// Carries is ProtoTCP or ProtoUDP once the tunnel is known to carry that one alone.
	Carries string `json:"carries"`
}

func (p BenchPlan) withDefaults() BenchPlan {
	if p.Pings <= 0 {
		p.Pings = benchPings
	}
	if p.UDPPings <= 0 {
		p.UDPPings = benchUDPPings
	}
	if p.UDPSteps <= 0 {
		p.UDPSteps = 3
	}
	if p.UDPCap <= 0 {
		p.UDPCap = p.Cap
	}
	return p
}

// benchIdleMax bounds how long the origin keeps an idle test connection.
const benchIdleMax = 6 * time.Minute

// Check refuses a measurement larger than any profile asks for, as another server sends it.
func (p BenchPlan) Check() error {
	const gib = 1 << 30
	if p.Setup < time.Second || p.Setup > time.Minute || p.Phase < 0 || p.Phase > 30*time.Second ||
		p.Cap < 0 || p.Cap > gib || p.UDPCap < 0 || p.UDPCap > gib || p.HoldCap < 0 || p.HoldCap > gib ||
		p.Hold < 0 || p.Hold > benchIdleMax || p.Rate < 0 || p.Rate > udpMaxMbps || p.UDPStart < 0 || p.UDPStart > udpMaxMbps || p.Streams < 0 || p.Streams > 32 ||
		!slices.Contains([]string{"", ProtoTCP, ProtoUDP}, p.Carries) || p.Pings < 0 || p.Pings > 200 || p.UDPPings < 0 || p.UDPPings > 500 || p.UDPSteps < 0 || p.UDPSteps > 5 {
		return errors.New("the measurement asked for is outside what a test does")
	}
	return nil
}

// Kinds of work the relay does for a test, whichever server drives it.
const (
	BenchTaskAwait     = "await"
	BenchTaskMeasure   = "measure"
	BenchTaskPath      = "path"
	BenchTaskSustain   = "sustain"
	BenchTaskIdle      = "idle"
	BenchTaskReconnect = "reconnect"
	BenchTaskLoad      = "load"
	BenchTaskHelpers   = "helpers"
)

// BenchTask is one piece of that work.
type BenchTask struct {
	Kind string    `json:"kind"`
	Plan BenchPlan `json:"plan"`
	// Tools are the helper programs to have ready, within the plan's Hold.
	Tools []string `json:"tools,omitempty"`
}

// BenchOutcome is what a task found; the field its kind fills is set.
type BenchOutcome struct {
	Metrics BenchMetrics  `json:"metrics"`
	Path    BenchPath     `json:"path"`
	Hold    BenchHold     `json:"hold"`
	Load    BenchHostLoad `json:"load"`
	// DevMTU is what the tunnel's interface carried when the largest packet was looked for.
	DevMTU int `json:"devMtu"`
	// Missing says of each helper program that could not be had why not.
	Missing map[string]string `json:"missing,omitempty"`
}

// RunBenchTask does one piece of a test's work on this server and says what it found.
func RunBenchTask(ctx context.Context, t BenchTask, phase func(string)) BenchOutcome {
	var out BenchOutcome
	switch t.Kind {
	case BenchTaskAwait:
		out.Metrics, out.DevMTU = Await(ctx, t.Plan, phase)
	case BenchTaskMeasure:
		out.Metrics = Measure(ctx, t.Plan, phase)
	case BenchTaskPath:
		out.Path = ProbeBenchPath(ctx, t.Plan, phase)
	case BenchTaskSustain:
		out.Hold = Sustain(ctx, t.Plan, phase)
	case BenchTaskIdle:
		out.Hold = KeepIdle(ctx, t.Plan)
	case BenchTaskReconnect:
		out.Hold = Reconnect(ctx, t.Plan, phase)
	case BenchTaskHelpers:
		orSilent(phase)(BenchPhaseHelpers)
		out.Missing = readyHelpers(ctx, t.Tools, t.Plan.Hold)
	case BenchTaskLoad:
		out.Load = SampleHostLoad(ctx, t.Plan.Dial, t.Plan.Phase)
	}
	return out
}

// readyHelpers has each helper program downloaded, for as long as wait allows: fetched beside
// a measurement, tens of megabytes would be taken for the path's weakness.
func readyHelpers(ctx context.Context, tools []string, wait time.Duration) map[string]string {
	missing := map[string]string{}
	for end := time.Now().Add(wait); ; {
		clear(missing)
		pending := false
		for _, tool := range tools {
			if err := helpers.ensure(tool); err != nil {
				missing[tool] = err.Error()
				pending = pending || strings.Contains(err.Error(), "downloading")
			}
		}
		if !pending || ctx.Err() != nil || time.Now().After(end) {
			return missing
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}
