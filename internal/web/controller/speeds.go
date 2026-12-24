package controller

import (
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/live"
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

// speeds answers what every inbound and user the caller may read moves right now; ?email= names
// one user and may be repeated. The first question after a quiet time takes about three seconds.
func (a *ServerController) speeds(c *gin.Context) {
	audience := audienceFor(access.ActorFrom(c))
	// A monitoring tool gets the server's numbers, not the list of who buys from it.
	if c.GetString("api_token_scope") == model.ApiScopeMonitor {
		audience.Users = false
	}
	report := live.Get().Report(c.Request.Context(), audience)
	asked := map[string]bool{}
	for _, email := range c.QueryArray("email") {
		if email = strings.ToLower(strings.TrimSpace(email)); email != "" {
			asked[email] = true
		}
	}
	if len(asked) > 0 {
		report.Users = slices.DeleteFunc(report.Users, func(u livespeed.UserSpeed) bool { return !asked[strings.ToLower(u.Email)] })
	}
	jsonObj(c, report, nil)
}
