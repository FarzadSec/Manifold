package tunnel

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
)

// How a long flow through a tunnel ended, and how a connection left idle did.
const (
	BenchHoldOK     = "ok"
	BenchHoldSlowed = "slowed"
	BenchHoldCut    = "cut"
	BenchIdleOK     = "ok"
	BenchIdleDead   = "dead"
)

// BenchHold is what lasts: a filter may let a flow start at full speed and slow or cut it
// after some seconds or megabytes, which a short transfer never shows. Empty was not checked.
type BenchHold struct {
	State     string  `json:"state,omitempty" example:"ok"`
	Seconds   float64 `json:"seconds,omitempty" example:"20"`
	Bytes     int64   `json:"bytes,omitempty" example:"50331648"`
	StartMbps float64 `json:"startMbps,omitempty" example:"19.8"`
	EndMbps   float64 `json:"endMbps,omitempty" example:"19.7"`
	Idle      string  `json:"idle,omitempty" example:"ok"`
	// IdleSeconds is how long the idle connection was left, ReconnectMs how long the tunnel
	// carried nothing after its end here was restarted; -1 when it did not come back.
	IdleSeconds float64 `json:"idleSeconds,omitempty" example:"60"`
	ReconnectMs float64 `json:"reconnectMs,omitempty" example:"1400"`
	Error       string  `json:"error,omitempty" example:""`
}

// HoldRate paces a long flow below what the tunnel carried, so that it lasts the whole time
// within its data budget and any slowing down is the path's.
func HoldRate(measured float64, dur time.Duration, budget int64) float64 {
	rate := 0.7 * measured
	if budget > 0 && dur > 0 {
		rate = min(rate, mbps(budget, dur))
	}
	return round2(max(rate, 0.2))
}

// Sustain keeps one download going at a steady pace and says whether it lasted, was slowed,
// or was cut, and after how much.
func Sustain(ctx context.Context, p BenchPlan, phase func(string)) BenchHold {
	orSilent(phase)(BenchPhaseSustain)
	p = p.withDefaults()
	m := &rateMeter{}
	if p.Carries == ProtoUDP {
		return judgeHold(m, p, udpSustain(ctx, p, m))
	}
	// A slowed flow still has data on its way when its time is up; it is not waited for.
	left := sharedCap(math.MaxInt64)
	err := benchDownload(ctx, p, p.Hold, p.Rate, left, func(n int, at time.Time) {
		if m.add(n, at); at.Sub(m.first) > p.Hold {
			left.Store(0)
		}
	})
	return judgeHold(m, p, err)
}

// benchSlowed is the share of its early rate a flow must keep not to count as slowed.
const benchSlowed = 0.6

func judgeHold(m *rateMeter, p BenchPlan, err error) BenchHold {
	took := m.last.Sub(m.first)
	h := BenchHold{State: BenchHoldOK, Seconds: round1(took.Seconds()), Bytes: m.total}
	if err != nil || took < p.Hold-p.Hold/8 {
		h.State = BenchHoldCut
		if err != nil {
			h.Error = err.Error()
		}
	}
	part := min(p.Hold/4, took)
	const step = 10 * benchSlice
	rates := func(from, to time.Duration) []float64 {
		var v []float64
		for at := from; at+step <= to; at += step {
			v = append(v, m.between(at, at+step))
		}
		return v
	}
	// The start is its best moment, no higher than the pace asked for: a filter may act
	// within the first second. The end is the middle of the last quarter.
	for _, v := range rates(0, part) {
		h.StartMbps = max(h.StartMbps, v)
	}
	h.StartMbps = round2(min(h.StartMbps, p.Rate))
	h.EndMbps = round2(min(median(rates(took-part, took)), p.Rate))
	if h.State == BenchHoldOK && h.EndMbps < benchSlowed*h.StartMbps {
		h.State = BenchHoldSlowed
	}
	return h
}

// udpSustain is the long flow of a tunnel that carries UDP alone: datagrams at a steady
// pace, whose stopping for benchStall is the cut.
func udpSustain(ctx context.Context, p BenchPlan, m *rateMeter) error {
	_, _, err := udpReceive(ctx, p, p.Rate, p.Hold, benchStall, func(n int, at time.Time) { m.add(n, at) })
	if err == nil && m.total > 0 && time.Since(m.last) > benchStall-time.Second && m.last.Sub(m.first) < p.Hold-p.Hold/8 {
		err = fmt.Errorf("datagrams stopped arriving for %s", benchStall)
	}
	return err
}

// KeepIdle opens a connection through the tunnel, leaves it alone, and asks on the same one
// whether it still works, as a chat or an SSH session a user returns to must.
func KeepIdle(ctx context.Context, p BenchPlan) BenchHold {
	h := BenchHold{IdleSeconds: round1(p.Hold.Seconds())}
	dead := func(err error) BenchHold {
		if ctx.Err() == nil {
			h.Idle, h.Error = BenchIdleDead, err.Error()
		}
		return h
	}
	wait := func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(p.Hold):
			return true
		}
	}
	if p.Carries == ProtoUDP {
		c, err := dialUDP(ctx, p.Dial)
		if err != nil {
			return h
		}
		defer c.Close()
		flow := randomFlow()
		if _, _, err := udpAsk(c, udpRequest(p.Key, udpOpEcho, flow, 0, nil), udpOpEcho, time.Second); err != nil || !wait() {
			return h
		}
		if _, _, err := udpAsk(c, udpRequest(p.Key, udpOpEcho, flow, 1, nil), udpOpEcho, 2*time.Second); err != nil {
			return dead(errors.New("a UDP flow left idle got no answer any more"))
		}
		h.Idle = BenchIdleOK
		return h
	}
	c, err := dialBench(ctx, p.Dial, p.Key, benchOpEcho, 0)
	if err != nil {
		return h
	}
	defer c.Close()
	if _, err := benchEcho(c, 0, 5*time.Second); err != nil || !wait() {
		return h
	}
	if _, err := benchEcho(c, 1, 8*time.Second); err != nil {
		return dead(fmt.Errorf("a connection left idle no longer worked: %w", err))
	}
	h.Idle = BenchIdleOK
	return h
}

const (
	reconnectBreak = 12 * time.Second
	reconnectWait  = 40 * time.Second
)

// Reconnect watches the tunnel while the server that drives the test restarts its end, and
// says how long nothing crossed. A tunnel never seen down gives 0.
func Reconnect(ctx context.Context, p BenchPlan, phase func(string)) BenchHold {
	orSilent(phase)(BenchPhaseReconnect)
	crosses := func() bool {
		actx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		if p.Carries == ProtoUDP {
			c, err := dialUDP(actx, p.Dial)
			if err != nil {
				return false
			}
			defer c.Close()
			return udpEchoOnce(c, udpRequest(p.Key, udpOpEcho, randomFlow(), 0, nil), time.Second)
		}
		c, err := dialBench(actx, p.Dial, p.Key, benchOpEcho, 0)
		if err != nil {
			return false
		}
		defer c.Close()
		_, err = benchEcho(c, 0, 1200*time.Millisecond)
		return err == nil
	}
	var down time.Time
	for start := time.Now(); down.IsZero(); time.Sleep(100 * time.Millisecond) {
		if ctx.Err() != nil || time.Since(start) > reconnectBreak {
			return BenchHold{}
		}
		if at := time.Now(); !crosses() {
			down = at
		}
	}
	for ctx.Err() == nil && time.Since(down) < reconnectWait {
		if crosses() {
			return BenchHold{ReconnectMs: math.Round(float64(time.Since(down).Milliseconds()))}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return BenchHold{ReconnectMs: -1}
}
