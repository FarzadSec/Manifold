package seats

import (
	"net"
	"time"
)

const (
	// silence proves a device gone that speaks every ten seconds unasked: a report every five
	// seconds and one lost packet still leave a living one heard within it.
	silence = 25 * time.Second
	// unanswered proves it from a question: two answers of WireGuard's own, the slowest, fit in it.
	unanswered = 22 * time.Second
	// stoppedAnswering is for a device that was heard during the contest and then fell quiet.
	stoppedAnswering = 30 * time.Second
	// unfinished is past any login that will still become a session.
	unfinished = 12 * time.Second
	// inFlight is what a device that just left may still have had on its way.
	inFlight = 500 * time.Millisecond
	// A contest outlives its last claim by this much, so a device that dials again finds it further on.
	contestTTL = 40 * time.Second

	judgeEvery = 500 * time.Millisecond
	lookEvery  = time.Second
	// A device not heard since the contest began is asked this often, one that was heard only when it falls quiet.
	askAgain, askQuiet, quietFor = time.Second, 5 * time.Second, 4 * time.Second
)

// contest is an account whose seats were full when another connection wanted one: its devices
// are asked for a sign of life, since a seat may belong to one that is gone.
type contest struct {
	since, last time.Time
	// remote is set when the claim was made on another server.
	remote bool
}

// waiter is a login held back until the contest over its account is settled.
type waiter struct {
	hold    Hold
	limit   int
	pending time.Duration
	since   time.Time
	until   time.Time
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

// Claim says a connection wants a seat of an account whose seats are full, for a protocol without a login.
func (l *Ledger) Claim(account string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.contestLocked(account)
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
		l.waiting = append(l.waiting, &waiter{hold: h, limit: limit, pending: pending, since: now, until: now.Add(patience), decide: decide})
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
		ok, cut := l.admitLocked(w.hold, w.limit, w.pending)
		switch {
		case ok:
			after = append(after, func() {
				replace(cut, w.hold)
				w.decide(true)
			})
		case l.provenLocked(w, now) || !now.Before(w.until):
			l.refuseLocked(Refusal{Account: w.hold.Account, Protocol: w.hold.Protocol, Inbound: w.hold.Inbound, Remote: w.hold.Remote, Reason: ReasonUserLimit})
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

// provenLocked reports whether the seats in w's way were all heard since it asked.
func (l *Ledger) provenLocked(w *waiter, now time.Time) bool {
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
			if e.sure.After(since.Add(inFlight)) {
				every = askQuiet
				if now.Sub(e.heard) < quietFor {
					continue
				}
			}
			if address := e.seat.Address; address != "" && now.Sub(e.asked) >= every {
				e.asked = now
				out = append(out, func() { l.ask(address) })
			}
		}
	}
	return out
}

// askDevice sends a byte to the discard port at a tunnel address. Most systems answer that the
// port is closed; WireGuard itself answers any data within ten seconds, whatever the system does.
func askDevice(address string) {
	conn, err := net.DialTimeout("udp", net.JoinHostPort(address, "9"), time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = conn.Write([]byte{0})
}
