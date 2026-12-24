package controller

import (
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"
)

// audienceFor is what an account may be shown of the live data, over the socket and the API alike.
func audienceFor(actor *access.Actor) websocket.Audience {
	return websocket.Audience{
		UserID:   actor.UserId,
		Users:    actor.Perms.Has(access.UsersRead),
		OwnUsers: actor.ReadsOwnOnly(),
		Pool:     actor.Perms.Has(access.PoolRead),
		Nodes:    actor.Perms.Has(access.NodesRead),
		Stats:    actor.Perms.Has(access.StatsRead) && !actor.IsReseller(),
	}
}
