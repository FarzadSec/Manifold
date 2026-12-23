// Package upkeep paces the restarts of servers that do not stay up, and remembers
// why each one is down so the panel can tell its admin.
package upkeep

import (
	"slices"
	"sync"
	"time"
)

const (
	firstDelay = 10 * time.Second
	maxDelay   = time.Minute
	// settled is how long a server must stay up before its earlier failures are forgotten.
	settled = time.Minute
)

// Failure says why an inbound's server is down, or has only just come back.
type Failure struct {
	InboundID int
	Reason    string
	Attempts  int
	Since     time.Time
	NextTry   time.Time
}

type entry struct {
	Failure
	fingerprint string
	startedAt   time.Time
}

// Tracker follows the servers of one engine, by inbound id.
type Tracker struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[int]*entry
}

// New returns a Tracker that knows of no failure.
func New() *Tracker {
	return &Tracker{now: time.Now, entries: map[int]*entry{}}
}

// delayAfter is the wait before the next start: none after a first failure, which a restart mends most often.
func delayAfter(attempts int) time.Duration {
	if attempts <= 1 {
		return 0
	}
	delay := firstDelay
	for range attempts - 2 {
		if delay *= 2; delay >= maxDelay {
			return maxDelay
		}
	}
	return delay
}

// Due reports whether the server may be started now; settings that did not fail yet always may.
func (t *Tracker) Due(id int, fingerprint string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entries[id]
	return e == nil || e.fingerprint != fingerprint || !t.now().Before(e.NextTry)
}

// Failed records that the server did not start, or stopped by itself.
func (t *Tracker) Failed(id int, fingerprint string, reason error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	e := t.entries[id]
	if e == nil || e.fingerprint != fingerprint || e.stable(now) {
		e = &entry{Failure: Failure{InboundID: id, Since: now}, fingerprint: fingerprint}
		t.entries[id] = e
	}
	e.Attempts++
	e.Reason = reason.Error()
	e.NextTry = now.Add(delayAfter(e.Attempts))
	e.startedAt = time.Time{}
}

// Started records that the server is up.
func (t *Tracker) Started(id int, fingerprint string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e := t.entries[id]; e != nil {
		if e.fingerprint != fingerprint {
			delete(t.entries, id)
			return
		}
		e.startedAt = t.now()
	}
}

// Forget drops what is known about an inbound that no longer runs here.
func (t *Tracker) Forget(id int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, id)
}

func (e *entry) stable(now time.Time) bool {
	return !e.startedAt.IsZero() && now.Sub(e.startedAt) >= settled
}

// Failures lists the servers that are down or have not stayed up long enough since, by inbound id.
func (t *Tracker) Failures() []Failure {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	var out []Failure
	for _, e := range t.entries {
		if !e.stable(now) {
			out = append(out, e.Failure)
		}
	}
	slices.SortFunc(out, func(a, b Failure) int { return a.InboundID - b.InboundID })
	return out
}
