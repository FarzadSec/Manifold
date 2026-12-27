package seats

import (
	"slices"
	"time"
)

// Plan is what the master tells one server: its accounts' seats on the other servers, and its own seats to cut.
type Plan struct {
	Elsewhere map[string]int `json:"elsewhere"`
	Cut       []string       `json:"cut,omitempty"`
	// End are those of the cut whose device has connected again elsewhere: they must not come back.
	End []string `json:"end,omitempty"`
	// Devices are the devices behind those seats, where a protocol tells: one that moves here needs no second seat.
	Devices map[string][]string `json:"devices,omitempty"`
	// Contested are accounts another server has a connection waiting for: their devices here are asked for a sign of life.
	Contested []string `json:"contested,omitempty"`
	// Proven counts the seats elsewhere heard since this server's newest claim.
	Proven map[string]int `json:"proven,omitempty"`
	// Report asks for a Report; a master without it reads the seats alone.
	Report bool `json:"report,omitempty"`
	// SignedOut are those of the browsers last reported whose device is no longer signed in.
	SignedOut map[string][]string `json:"signedOut,omitempty"`
}

// Report is what one server tells the master.
type Report struct {
	Seats []Seat `json:"seats"`
	// Claims are the accounts a connection here wants a full seat of, by how long ago in milliseconds.
	Claims map[string]int64 `json:"claims,omitempty"`
	// Browsers are the browsers that lately used a login of the master's here, by account and device tag.
	Browsers map[string][]string `json:"browsers,omitempty"`
}

// Follow applies the master's plan: what it says of the other servers, and the seats to cut here.
func (l *Ledger) Follow(p Plan, until time.Time) {
	l.SetPlan(p, until)
	for _, id := range p.End {
		l.End(id)
	}
	l.Cut(p.Cut)
}

// SetPlan replaces what the master says of its other servers. Past until it no longer counts,
// so a server cut off from its master counts its own seats.
func (l *Ledger) SetPlan(p Plan, until time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.plan, l.planUntil = p, until
	now := l.now()
	for _, account := range p.Contested {
		c := l.contests[account]
		if c == nil {
			c = &contest{since: now, remote: true}
			l.contests[account] = c
		}
		c.last = now
	}
	if len(p.Contested) > 0 {
		l.wakeLocked()
	}
}

// elsewhereLocked counts the account's seats on the other servers, without those of device.
func (l *Ledger) elsewhereLocked(account, device string) int {
	if !l.now().Before(l.planUntil) {
		return 0
	}
	n := l.plan.Elsewhere[account]
	if device != "" {
		for _, d := range l.plan.Devices[account] {
			if d == device {
				n--
			}
		}
	}
	return max(n, 0)
}

// Report returns every live seat with its age, and the accounts whose seats something here waits for.
func (l *Ledger) Report() Report {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	r := Report{Seats: []Seat{}}
	for account := range l.byAccount {
		for _, e := range l.liveLocked(account) {
			r.Seats = append(r.Seats, l.reportLocked(e, now))
		}
	}
	slices.SortFunc(r.Seats, Compare)
	claim := func(account string, at time.Time) {
		if r.Claims == nil {
			r.Claims = map[string]int64{}
		}
		r.Claims[account] = now.Sub(at).Milliseconds()
	}
	for account, c := range l.contests {
		if !c.remote {
			claim(account, c.last)
		}
	}
	// Waiting logins are in order, so an account's newest is the one that counts.
	for _, w := range l.waiting {
		claim(w.hold.Account, w.since)
	}
	return r
}

func (l *Ledger) reportLocked(e *entry, now time.Time) Seat {
	s := e.seat
	// Never zero: a server too old to send an age is told apart by that.
	s.AgeMs = max(now.Sub(s.Since).Milliseconds(), 1)
	s.SilentMs = now.Sub(e.sure).Milliseconds()
	s.Dead = l.deadLocked(e, now)
	return s
}

// OnClockOf sets each seat's start by the reader's clock, from its age in the report: two
// servers' clocks may differ by more than two logins do.
func OnClockOf(now time.Time, held []Seat) []Seat {
	out := slices.Clone(held)
	for i := range out {
		if out[i].AgeMs > 0 {
			out[i].Since = now.Add(-time.Duration(out[i].AgeMs) * time.Millisecond)
		}
	}
	return out
}

// Coordinate works out each server's plan from all reports. An account over its lowest limit
// loses the seats of devices gone or connected again since first, then its newest.
func Coordinate(servers map[string]Report) map[string]Plan {
	type held struct {
		server string
		seat   Seat
		gone   bool
		// moved is set on a connection whose device has a newer one.
		moved bool
	}
	byAccount := map[string][]held{}
	for server, r := range servers {
		for _, s := range r.Seats {
			byAccount[s.Account] = append(byAccount[s.Account], held{server: server, seat: s, gone: s.Dead})
		}
	}
	plans := make(map[string]Plan, len(servers))
	for server := range servers {
		plans[server] = Plan{Elsewhere: map[string]int{}, Report: true}
	}
	for account, all := range byAccount {
		limit := 0
		for _, h := range all {
			if h.seat.Limit > 0 && (limit == 0 || h.seat.Limit < limit) {
				limit = h.seat.Limit
			}
		}
		if limit == 0 {
			continue
		}
		slices.SortFunc(all, func(a, b held) int { return Compare(a.seat, b.seat) })
		newest := map[string]int{}
		for i, h := range all {
			if h.seat.Device != "" {
				if older, again := newest[h.seat.Device]; again {
					all[older].gone, all[older].moved = true, true
				}
				newest[h.seat.Device] = i
			}
		}
		slices.SortStableFunc(all, func(a, b held) int { return compareBool(a.gone, b.gone) })
		for i, h := range all {
			if i >= limit {
				p := plans[h.server]
				p.Cut = append(p.Cut, h.seat.ID)
				if h.moved {
					p.End = append(p.End, h.seat.ID)
				}
				plans[h.server] = p
				continue
			}
			if h.gone {
				continue
			}
			for server, p := range plans {
				if server == h.server {
					continue
				}
				p.Elsewhere[account]++
				if h.seat.Device != "" {
					if p.Devices == nil {
						p.Devices = map[string][]string{}
					}
					p.Devices[account] = append(p.Devices[account], h.seat.Device)
				}
				if ago, claimed := servers[server].Claims[account]; claimed && h.seat.SilentMs < ago-inFlight.Milliseconds() {
					if p.Proven == nil {
						p.Proven = map[string]int{}
					}
					p.Proven[account]++
				}
				plans[server] = p
			}
		}
	}
	for claimant, r := range servers {
		for account := range r.Claims {
			for server, p := range plans {
				if server != claimant && !slices.Contains(p.Contested, account) {
					p.Contested = append(p.Contested, account)
					plans[server] = p
				}
			}
		}
	}
	for server, p := range plans {
		slices.Sort(p.Cut)
		slices.Sort(p.End)
		slices.Sort(p.Contested)
		plans[server] = p
	}
	return plans
}
