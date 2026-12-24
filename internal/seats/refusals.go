package seats

import (
	"slices"
	"strings"
	"time"
)

// Why a connection was refused.
const (
	ReasonUserLimit = "userLimit"
	ReasonLogin     = "login"
	// The password was right, and the account is not served.
	ReasonExpired  = "expired"
	ReasonQuota    = "quota"
	ReasonDisabled = "disabled"
	// ReasonDevices is a new device at a subscription whose device limit is reached.
	ReasonDevices = "devices"
	// ReasonIPLimit is an address shut out for more of them than the account may use at once.
	ReasonIPLimit = "ipLimit"
	// ReasonIPLimitOnly is one too many that no block can be put on: behind a proxy, shared with
	// other clients, or claimed over a transport whose sender can be forged.
	ReasonIPLimitOnly = "ipLimitOnly"
)

// Refusal is one connection turned away; the same one again only counts up.
type Refusal struct {
	Account  string    `json:"account"`
	Protocol string    `json:"protocol"`
	Inbound  int       `json:"inbound,omitempty"`
	Remote   string    `json:"remote,omitempty"`
	Reason   string    `json:"reason"`
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`
	Count    int       `json:"count"`
}

const (
	refusalsKept       = 2000
	refusalsPerAccount = 10
	// refusalGap is how far apart two refusals still are one device trying again.
	refusalGap = 10 * time.Minute
	refusalTTL = 24 * time.Hour
)

// refusalLog holds the newest refusals, the most recent last.
type refusalLog []Refusal

func (l *Ledger) refuseLocked(r Refusal) {
	r.Account = strings.ToValidUTF8(r.Account[:min(len(r.Account), 256)], "")
	r.First, r.Last, r.Count = l.now(), l.now(), 1
	at := slices.IndexFunc(l.refusals, func(p Refusal) bool {
		return p.Account == r.Account && p.Protocol == r.Protocol && p.Inbound == r.Inbound && p.Reason == r.Reason && r.Last.Sub(p.Last) < refusalGap
	})
	if at >= 0 {
		r.First, r.Count = l.refusals[at].First, l.refusals[at].Count+1
		l.refusals = slices.Delete(l.refusals, at, at+1)
	}
	l.refusals = append(l.refusals, r)
	if extra := len(l.refusals) - refusalsKept; extra > 0 {
		l.refusals = slices.Delete(l.refusals, 0, extra)
	}
}

// Refuse records a connection turned away for a reason other than the ledger's own.
func (l *Ledger) Refuse(r Refusal) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refuseLocked(r)
}

// Refusals returns the account's of the last day, the latest first; names match without regard to case.
func (l *Ledger) Refusals(account string) []Refusal {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Refusal{}
	for _, r := range slices.Backward(l.refusals) {
		if strings.EqualFold(r.Account, account) && l.now().Sub(r.Last) < refusalTTL && len(out) < refusalsPerAccount {
			out = append(out, r)
		}
	}
	return out
}
