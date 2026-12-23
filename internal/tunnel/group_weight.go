package tunnel

import (
	"math"
	"time"
)

const (
	// Measured weights move at most weightStep points of 100 in each weighEvery.
	weighEvery = 10 * time.Second
	weightStep = 5.0
	// weightLeast keeps a little on every member that answers, so a link that got better is noticed under load.
	weightLeast = 3.0
	// weightSlack is how far a measured weight drifts before the rules are written for it.
	weightSlack = 2.0
	// weighTraffic is the group's rate, in bytes a second, under which how it spreads says nothing.
	weighTraffic = 250_000
)

// observation is what one member shows now.
type observation struct {
	id        int
	latencyMs float64
	loss      float64
	// bytes is its interface's counter, both ways.
	bytes uint64
}

// gauge is what the weigher remembers of one member.
type gauge struct {
	// base is the latency the path has when nothing queues in it.
	base float64
	// room falls while the member queues or loses under load and grows back slowly.
	room   float64
	weight float64
	bytes  uint64
	rate   float64
	// written is the weight the rules were last given.
	written int
}

// weigher works out what each member of a group is worth from its latency, its loss and the load it
// carries now. It only ever nudges: new connections follow the weights, the old ones stay where they are.
type weigher struct {
	gauges map[int]*gauge
	at     time.Time
}

// weight is a member's share against the others'; one not measured yet counts as an even one.
func (w *weigher) weight(id int) int {
	if g := w.gauges[id]; g != nil && g.written > 0 {
		return g.written
	}
	return int(math.Round(100 / float64(max(len(w.gauges), 1))))
}

// worth is what a path is worth by itself: a short one is better, and loss costs far more than its
// percentage, as it does to a TCP connection.
func (g *gauge) worth(loss float64) float64 {
	return g.room * math.Pow(1-min(loss, 99)/100, 8) / (g.base + 30)
}

func (w *weigher) observe(seen []observation, now time.Time) {
	if len(seen) == 0 {
		return
	}
	if w.gauges == nil {
		w.gauges = map[int]*gauge{}
	}
	elapsed := now.Sub(w.at)
	first := w.at.IsZero()
	fresh := false
	for _, o := range seen {
		if w.gauges[o.id] == nil {
			fresh = true
		}
	}
	if !first && !fresh && elapsed < weighEvery {
		return
	}
	w.at = now
	crowded := map[int]bool{}
	total := 0.0
	for _, o := range seen {
		g := w.gauges[o.id]
		if g == nil {
			g = &gauge{base: o.latencyMs, room: 1, bytes: o.bytes}
			w.gauges[o.id] = g
		}
		// The least seen, let go of slowly, so a route that got longer for good becomes the new base.
		g.base = min(o.latencyMs, g.base*1.01+0.01)
		if o.bytes >= g.bytes && elapsed > 0 && !first {
			g.rate = 0.5*g.rate + 0.5*float64(o.bytes-g.bytes)/elapsed.Seconds()
		}
		g.bytes = o.bytes
		total += g.rate
		queued := o.latencyMs - g.base
		crowded[o.id] = g.rate > weighTraffic/10 && (queued > max(30, g.base/2) || o.loss > 3)
	}
	for id := range w.gauges {
		if !isSeen(seen, id) {
			delete(w.gauges, id)
		}
	}
	everyone := len(crowded) > 0
	for _, c := range crowded {
		everyone = everyone && c
	}
	worth := 0.0
	for _, o := range seen {
		g := w.gauges[o.id]
		switch {
		case crowded[o.id] && !everyone:
			g.room = max(g.room*0.75, 0.01)
		case !crowded[o.id]:
			g.room = min(1, g.room*1.015+0.001)
		}
		worth += g.worth(o.loss)
	}
	wants := map[int]float64{}
	sum := 0.0
	for _, o := range seen {
		g := w.gauges[o.id]
		want := 1 / float64(len(seen))
		if worth > 0 {
			want = g.worth(o.loss) / worth
		}
		// One heavy user can fill a member its share of the users would not: give it fewer new ones.
		if total > weighTraffic && g.weight > 0 {
			carried := max(g.rate/total, 0.01)
			want *= min(max(math.Sqrt(want/carried), 0.67), 1.5)
		}
		wants[o.id] = want
		sum += want
	}
	moved := false
	for _, o := range seen {
		g := w.gauges[o.id]
		want := max(100*wants[o.id]/sum, weightLeast)
		if g.weight == 0 && first {
			g.weight = want
		} else if g.weight == 0 {
			// One that joins a group at work starts small and grows into its share.
			g.weight = weightLeast
		}
		g.weight += min(max(want-g.weight, -weightStep), weightStep)
		moved = moved || math.Abs(g.weight-float64(g.written)) >= weightSlack
	}
	if !moved {
		return
	}
	for _, o := range seen {
		g := w.gauges[o.id]
		g.written = max(1, int(math.Round(g.weight)))
	}
}

func isSeen(seen []observation, id int) bool {
	for _, o := range seen {
		if o.id == id {
			return true
		}
	}
	return false
}

// observations are what the members that answer show now, by the best path of the group's protocols.
func (m *Manager) observations(seats []*seat, protos []string, statuses map[int]TunnelStatus) []observation {
	var out []observation
	for _, s := range seats {
		answers := false
		for _, proto := range protos {
			answers = answers || s.health[proto].raw >= carryDegraded
		}
		if !answers || s.draining {
			continue
		}
		st := statuses[s.ID]
		o := observation{id: s.ID, latencyMs: st.LatencyMs, loss: st.Loss, bytes: st.RxBytes + st.TxBytes}
		for _, p := range st.Paths {
			// A path that answers late or not at all is what its users meet, whatever the best one does.
			if p.State != StateConnecting && p.State != StateDown && (p.LatencyMs > o.latencyMs) {
				o.latencyMs = p.LatencyMs
			}
			if p.State != StateConnecting && p.State != StateDown && p.Loss > o.loss {
				o.loss = p.Loss
			}
		}
		out = append(out, o)
	}
	return out
}
