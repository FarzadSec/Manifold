package seats

import "time"

// AccountSeats is what one server knows of an account: who is connected, and who was refused.
type AccountSeats struct {
	// Now is the server's clock, so one that is off does not make a session look older or newer.
	Now         int64              `json:"now" example:"1782390000000"`
	Connections []ClientConnection `json:"connections"`
	Refusals    []ClientRefusal    `json:"refusals"`
}

// ClientConnection is a seat the way an admin sees it. Node 0 is the server that answers.
type ClientConnection struct {
	ID          string `json:"id" example:"openvpn/3#1/12"`
	Node        int    `json:"node" example:"0"`
	NodeName    string `json:"nodeName" example:"de-fra-1"`
	Protocol    string `json:"protocol" example:"openvpn"`
	InboundID   int    `json:"-"`
	InboundName string `json:"inboundName" example:"Germany OpenVPN"`
	// Address is the client's inside the tunnel, Remote the public one it connects from.
	Address string `json:"address" example:"10.8.0.6"`
	Remote  string `json:"remote" example:"203.0.113.9"`
	Since   int64  `json:"since" example:"1782386400000"`
	// Gone is set when the device no longer answers: its seat goes to the next one that asks.
	Gone bool `json:"gone" example:"false"`
}

// ClientRefusal is a connection an account was refused, and how often.
type ClientRefusal struct {
	Node        int    `json:"node" example:"0"`
	NodeName    string `json:"nodeName" example:"de-fra-1"`
	Protocol    string `json:"protocol" example:"openvpn"`
	InboundID   int    `json:"-"`
	InboundName string `json:"inboundName" example:"Germany OpenVPN"`
	Remote      string `json:"remote" example:"203.0.113.77"`
	Reason      string `json:"reason" validate:"oneof=userLimit login expired quota disabled devices ipLimit ipLimitOnly" example:"userLimit"`
	First       int64  `json:"first" example:"1782388800000"`
	Last        int64  `json:"last" example:"1782389400000"`
	Count       int    `json:"count" example:"4"`
}

// Account returns what this server knows of an account; the caller names the inbounds.
func (l *Ledger) Account(account string) AccountSeats {
	now := l.now()
	out := AccountSeats{Now: now.UnixMilli(), Connections: []ClientConnection{}, Refusals: []ClientRefusal{}}
	for _, s := range l.Held(account) {
		if s.Pending {
			continue
		}
		out.Connections = append(out.Connections, ClientConnection{
			ID: s.ID, Protocol: s.Protocol, InboundID: s.Inbound, Address: s.Address, Remote: s.Remote,
			Since: s.Since.UnixMilli(), Gone: s.Dead,
		})
	}
	for _, r := range l.Refusals(account) {
		out.Refusals = append(out.Refusals, ClientRefusal{
			Protocol: r.Protocol, InboundID: r.Inbound, Remote: r.Remote, Reason: r.Reason,
			First: r.First.UnixMilli(), Last: r.Last.UnixMilli(), Count: r.Count,
		})
	}
	return out
}

// OnClock moves the times of another server's answer onto a clock that reads now.
func (a AccountSeats) OnClock(now time.Time) AccountSeats {
	shift := now.UnixMilli() - a.Now
	a.Now = now.UnixMilli()
	for i := range a.Connections {
		a.Connections[i].Since += shift
	}
	for i := range a.Refusals {
		a.Refusals[i].First += shift
		a.Refusals[i].Last += shift
	}
	return a
}
