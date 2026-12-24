package live

import (
	"cmp"
	"context"
	"slices"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"
)

// InboundFrame is one inbound's speed in a socket frame; the page has its name already.
type InboundFrame struct {
	Id   int   `json:"id" example:"3"`
	Up   int64 `json:"up" example:"125000"`
	Down int64 `json:"down" example:"1250000"`
}

// LiveFrame is what a watching page gets every two seconds: everything it asked for and may see, so
// what is missing stands still. Total is there for an account that may read the inbounds.
type LiveFrame struct {
	At         int64                 `json:"at" example:"1766534400000"`
	IntervalMs int64                 `json:"intervalMs" example:"2000"`
	Total      *livespeed.Speed      `json:"total,omitempty"`
	Inbounds   []InboundFrame        `json:"inbounds,omitempty"`
	Users      []livespeed.UserSpeed `json:"users"`
	Top        []livespeed.UserSpeed `json:"top"`
}

func mayRead(a websocket.Audience, owner int) bool {
	return a.Users && (!a.OwnUsers || owner == a.UserID)
}

func (s *snapshot) frame(audience websocket.Audience, watch *websocket.LiveWatch) *LiveFrame {
	if watch == nil {
		return nil
	}
	f := &LiveFrame{At: s.at.UnixMilli(), IntervalMs: sampleEvery.Milliseconds(), Users: []livespeed.UserSpeed{}, Top: []livespeed.UserSpeed{}}
	if watch.Inbounds && audience.Pool {
		total := s.total
		f.Total = &total
		f.Inbounds = make([]InboundFrame, 0, len(s.inbounds))
		for id, speed := range s.inbounds {
			f.Inbounds = append(f.Inbounds, InboundFrame{Id: id, Up: speed.Up, Down: speed.Down})
		}
		slices.SortFunc(f.Inbounds, func(a, b InboundFrame) int { return a.Id - b.Id })
	}
	for _, email := range watch.Emails {
		account, known := s.directory.account(email)
		if !known || !mayRead(audience, account.owner) {
			continue
		}
		if u, moving := s.users[account.email]; moving && u.total.Total() > 0 {
			f.Users = append(f.Users, livespeed.UserSpeed{Email: account.email, Up: u.total.Up, Down: u.total.Down})
		}
	}
	if watch.Top > 0 {
		f.Top = s.top(audience, watch)
	}
	return f
}

// top lists the fastest users the audience may see, by their speed on the engine and node asked for.
func (s *snapshot) top(audience websocket.Audience, watch *websocket.LiveWatch) []livespeed.UserSpeed {
	out := []livespeed.UserSpeed{}
	for email, u := range s.users {
		account, _ := s.directory.account(email)
		if !mayRead(audience, account.owner) {
			continue
		}
		var speed livespeed.Speed
		for p, moved := range u.parts {
			if (watch.Engine == "" || p.engine == watch.Engine) && (watch.NodeID == nil || p.node == *watch.NodeID) {
				speed = speed.Add(moved)
			}
		}
		if speed.Total() > 0 {
			out = append(out, livespeed.UserSpeed{Email: email, Up: speed.Up, Down: speed.Down})
		}
	}
	slices.SortFunc(out, func(a, b livespeed.UserSpeed) int {
		return cmp.Or(cmp.Compare(b.Up+b.Down, a.Up+a.Down), cmp.Compare(a.Email, b.Email))
	})
	return out[:min(len(out), watch.Top)]
}

// Report answers the API: every inbound the caller may read and every moving user it may read. The
// first question after a quiet time waits for the first readings.
func (s *Sampler) Report(ctx context.Context, audience websocket.Audience) *livespeed.LiveReport {
	snap := s.wait(ctx)
	if snap == nil {
		return &livespeed.LiveReport{IntervalMs: sampleEvery.Milliseconds(), Users: []livespeed.UserSpeed{}}
	}
	r := &livespeed.LiveReport{At: snap.at.UnixMilli(), IntervalMs: sampleEvery.Milliseconds(), Users: []livespeed.UserSpeed{}}
	if audience.Pool {
		total := snap.total
		r.Total = &total
		for _, in := range snap.directory.inbounds {
			speed := snap.inbounds[in.Id]
			r.Inbounds = append(r.Inbounds, livespeed.InboundSpeed{
				Id: in.Id, Tag: in.Tag, Remark: in.Remark, Protocol: string(in.Protocol), NodeId: in.NodeID, Up: speed.Up, Down: speed.Down,
			})
		}
	}
	for email, u := range snap.users {
		account, _ := snap.directory.account(email)
		if u.total.Total() == 0 || !mayRead(audience, account.owner) {
			continue
		}
		engines := map[string]livespeed.Speed{}
		for p, speed := range u.parts {
			engines[p.engine] = engines[p.engine].Add(speed)
		}
		r.Users = append(r.Users, livespeed.UserSpeed{Email: email, Up: u.total.Up, Down: u.total.Down, Engines: engines})
	}
	slices.SortFunc(r.Users, func(a, b livespeed.UserSpeed) int {
		return cmp.Or(cmp.Compare(b.Up+b.Down, a.Up+a.Down), cmp.Compare(a.Email, b.Email))
	})
	return r
}
