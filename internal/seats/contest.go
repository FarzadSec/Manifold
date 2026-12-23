package seats

import (
	"context"
	"errors"
	"net"
	"slices"
	"syscall"
	"time"
)

const (
	// silence proves a device gone that speaks every ten seconds unasked: a report every five
	// seconds and one lost packet still leave a living one heard within it.
	silence = 25 * time.Second
	// unanswered proves it from a question: two answers of WireGuard's own, the slowest, fit in it.
	unanswered = 22 * time.Second
	// stoppedAnswering is for a device that was heard during the contest and then fell quiet.
	stoppedAnswering = 36 * time.Second
	// unprompt is for a device whose system answered a question at once before: every one of a
	// dozen lost in a row is more than a phone changing networks.
	unprompt = 12 * time.Second
	// unfinished is past any login that will still become a session.
	unfinished = 12 * time.Second
	// inFlight is what a device that just left may still have had on its way.
	inFlight = 500 * time.Millisecond
	// A contest outlives its last claim by this much, so a device that dials again finds it further on.
	contestTTL = 40 * time.Second
	// A device that keeps knocking after it was refused is refused again no more often than this.
	refuseAgain = time.Minute

	judgeEvery = 500 * time.Millisecond
	lookEvery  = time.Second
	// A device not heard since the contest began is asked this often, one that was heard only when it falls quiet.
	askAgain, askQuiet, quietFor = time.Second, 10 * time.Second, 10 * time.Second
)

// contest is an account whose seats were full when another connection wanted one: its devices
// are asked for a sign of life, since a seat may belong to one that is gone.
type contest struct {
	since, last time.Time
	// remote is set when the claim was made on another server.
	remote bool
}

// waiter is a login held back until the contest over its account is settled, or, with nothing
// to decide, a device that only knocked and is refused in the log alone.
type waiter struct {
	hold    Hold
	limit   int
	pending time.Duration
	since   time.Time
	until   time.Time
	reason  string
	decide  func(granted bool)
}

func (l *Ledger) contestLocked(account string) {
	now := l.now()
	c := l.contests[account]
	if c == nil {
		c = &contest{since: now}
		l.contests[account] = c
	}
	c.last, c.remote = now, false
	l.wakeLocked()
}

func (l *Ledger) wakeLocked() {
	if l.auto && !l.judging {
		l.judging = true
		go func() {
			for l.Judge() {
				time.Sleep(judgeEvery)
			}
		}()
	}
}

// Claim says a device wants a seat of an account whose seats are full, for a protocol that has
// no login to hold back. h.ID may name the very seat it is after. The refusal is logged once
// the devices in its way are heard.
func (l *Ledger) Claim(h Hold, limit int, reason string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.contestLocked(h.Account)
	known := slices.ContainsFunc(l.waiting, func(w *waiter) bool {
		return w.decide == nil && w.hold.ID == h.ID && w.reason == reason
	}) || slices.ContainsFunc(l.refusals, func(r Refusal) bool {
		return r.Account == h.Account && r.Protocol == h.Protocol && r.Inbound == h.Inbound && r.Reason == reason && now.Sub(r.Last) < refuseAgain
	})
	if !known {
		l.waiting = append(l.waiting, &waiter{hold: h, limit: limit, since: now, until: now.Add(contestTTL), reason: reason})
	}
}

// deadLocked reports whether the seat's device is gone: a login that never finished, one that
// speaks unasked and stopped, or one that was asked and did not answer.
func (l *Ledger) deadLocked(e *entry, now time.Time) bool {
	if e.seat.Pending {
		return now.Sub(e.seat.Since) >= unfinished
	}
	quiet := now.Sub(e.heard)
	c := l.contests[e.seat.Account]
	asked := c != nil && now.Sub(c.since) >= unanswered
	switch {
	case e.speaks && quiet >= silence:
		return true
	case e.prompt && !e.unanswered.IsZero() && now.Sub(e.unanswered) >= unprompt:
		return true
	case !asked:
		return false
	case e.sure.After(c.since.Add(inFlight)):
		return quiet >= stoppedAnswering
	}
	return quiet >= unanswered
}

// Request is Take for a login that can wait: while the account's seats are full, their devices
// are asked for a sign of life for up to patience. decide is called once, without a lock held.
func (l *Ledger) Request(h Hold, limit int, pending, patience time.Duration, decide func(granted bool)) {
	l.mu.Lock()
	ok, cut := l.admitLocked(h, limit, pending)
	if !ok {
		now := l.now()
		l.contestLocked(h.Account)
		l.waiting = append(l.waiting, &waiter{hold: h, limit: limit, pending: pending, since: now, until: now.Add(patience), reason: ReasonUserLimit, decide: decide})
	}
	l.mu.Unlock()
	if ok {
		replace(cut, h)
		decide(true)
	}
}

// Judge settles what can be settled of the logins waiting, asks the contested seats' devices
// for a sign of life, and reports whether anything is left to follow.
func (l *Ledger) Judge() bool {
	l.mu.Lock()
	now := l.now()
	var after []func()
	waiting := l.waiting
	l.waiting = nil
	for _, w := range waiting {
		if w.decide == nil {
			switch {
			case w.reason == ReasonUserLimit && l.byID[w.hold.ID] != nil:
				// The device that knocked has its seat by now.
			case l.provenLocked(w, now):
				l.refuseLocked(w.refusal())
			case now.Before(w.until):
				l.waiting = append(l.waiting, w)
			}
			continue
		}
		ok, cut := l.admitLocked(w.hold, w.limit, w.pending)
		switch {
		case ok:
			after = append(after, func() {
				replace(cut, w.hold)
				w.decide(true)
			})
		case l.provenLocked(w, now) || !now.Before(w.until):
			l.refuseLocked(w.refusal())
			after = append(after, func() { w.decide(false) })
		default:
			l.waiting = append(l.waiting, w)
			l.contestLocked(w.hold.Account)
		}
	}
	after = append(after, l.questionsLocked(now)...)
	for account, c := range l.contests {
		if now.Sub(c.last) > contestTTL {
			delete(l.contests, account)
		}
	}
	more := len(l.waiting) > 0 || len(l.contests) > 0
	if !more {
		l.judging = false
	}
	l.mu.Unlock()
	for _, f := range after {
		f()
	}
	return more
}

func (w *waiter) refusal() Refusal {
	return Refusal{Account: w.hold.Account, Protocol: w.hold.Protocol, Inbound: w.hold.Inbound, Remote: w.hold.Remote, Reason: w.reason}
}

// provenLocked reports whether the seats in w's way were all heard since it asked.
func (l *Ledger) provenLocked(w *waiter, now time.Time) bool {
	if e := l.byID[w.hold.ID]; e != nil {
		return e.sure.After(w.since.Add(inFlight))
	}
	proven := 0
	if now.Before(l.planUntil) {
		proven = l.plan.Proven[w.hold.Account]
	}
	for _, e := range l.liveLocked(w.hold.Account) {
		if !e.seat.Pending && e.sure.After(w.since.Add(inFlight)) {
			proven++
		}
	}
	return proven >= w.limit
}

// questionsLocked reads the counters of every contested seat and puts the question to its
// device, in that order: what came before the first reading is no answer.
func (l *Ledger) questionsLocked(now time.Time) []func() {
	var out []func()
	newest := map[string]time.Time{}
	for _, w := range l.waiting {
		newest[w.hold.Account] = w.since
	}
	for account, c := range l.contests {
		// Each login wants an answer of its own, also in a contest that has gone on for a while.
		since := c.since
		if at, waits := newest[account]; waits {
			since = at
		}
		for _, e := range l.byAccount[account] {
			if e.seat.Pending || l.deadLocked(e, now) {
				continue
			}
			first := e.looked.Before(since)
			if e.look != nil && (first || now.Sub(e.looked) >= lookEvery) {
				e.looked = now
				out = append(out, e.look)
				if first {
					continue
				}
			}
			every := askAgain
			// A device that used to answer at once and just did not is asked again and again.
			if e.sure.After(since.Add(inFlight)) && (!e.prompt || e.unanswered.IsZero()) {
				every = askQuiet
				if now.Sub(e.heard) < quietFor {
					continue
				}
			}
			if address := e.seat.Address; address != "" && now.Sub(e.asked) >= every {
				e.asked = now
				if e.unanswered.IsZero() {
					e.unanswered = now
				}
				id := e.seat.ID
				out = append(out, func() { l.question(id, address) })
			}
		}
	}
	return out
}

// question asks a seat's device for a sign of life and takes note of an answer.
func (l *Ledger) question(id, address string) {
	put := func() {
		at := l.now()
		if l.ask(address) {
			l.answered(id, at)
		}
	}
	if l.auto {
		go put()
	} else {
		put()
	}
}

func (l *Ledger) answered(id string, askedAt time.Time) {
	l.mu.Lock()
	if e := l.byID[id]; e != nil {
		e.prompt = true
	}
	l.mu.Unlock()
	l.Heard(id, askedAt)
}

// greet asks a device that just connected, to learn whether its system answers at once.
func (l *Ledger) greet(id, address string) {
	for range 3 {
		time.Sleep(answerWithin)
		if at := l.now(); l.ask(address) {
			l.answered(id, at)
			return
		}
	}
}

const answerWithin = 3 * time.Second

// Ask sends a byte to the discard port at a tunnel address and reports whether the device's
// system said that the port is closed, as most do. WireGuard itself answers any data within
// ten seconds, whatever the system does; that shows in the peer's counters.
func Ask(address string) bool {
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(context.Background(), "udp", net.JoinHostPort(address, "9"))
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(answerWithin))
	if _, err := conn.Write([]byte{0}); err != nil {
		return false
	}
	_, err = conn.Read(make([]byte, 1))
	return err == nil || errors.Is(err, syscall.ECONNREFUSED)
}
