package controller

import (
	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// privateReachRefused answers and reports true when the request would have the panel reach a private or
// internal address for an account that may not lift the SSRF guard: the actor decides, not a form field.
func privateReachRefused(c *gin.Context, msg string, lifts bool) bool {
	if !lifts || access.ActorFrom(c).ReachesPrivateAddresses() {
		return false
	}
	jsonMsg(c, msg, service.ErrPrivateReachNeedsFullAdmin)
	return true
}
