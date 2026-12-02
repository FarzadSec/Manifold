package service

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// The relay overview charts the last five minutes finely and the last hour coarsely, from memory.
const (
	tunnelHistoryFineStep    = 3 * time.Second
	tunnelHistoryFineSize    = 100
	tunnelHistoryCoarseStep  = 30 * time.Second
	tunnelHistoryCoarseSize  = 120
	tunnelHistoryChangesSize = 100

	TunnelHistorySpanRecent = "5m"
	TunnelHistorySpanHour   = "1h"
)

// TunnelHistorySample is every tunnel end's status at one moment, whole but for the paths' echo
// windows, so a field added to the status reaches the charts with no change here.
type TunnelHistorySample struct {
	T        int64                 `json:"t" example:"1763300000000"`
	Statuses []tunnel.TunnelStatus `json:"statuses"`
}

// TunnelStateChange is one tunnel end going from one state to another.
type TunnelStateChange struct {
	T    int64  `json:"t" example:"1763300000000"`
	ID   int    `json:"id" example:"1"`
	From string `json:"from" example:"up"`
	To   string `json:"to" example:"down"`
}

// TunnelHistory is the samples of one span, Step seconds apart, and the latest state changes.
type TunnelHistory struct {
	Step    int                   `json:"step" example:"3"`
	Samples []TunnelHistorySample `json:"samples"`
	Changes []TunnelStateChange   `json:"changes"`
}

type ring[T any] struct {
	buf  []T
	next int
	full bool
}

func newRing[T any](size int) ring[T] { return ring[T]{buf: make([]T, size)} }

func (r *ring[T]) push(v T) {
	r.buf[r.next] = v
	r.next = (r.next + 1) % len(r.buf)
	if r.next == 0 {
		r.full = true
	}
}

func (r *ring[T]) items() []T {
	if !r.full {
		return slices.Clone(r.buf[:r.next])
	}
	return append(slices.Clone(r.buf[r.next:]), r.buf[:r.next]...)
}

type tunnelHistory struct {
	mu         sync.Mutex
	fine       ring[TunnelHistorySample]
	coarse     ring[TunnelHistorySample]
	changes    ring[TunnelStateChange]
	lastCoarse int64
	lastState  map[int]string
}

func newTunnelHistory() *tunnelHistory {
	return &tunnelHistory{
		fine:      newRing[TunnelHistorySample](tunnelHistoryFineSize),
		coarse:    newRing[TunnelHistorySample](tunnelHistoryCoarseSize),
		changes:   newRing[TunnelStateChange](tunnelHistoryChangesSize),
		lastState: map[int]string{},
	}
}

var tunnelStatusHistory = newTunnelHistory()

func (h *tunnelHistory) record(now time.Time, statuses []tunnel.TunnelStatus) {
	statuses = slices.Clone(statuses)
	for i := range statuses {
		statuses[i].Paths = pathReadings(statuses[i].Paths)
	}
	slices.SortFunc(statuses, func(a, b tunnel.TunnelStatus) int { return a.ID - b.ID })
	sample := TunnelHistorySample{T: now.UnixMilli(), Statuses: statuses}

	h.mu.Lock()
	defer h.mu.Unlock()
	h.fine.push(sample)
	if h.lastCoarse == 0 || sample.T-h.lastCoarse >= tunnelHistoryCoarseStep.Milliseconds() {
		h.coarse.push(sample)
		h.lastCoarse = sample.T
	}
	seen := make(map[int]string, len(statuses))
	for _, st := range statuses {
		seen[st.ID] = st.State
		prev, known := h.lastState[st.ID]
		if !known || prev == st.State {
			continue
		}
		at := st.Since
		if at <= 0 {
			at = sample.T
		}
		h.changes.push(TunnelStateChange{T: at, ID: st.ID, From: prev, To: st.State})
	}
	h.lastState = seen
}

// pathReadings keeps each path's state, latency and loss but not its echo window, which every
// sample would otherwise repeat; Samples stays an empty list so the JSON matches its schema.
func pathReadings(paths []tunnel.PathStatus) []tunnel.PathStatus {
	if paths == nil {
		return nil
	}
	out := make([]tunnel.PathStatus, len(paths))
	for i, p := range paths {
		p.Samples = []float64{}
		out[i] = p
	}
	return out
}

func (h *tunnelHistory) read(span string) (TunnelHistory, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := TunnelHistory{Changes: h.changes.items()}
	switch span {
	case "", TunnelHistorySpanRecent:
		out.Step = int(tunnelHistoryFineStep / time.Second)
		out.Samples = h.fine.items()
	case TunnelHistorySpanHour:
		out.Step = int(tunnelHistoryCoarseStep / time.Second)
		out.Samples = h.coarse.items()
		// The hour ends now, not at the last coarse sample up to 30 s ago.
		if fine := h.fine.items(); len(fine) > 0 && len(out.Samples) > 0 && fine[len(fine)-1].T > out.Samples[len(out.Samples)-1].T {
			out.Samples = append(out.Samples, fine[len(fine)-1])
		}
	default:
		return TunnelHistory{}, fmt.Errorf("tunnel history: span %q is not %s or %s", span, TunnelHistorySpanRecent, TunnelHistorySpanHour)
	}
	return out, nil
}

// History returns the tunnel ends' statuses over span (5m or 1h) and their latest state changes.
func (s *TunnelService) History(span string) (TunnelHistory, error) {
	return tunnelStatusHistory.read(span)
}

// SampleTunnelHistory records every tunnel end's status each interval until ctx ends.
func SampleTunnelHistory(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		tunnelStatusHistory.record(time.Now(), tunnelManager().Statuses())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// TunnelHistoryInterval is how often SampleTunnelHistory should run.
const TunnelHistoryInterval = tunnelHistoryFineStep
