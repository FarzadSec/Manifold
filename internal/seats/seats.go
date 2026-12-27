// Package seats counts each account's connections on this server across OpenVPN, L2TP, WireGuard
// and the browser proxy, so one user limit holds over every protocol and inbound at once.
package seats

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Seat is one connection an account holds, as the panel lists it.
type Seat struct {
	ID       string    `json:"id"`
	Account  string    `json:"account"`
	Protocol string    `json:"protocol"`
	Inbound  int       `json:"inbound"`
	Address  string    `json:"address,omitempty"`
	Since    time.Time `json:"since"`
	Limit    int       `json:"limit,omitempty"`
	// Pending is a login still on its way to a session; it lapses unless confirmed.
	Pending bool `json:"pending,omitempty"`
	// Device tells the account's devices apart, where the protocol says which one it is.
	Device string `json:"device,omitempty"`
	// Remote is the public address the connection came from, a relay's behind a tunnel.
	Remote string `json:"remote,omitempty"`
	// AgeMs and SilentMs count from the moment of a report, so servers need no common clock.
	AgeMs    int64 `json:"ageMs,omitempty"`
	SilentMs int64 `json:"silentMs,omitempty"`
	// Dead is set in a report on a connection its server takes for gone.
	Dead bool `json:"dead,omitempty"`
}

// Hold is what an engine asks a seat for.
type Hold struct {
	ID       string
	Account  string
	Protocol string
	Inbound  int
	Device   string
	Remote   string
	// Speaks says a living device is heard every ten seconds without being asked.
	Speaks bool
	// Look has the engine read the connection's counters now and report to Heard; nil when it does so unasked.
	Look func()
	// Kick cuts the connection and lets the device try again; nil when it cannot be cut.
	Kick func()
	// End cuts it for good, at an admin's word; without it Kick does.
	End func()
	// Moved cuts it because the same device connected anew, here or elsewhere; without it End does.
	Moved func()
}

type entry struct {
	seat   Seat
	lapse  time.Time
	speaks bool
	look   func()
	kick   func()
	end    func()
	moved  func()
	// The device's last sign of life came between sure and heard, two readings of its counters.
	sure, heard time.Time
	// spoke is set by the first sign of life after settled, when the seat was given or confirmed.
	settled time.Time
	spoke   bool
	// When the ledger last had the counters read, and last put a question to the device.
	looked, asked time.Time
	// prompt is set once the device's system answered a question right away.
	prompt, greeted bool
	// unanswered is when the first question since its last sign of life was put.
	unanswered time.Time
}

// Ledger is first come, first served: a connection is refused while the account's
// living others fill its limit, and a lowered limit cuts the newest.
type Ledger struct {
	mu        sync.Mutex
	now       func() time.Time
	byID      map[string]*entry
	byAccount map[string]map[string]*entry
	// plan is what the master says of its other servers, trusted until planUntil.
	plan       Plan
	planUntil  time.Time
	departures []Departure

	contests map[string]*contest
	waiting  []*waiter
	refusals refusalLog
	// ask sends a tunnel address something its device answers; judging runs only on the panel's own ledger.
	ask     func(address string) (answered bool)
	auto    bool
	judging bool
}

// New returns a ledger for tests: contests move only when Judge is called.
func New(now func() time.Time) *Ledger {
	return &Ledger{
		now: now, byID: map[string]*entry{}, byAccount: map[string]map[string]*entry{},
		contests: map[string]*contest{}, ask: func(string) bool { return false },
	}
}

func newLocal() *Ledger {
	l := New(time.Now)
	l.ask, l.auto = Ask, true
	return l
}

func (l *Ledger) putLocked(e *entry) {
	l.byID[e.seat.ID] = e
	if l.byAccount[e.seat.Account] == nil {
		l.byAccount[e.seat.Account] = map[string]*entry{}
	}
	l.byAccount[e.seat.Account][e.seat.ID] = e
}

func (l *Ledger) dropLocked(id string) *entry {
	e := l.byID[id]
	if e == nil {
		return nil
	}
	delete(l.byID, id)
	if held := l.byAccount[e.seat.Account]; held != nil {
		delete(held, id)
		if len(held) == 0 {
			delete(l.byAccount, e.seat.Account)
		}
	}
	return e
}

func (e *entry) lapsed(now time.Time) bool { return !e.lapse.IsZero() && !now.Before(e.lapse) }

var local = newLocal()

// Local is the ledger every engine of this panel shares.
func Local() *Ledger { return local }

var owners atomic.Uint64

// NewOwner returns a seat id prefix that no other server, also of the same inbound, ever had.
func NewOwner(protocol string, inbound int) string {
	return fmt.Sprintf("%s/%d#%d/", protocol, inbound, owners.Add(1))
}

// liveLocked returns the account's seats, dropping logins that never finished.
func (l *Ledger) liveLocked(account string) []*entry {
	now := l.now()
	var out []*entry
	for id, e := range l.byAccount[account] {
		if e.lapsed(now) {
			l.dropLocked(id)
			continue
		}
		out = append(out, e)
	}
	slices.SortFunc(out, compareEntries)
	return out
}

func compareEntries(a, b *entry) int { return Compare(a.seat, b.seat) }

// Compare orders seats oldest first, the order the limit keeps them in.
func Compare(a, b Seat) int {
	if c := a.Since.Compare(b.Since); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

// Take gives h a seat unless living ones fill limit (0 is none); one taken with pending lapses
// unless it is confirmed in that time. It may Kick others: hold no lock that takes.
func (l *Ledger) Take(h Hold, limit int, pending time.Duration) bool {
	l.mu.Lock()
	ok, cut := l.admitLocked(h, limit, pending)
	if !ok {
		l.contestLocked(h.Account)
	}
	l.mu.Unlock()
	replace(cut, h)
	return ok
}

// admitLocked seats h, returning the seats it took the place of: the same device's older
// connection, and past the limit those whose devices are gone.
func (l *Ledger) admitLocked(h Hold, limit int, pending time.Duration) (bool, []*entry) {
	now := l.now()
	if e := l.byID[h.ID]; e != nil && e.seat.Account != h.Account {
		l.dropLocked(h.ID)
	}
	var replaced, spare []*entry
	count := l.elsewhereLocked(h.Account, h.Device)
	for _, e := range l.liveLocked(h.Account) {
		same := h.Device != "" && e.seat.Device == h.Device
		switch {
		case e.seat.ID == h.ID:
			e.seat.Limit = max(limit, 0)
			return true, nil
		case same && limit > 0 && e.seat.Protocol == h.Protocol && e.seat.Inbound == h.Inbound:
			replaced = append(replaced, e)
			continue
		case same || l.deadLocked(e, now) || l.abandonedLocked(e, h, now):
			spare = append(spare, e)
		}
		count++
	}
	if limit > 0 && count >= limit {
		over := count - limit + 1
		if over > len(spare) {
			return false, nil
		}
		slices.SortStableFunc(spare, func(a, b *entry) int { return a.heard.Compare(b.heard) })
		replaced = append(replaced, spare[:over]...)
	}
	for _, e := range replaced {
		l.dropLocked(e.seat.ID)
	}
	e := &entry{
		seat: Seat{
			ID: h.ID, Account: h.Account, Protocol: h.Protocol, Inbound: h.Inbound, Device: h.Device, Remote: h.Remote,
			Since: now, Limit: max(limit, 0),
		},
		speaks: h.Speaks, look: h.Look, kick: h.Kick, end: h.End, moved: h.Moved, sure: now, heard: now, settled: now,
	}
	if pending > 0 {
		e.lapse = now.Add(pending)
		e.seat.Pending = true
	}
	l.putLocked(e)
	return true, replaced
}

// replace cuts what h took the place of. A device's older connection is ended for good: were
// it told to dial again, the two would take the seat from each other without end.
func replace(cut []*entry, h Hold) {
	for _, e := range cut {
		if h.Device != "" && e.seat.Device == h.Device {
			if e.moved != nil {
				e.moved()
			} else {
				e.finish()
			}
		} else {
			kick([]*entry{e})
		}
	}
}

func (e *entry) finish() {
	if e.end != nil {
		e.end()
	} else if e.kick != nil {
		e.kick()
	}
}

func kick(cut []*entry) {
	for _, e := range cut {
		if e.kick != nil {
			e.kick()
		}
	}
}

// Heard records that a seat's device sent something after its counters were read at since.
func (l *Ledger) Heard(id string, since time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.byID[id]; e != nil {
		e.heard, e.unanswered = l.now(), time.Time{}
		e.spoke = e.spoke || since.After(e.settled)
		if since.After(e.sure) {
			e.sure = since
		}
	}
}

// Confirm keeps a pending seat for good, with the tunnel address its session was given.
func (l *Ledger) Confirm(id, address string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.byID[id]; e != nil {
		if e.seat.Pending {
			e.sure, e.heard, e.settled = l.now(), l.now(), l.now()
		}
		e.lapse, e.seat.Pending = time.Time{}, false
		if address != "" {
			e.seat.Address = address
			if l.auto && !e.greeted && e.seat.Limit > 0 {
				e.greeted = true
				go l.greet(id, address)
			}
		}
	}
}

// Move hands a live seat to h under its new id, confirmed; false when the seat is gone.
func (l *Ledger) Move(from string, h Hold, address string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.dropLocked(from)
	if e == nil || e.lapsed(l.now()) {
		return false
	}
	e.seat.ID, e.seat.Protocol, e.seat.Inbound, e.seat.Address = h.ID, h.Protocol, h.Inbound, address
	e.seat.Remote = h.Remote
	e.lapse, e.seat.Pending = time.Time{}, false
	e.sure, e.heard, e.settled, e.spoke = l.now(), l.now(), l.now(), false
	e.speaks, e.look, e.kick, e.end, e.moved = h.Speaks, h.Look, h.Kick, h.End, h.Moved
	l.putLocked(e)
	return true
}

// Rehome records that a seat's device connects from another public address now.
func (l *Ledger) Rehome(id, remote string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.byID[id]; e != nil {
		e.seat.Remote = remote
	}
}

func (l *Ledger) Release(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dropLocked(id)
}

// ReleaseAll frees every seat under prefix and turns its waiting logins away, for a server
// whose connections all ended with it.
func (l *Ledger) ReleaseAll(prefix string) {
	l.mu.Lock()
	for id := range l.byID {
		if strings.HasPrefix(id, prefix) {
			l.dropLocked(id)
		}
	}
	var left []*waiter
	l.waiting = slices.DeleteFunc(l.waiting, func(w *waiter) bool {
		gone := strings.HasPrefix(w.hold.ID, prefix)
		if gone {
			left = append(left, w)
		}
		return gone
	})
	l.mu.Unlock()
	for _, w := range left {
		if w.decide != nil {
			w.decide(false)
		}
	}
}

// Limit applies an account's limit to the seats it holds now: beyond it those whose
// devices are gone are cut first, then the newest.
func (l *Ledger) Limit(account string, limit int) {
	l.mu.Lock()
	now := l.now()
	live := l.liveLocked(account)
	for _, e := range live {
		e.seat.Limit = max(limit, 0)
	}
	var cut []*entry
	if limit > 0 && len(live) > limit {
		slices.SortStableFunc(live, func(a, b *entry) int {
			return compareBool(l.deadLocked(a, now), l.deadLocked(b, now))
		})
		for i := len(live) - 1; i >= limit; i-- {
			cut = append(cut, l.dropLocked(live[i].seat.ID))
		}
	}
	l.mu.Unlock()
	kick(cut)
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}

// Seats returns the account's seats, oldest first.
func (l *Ledger) Seats(account string) []Seat {
	l.mu.Lock()
	defer l.mu.Unlock()
	live := l.liveLocked(account)
	out := make([]Seat, 0, len(live))
	for _, e := range live {
		out = append(out, e.seat)
	}
	return out
}

// Held is Seats as an admin reads them, with their ages and which of them look dead.
func (l *Ledger) Held(account string) []Seat {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Seat{}
	for _, e := range l.liveLocked(account) {
		out = append(out, l.reportLocked(e, l.now()))
	}
	return out
}

// Others counts the account's seats other than except whose devices are not gone.
func (l *Ledger) Others(account, except string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	n := l.elsewhereLocked(account, "")
	for _, e := range l.liveLocked(account) {
		if e.seat.ID != except && !l.deadLocked(e, now) {
			n++
		}
	}
	return n
}

// Holds reports whether the seat is held and has not lapsed.
func (l *Ledger) Holds(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.byID[id]
	return e != nil && !e.lapsed(l.now())
}

// Cut drops seats the master found over their account's limit and cuts their connections.
func (l *Ledger) Cut(ids []string) {
	l.mu.Lock()
	var cut []*entry
	for _, id := range ids {
		if e := l.dropLocked(id); e != nil {
			cut = append(cut, e)
		}
	}
	l.mu.Unlock()
	kick(cut)
}

// End cuts one connection at an admin's word; false when the seat is already gone.
func (l *Ledger) End(id string) bool {
	l.mu.Lock()
	e := l.dropLocked(id)
	l.mu.Unlock()
	if e == nil {
		return false
	}
	e.finish()
	return true
}

// Departure is a device's word that it left a connection: the app says so, since WireGuard cannot.
// Servers names where it was ("" for this one, "node:N" for a node); Address narrows it to one session.
type Departure struct {
	Account  string
	Protocol string
	Address  string
	Servers  []string
	at       time.Time
}

// departureTTL bounds how long a departure waits for the master's next round.
const departureTTL = 10 * time.Second

// Matching returns the ids of the seats a departure names.
func Matching(held []Seat, d Departure) []string {
	var ids []string
	for _, s := range held {
		if s.Account == d.Account && s.Protocol == d.Protocol && (d.Address == "" || s.Address == d.Address) {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// Depart cuts the named seats this server holds and keeps the departure for the master's next round.
func (l *Ledger) Depart(d Departure) {
	local := slices.Contains(d.Servers, "")
	remote := slices.ContainsFunc(d.Servers, func(s string) bool { return s != "" })
	if local {
		l.Cut(Matching(l.Seats(d.Account), d))
	}
	if remote {
		l.mu.Lock()
		d.at = l.now()
		l.departures = append(l.departures, d)
		l.mu.Unlock()
	}
}

// TakeDepartures hands the master the departures it has not yet passed on to the nodes.
func (l *Ledger) TakeDepartures() []Departure {
	l.mu.Lock()
	defer l.mu.Unlock()
	var fresh []Departure
	for _, d := range l.departures {
		if l.now().Sub(d.at) < departureTTL {
			fresh = append(fresh, d)
		}
	}
	l.departures = nil
	return fresh
}
