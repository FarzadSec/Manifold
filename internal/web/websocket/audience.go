package websocket

import "slices"

// Audience says what one connection may be sent; the zero value may be sent nothing.
type Audience struct {
	UserID int
	// Users is set for an account that reads users, OwnUsers when only those it owns.
	Users    bool
	OwnUsers bool
	// Pool, Nodes and Stats are the account's read permissions of the same names.
	Pool  bool
	Nodes bool
	Stats bool
}

// FullAudience may be sent everything, as a main admin's connection is.
var FullAudience = Audience{Users: true, Pool: true, Nodes: true, Stats: true}

// EveryUser is set for an account that may see all users, which the shared messages carry.
func (a Audience) EveryUser() bool { return a.Users && !a.OwnUsers }

// receives reports whether a message sent to everybody may reach this connection. Live speeds are
// not among them: they are written for each connection.
func (a Audience) receives(t MessageType) bool {
	switch t {
	case MessageTypeTraffic, MessageTypeClientStats, MessageTypeInbounds, MessageTypeClients:
		return a.Pool && a.EveryUser()
	case MessageTypeOutbounds, MessageTypeNotification, MessageTypeXrayState, MessageTypeInvalidate:
		return a.Pool
	case MessageTypeNodes:
		return a.Nodes
	case MessageTypeStatus:
		return a.Stats
	default:
		return false
	}
}

const (
	maxWatchedEmails = 500
	maxWatchedTop    = 50
)

// LiveWatch is what a page asks of the live speeds. A frame then holds that and no more, so its
// size follows the page and not the number of users.
type LiveWatch struct {
	// Inbounds asks for every inbound's speed and the total.
	Inbounds bool `json:"inbounds"`
	// Emails are the users in view.
	Emails []string `json:"emails"`
	// Top asks for this many of the fastest users, of one engine or node when named.
	Top    int    `json:"top"`
	Engine string `json:"engine"`
	NodeID *int   `json:"nodeId"`
}

// bounded cuts a request down to what one frame may hold; an empty one is no watch.
func (w *LiveWatch) bounded() *LiveWatch {
	if w == nil || (!w.Inbounds && len(w.Emails) == 0 && w.Top <= 0) {
		return nil
	}
	out := *w
	out.Emails = slices.Clone(w.Emails[:min(len(w.Emails), maxWatchedEmails)])
	out.Top = min(max(w.Top, 0), maxWatchedTop)
	return &out
}
