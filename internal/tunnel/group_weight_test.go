package tunnel

import (
	"math"
	"testing"
	"time"
)

// simLink is a tunnel with a capacity: over it, packets queue and are lost, as on a real one.
type simLink struct {
	id       int
	mbit     float64
	base     float64
	loss     float64
	load     float64
	queued   float64
	bytes    uint64
	overload time.Duration
}

func (l *simLink) step(offered, dt float64) {
	// Connections live about a minute, so a member's load follows its share of new ones slowly.
	l.load += (offered - l.load) * dt / 60
	if l.load > l.mbit {
		l.queued = min(l.queued+(l.load-l.mbit)/l.mbit*1000*dt, 400)
		l.overload += time.Duration(dt * float64(time.Second))
	} else {
		l.queued = max(0, l.queued-(l.mbit-l.load)/l.mbit*1000*dt)
	}
	l.bytes += uint64(min(l.load, l.mbit) / 8 * 1e6 * dt)
}

func (l *simLink) seen() observation {
	loss := l.loss
	if l.load > l.mbit && l.queued >= 400 {
		loss += 100 * (l.load - l.mbit) / l.load
	}
	return observation{id: l.id, latencyMs: l.base + l.queued, loss: loss, bytes: l.bytes}
}

// simulate offers mbit to the links by their weights for a while and returns the weigher, and how far
// the first link's share swung over the last third.
func simulate(links []*simLink, mbit float64, whole time.Duration) (w weigher, low, high float64) {
	low, high = 100, 0
	start := time.Unix(1_700_000_000, 0)
	for at := time.Duration(0); at < whole; at += time.Second {
		var seen []observation
		total := 0
		for _, l := range links {
			total += w.weight(l.id)
		}
		for _, l := range links {
			l.step(mbit*float64(w.weight(l.id))/float64(total), 1)
			seen = append(seen, l.seen())
		}
		if at%(3*time.Second) == 0 {
			w.observe(seen, start.Add(at))
		}
		if at > whole*2/3 {
			share := 100 * float64(w.weight(links[0].id)) / float64(total)
			low, high = min(low, share), max(high, share)
		}
	}
	return w, low, high
}

// A 1 Gbit link and a 20 Mbit one got the same share: half of everyone crossed the full one.
func TestMeasuredWeightsKeepASmallLinkFromFilling(t *testing.T) {
	big, small := &simLink{id: 1, mbit: 1000, base: 40}, &simLink{id: 2, mbit: 20, base: 40}
	_, low, high := simulate([]*simLink{big, small}, 200, 30*time.Minute)
	if low < 85 {
		t.Errorf("the big link's share fell to %.0f %% at 200 Mbit on 1000 and 20", low)
	}
	if high-low > 12 {
		t.Errorf("the shares swing between %.0f and %.0f %%", low, high)
	}
	if small.load > 25 {
		t.Errorf("the small link of 20 Mbit is offered %.0f after half an hour", small.load)
	}
	t.Logf("the big link takes %.0f to %.0f %%; the small one is over its capacity for %s of the 30 minutes, at even shares for all of them", low, high, small.overload)
}

func TestMeasuredWeightsLeaveTwoGoodLinksEven(t *testing.T) {
	_, low, high := simulate([]*simLink{{id: 1, mbit: 500, base: 40}, {id: 2, mbit: 500, base: 42}}, 300, 20*time.Minute)
	if low < 44 || high > 56 {
		t.Fatalf("two like links share %.0f to %.0f %%, want about half each", low, high)
	}
}

func TestMeasuredWeightsPreferTheShortAndCleanPath(t *testing.T) {
	w, _, _ := simulate([]*simLink{{id: 1, mbit: 500, base: 40}, {id: 2, mbit: 500, base: 180}}, 100, 10*time.Minute)
	if a, b := w.weight(1), w.weight(2); a < 2*b/1 || b < 10 {
		t.Errorf("40 ms against 180 ms weighs %d to %d", a, b)
	}
	w, _, _ = simulate([]*simLink{{id: 1, mbit: 500, base: 40}, {id: 2, mbit: 500, base: 40, loss: 8}}, 100, 10*time.Minute)
	if a, b := w.weight(1), w.weight(2); a < 3*b/2 {
		t.Errorf("a clean path against one that loses 8 %% weighs %d to %d", a, b)
	}
}

// Every step is small, so a glitch of one measurement does not move everyone's new connections.
func TestMeasuredWeightsMoveGently(t *testing.T) {
	var w weigher
	at := time.Unix(1_700_000_000, 0)
	look := func(lat2 float64) (int, int) {
		at = at.Add(weighEvery)
		w.observe([]observation{{id: 1, latencyMs: 40}, {id: 2, latencyMs: lat2}}, at)
		return w.weight(1), w.weight(2)
	}
	a, b := look(40)
	if a != 50 || b != 50 {
		t.Fatalf("two like paths start at %d and %d", a, b)
	}
	w.gauges[2].base = 700
	for range 5 {
		na, nb := look(700)
		if math.Abs(float64(na-a)) > weightStep+1 || math.Abs(float64(nb-b)) > weightStep+1 {
			t.Fatalf("weights went from %d and %d to %d and %d in one step", a, b, na, nb)
		}
		a, b = na, nb
	}
	if b > 30 {
		t.Fatalf("a path of 700 ms still weighs %d after five steps", b)
	}
	// One that joins at work starts small instead of taking a third at once.
	at = at.Add(weighEvery)
	w.observe([]observation{{id: 1, latencyMs: 40}, {id: 2, latencyMs: 700}, {id: 3, latencyMs: 40}}, at)
	if c := w.weight(3); c > int(weightLeast+weightStep) {
		t.Fatalf("a tunnel that just joined weighs %d", c)
	}
}
