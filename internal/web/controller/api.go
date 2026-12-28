package controller

import (
	"net/http"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/clientip"
	"github.com/mhsanaei/3x-ui/v3/internal/web/middleware"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/tgbot"
	"github.com/mhsanaei/3x-ui/v3/internal/web/session"

	"github.com/gin-gonic/gin"
)

// APIController handles the main API routes for the 3x-ui panel, including inbounds and server management.
type APIController struct {
	BaseController
	inboundController     *InboundController
	serverController      *ServerController
	nodeController        *NodeController
	hostController        *HostController
	settingController     *SettingController
	xraySettingController *XraySettingController
	userService           panel.UserService
	apiTokenService       panel.ApiTokenService
	benchService          service.TunnelBenchService
	Tgbot                 tgbot.Tgbot
}

// NewAPIController creates a new APIController instance and initializes its routes.
func NewAPIController(g *gin.RouterGroup) *APIController {
	a := &APIController{}
	a.initRouter(g)
	return a
}

func (a *APIController) checkAPIAuth(c *gin.Context) {
	authenticateAs := func(scope string, actor *access.Actor) {
		session.SetAPIAuthUser(c, &actor.Account)
		access.SetActor(c, actor)
		c.Set("api_authed", true)
		c.Set("api_token_scope", scope)
	}
	var token *model.ApiToken
	benchToken := false
	if after, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer "); ok {
		if row, matched := a.apiTokenService.MatchToken(after); matched {
			token = row
		} else {
			benchToken = a.benchService.TokenMatches(after)
		}
	}
	if c.Request.TLS != nil && len(c.Request.TLS.VerifiedChains) > 0 {
		scope := model.ApiScopeNodeSync
		if token != nil && token.Scope == model.ApiScopeNodeAdmin {
			scope = model.ApiScopeNodeAdmin
		}
		actor, err := ownerActor()
		if err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		authenticateAs(scope, actor)
		c.Next()
		return
	}
	if benchToken {
		actor, err := ownerActor()
		if err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		authenticateAs(model.ApiScopeTunnelBench, actor)
		c.Next()
		return
	}
	if token != nil {
		actor, err := tokenActor(token)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "msg": err.Error()})
			return
		}
		if token.Scope == model.ApiScopeAdmin && !defaultTokenLimiter.allow(token.Token, token.RateLimit) {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"success": false, "msg": "too many requests for this API token"})
			return
		}
		if err := a.apiTokenService.Spend(token, time.Now()); err != nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "msg": err.Error()})
			return
		}
		authenticateAs(token.Scope, actor)
		c.Next()
		return
	}
	user := session.GetLoginUser(c)
	if user == nil {
		authHdr := c.GetHeader("Authorization")
		if strings.HasPrefix(authHdr, "Bearer ") || c.GetHeader("X-Requested-With") == "XMLHttpRequest" {
			c.AbortWithStatus(http.StatusUnauthorized)
		} else {
			c.AbortWithStatus(http.StatusNotFound)
		}
		return
	}
	actor, err := access.Resolve(user)
	if err != nil {
		_ = session.ClearSession(c)
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "msg": err.Error()})
		return
	}
	access.SetActor(c, actor)
	c.Next()
}

// ownerActor is who machine credentials (node mTLS, node and tunnel tokens) act as.
func ownerActor() (*access.Actor, error) {
	var owner model.User
	if err := database.GetDB().Where("is_owner = ?", true).First(&owner).Error; err != nil {
		return nil, err
	}
	actor, err := access.Resolve(&owner)
	if err != nil {
		return nil, err
	}
	actor.ViaToken = true
	return actor, nil
}

func tokenActor(token *model.ApiToken) (*access.Actor, error) {
	if token.Scope == model.ApiScopeAdmin {
		return access.ResolveToken(token)
	}
	return ownerActor()
}

// enforceAccess refuses a route the actor's tier or permissions do not reach; a route
// without a rule is refused to everyone, so a new route cannot ship unguarded.
func (a *APIController) enforceAccess(c *gin.Context) {
	rule, ok := access.RouteRule(c.Request.Method, relAPIPath(c.FullPath()))
	if !ok || !access.ActorFrom(c).Allows(rule) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false,
			"msg":     "your account is not permitted to do this",
		})
		return
	}
	c.Next()
}

var monitorScopeAllow = map[string]struct{}{
	"/server/status":                              {},
	"/server/speeds":                              {},
	"/server/cpuHistory/:bucket":                  {},
	"/server/history/:metric/:bucket":             {},
	"/server/xrayMetricsState":                    {},
	"/server/xrayMetricsHistory/:metric/:bucket":  {},
	"/server/xrayObservatory":                     {},
	"/server/xrayObservatoryHistory/:tag/:bucket": {},
	"/server/getXrayVersion":                      {},
	"/server/getPanelUpdateInfo":                  {},
	"/nodes/history/:id/:metric/:bucket":          {},
}

// nodeSyncScopeAllow is the node-sync route/method allowlist relative to
// /panel/api; Gin patterns prevent concrete parameters broadening authority.
var nodeSyncScopeAllow = map[string]map[string]struct{}{
	"/server/status":               {http.MethodGet: {}},
	"/inbounds/list":               {http.MethodGet: {}},
	"/inbounds/add":                {http.MethodPost: {}},
	"/inbounds/del/:id":            {http.MethodPost: {}},
	"/inbounds/update/:id":         {http.MethodPost: {}},
	"/inbounds/:id/subSortIndex":   {http.MethodPost: {}},
	"/clients/add":                 {http.MethodPost: {}},
	"/clients/del/:email":          {http.MethodPost: {}},
	"/clients/del":                 {http.MethodPost: {}},
	"/clients/:email/detach":       {http.MethodPost: {}},
	"/clients/update/:email":       {http.MethodPost: {}},
	"/clients/update":              {http.MethodPost: {}},
	"/server/restartXrayService":   {http.MethodPost: {}},
	"/server/getWebCertFiles":      {http.MethodGet: {}},
	"/server/descendants":          {http.MethodGet: {}},
	"/server/speeds":               {http.MethodGet: {}},
	"/server/logs/:count":          {http.MethodPost: {}},
	"/certs/put":                   {http.MethodPost: {}},
	"/seats/sync":                  {http.MethodPost: {}},
	"/seats/account/:email":        {http.MethodGet: {}},
	"/seats/end/:email":            {http.MethodPost: {}},
	"/clients/resetTraffic/:email": {http.MethodPost: {}},
	"/clients/bulkResetTraffic":    {http.MethodPost: {}},
	"/inbounds/resetAllTraffics":   {http.MethodPost: {}},
	"/inbounds/:id/resetTraffic":   {http.MethodPost: {}},
	"/clients/onlinesByGuid":       {http.MethodPost: {}},
	"/clients/onlines":             {http.MethodPost: {}},
	"/clients/lastOnline":          {http.MethodPost: {}},
	"/clients/activeInbounds":      {http.MethodPost: {}},
	"/inbounds/pushClientTraffics": {http.MethodPost: {}},
	"/server/clientIps":            {http.MethodGet: {}, http.MethodPost: {}},
	"/clients/clientIpsByGuid":     {http.MethodPost: {}},
	"/hosts/list":                  {http.MethodGet: {}},
}

// tunnelScopeAllow is all a relay's token lets the panel that owns its tunnels do there.
var tunnelScopeAllow = map[string]map[string]struct{}{
	"/tunnels/import":          {http.MethodPost: {}},
	"/tunnels/import/check":    {http.MethodPost: {}},
	"/tunnels/withdraw":        {http.MethodPost: {}},
	"/tunnels/list":            {http.MethodGet: {}},
	"/tunnels/status":          {http.MethodGet: {}},
	"/tunnels/ports/:id":       {http.MethodGet: {}},
	"/tunnels/ports/:id/check": {http.MethodPost: {}},
	"/tunnels/engines":         {http.MethodGet: {}},
	"/tunnels/helpers/install": {http.MethodPost: {}},
	"/tunnels/groups/import":   {http.MethodPost: {}},
	"/tunnels/groups/withdraw": {http.MethodPost: {}},
	"/tunnels/groups/status":   {http.MethodGet: {}},
	"/tunnels/groups/cut":      {http.MethodPost: {}},
}

// tunnelBenchScopeAllow is all a tunnel test link's credential reaches on this server.
var tunnelBenchScopeAllow = map[string]map[string]struct{}{
	"/tunnels/bench/peer/:op": {http.MethodPost: {}},
}

var nodeAdminScopeAllow = map[string]map[string]struct{}{
	"/server/updatePanel": {http.MethodPost: {}},
}

// mayGrantScope reports whether actor may hand out a token of a machine scope: such a token acts
// as the owner, so it takes full administration and every right the scope's routes ask for.
func mayGrantScope(actor *access.Actor, scope string) bool {
	covers := func(allow map[string]map[string]struct{}) bool {
		for path, methods := range allow {
			for method := range methods {
				if rule, ok := access.RouteRule(method, path); !ok || !actor.Allows(rule) {
					return false
				}
			}
		}
		return true
	}
	if scope == model.ApiScopeMonitor {
		for path := range monitorScopeAllow {
			if rule, ok := access.RouteRule(http.MethodGet, path); !ok || !actor.Allows(rule) {
				return false
			}
		}
		return true
	}
	if !actor.FullAdmin() {
		return false
	}
	switch scope {
	case model.ApiScopeNodeSync:
		return covers(nodeSyncScopeAllow)
	case model.ApiScopeNodeAdmin:
		return covers(nodeSyncScopeAllow) && covers(nodeAdminScopeAllow)
	case model.ApiScopeTunnel:
		return covers(tunnelScopeAllow)
	}
	return false
}

func scopeAllows(allow map[string]map[string]struct{}, path, method string) bool {
	methods, exists := allow[path]
	if !exists {
		return false
	}
	_, exists = methods[method]
	return exists
}

// enforceTokenScope applies explicit allowlists to restricted API tokens.
// Admin tokens and session-login users retain their existing behavior.
func (a *APIController) enforceTokenScope(c *gin.Context) {
	scopeVal, ok := c.Get("api_token_scope")
	if !ok {
		c.Next()
		return
	}
	scope, _ := scopeVal.(string)
	if scope == model.ApiScopeAdmin {
		c.Next()
		return
	}
	deny := func() {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false,
			"msg":     "this API token is not permitted to access this endpoint",
		})
	}
	rel := relAPIPath(c.FullPath())
	switch scope {
	case model.ApiScopeMonitor:
		if _, allowed := monitorScopeAllow[rel]; allowed && (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) {
			c.Next()
			return
		}
	case model.ApiScopeNodeSync:
		if scopeAllows(nodeSyncScopeAllow, rel, c.Request.Method) {
			c.Next()
			return
		}
	case model.ApiScopeNodeAdmin:
		if scopeAllows(nodeSyncScopeAllow, rel, c.Request.Method) || scopeAllows(nodeAdminScopeAllow, rel, c.Request.Method) {
			c.Next()
			return
		}
	case model.ApiScopeTunnel:
		if scopeAllows(tunnelScopeAllow, rel, c.Request.Method) {
			c.Next()
			return
		}
	case model.ApiScopeTunnelBench:
		if scopeAllows(tunnelBenchScopeAllow, rel, c.Request.Method) {
			c.Next()
			return
		}
	default:
		deny()
		return
	}
	deny()
}

func relAPIPath(fullPath string) string {
	const marker = "/panel/api"
	_, after, ok := strings.Cut(fullPath, marker)
	if !ok {
		return ""
	}
	return after
}

// initRouter sets up the API routes for inbounds, server, and other endpoints.
func (a *APIController) initRouter(g *gin.RouterGroup) {
	// Main API group
	api := g.Group("/panel/api")
	api.Use(a.checkAPIAuth)
	api.Use(a.enforceTokenScope)
	api.Use(a.enforceAccess)
	api.Use(auditChanges)
	api.Use(publishUserChanges)
	// Decode + verify the node config envelope (zstd + X-Config-Sha256) and
	// advertise support, before CSRF/handlers read the body.
	api.Use(middleware.ConfigEnvelopeMiddleware())
	api.Use(middleware.CSRFMiddleware(clientip.Of))

	api.GET("/openapi.json", ServeOpenAPISpec)

	// Inbounds API
	inbounds := api.Group("/inbounds")
	a.inboundController = NewInboundController(inbounds)

	clients := api.Group("/clients")
	NewClientController(clients)
	NewGroupController(clients)

	// Server API
	server := api.Group("/server")
	a.serverController = NewServerController(server)

	// Nodes API — multi-panel management
	nodes := api.Group("/nodes")
	a.nodeController = NewNodeController(nodes)

	// Hosts API — per-inbound override endpoints for subscription links
	hosts := api.Group("/hosts")
	a.hostController = NewHostController(hosts)

	NewTunnelController(api.Group("/tunnels"))
	NewIngressController(api.Group("/ingress"))
	NewBackupController(api.Group("/backups"))
	NewWebhookController(api.Group("/webhooks"))
	NewMetricsController(api, &a.serverController.serverService)
	NewCertificateController(api.Group("/certs"))
	NewSeatController(api.Group("/seats"))
	NewPanelImportController(api.Group("/import"))
	NewAddonController(api.Group("/addons"))
	NewAccessController(api.Group("/access"))

	// Settings + Xray config management live under the API surface too, so the
	// same API token drives them. Paths are /panel/api/setting/* and
	// /panel/api/xray/*.
	a.settingController = NewSettingController(api)
	a.xraySettingController = NewXraySettingController(api)

	// Subscription balancers — client-side balancers for the JSON sub output
	NewSubBalancerController(api)
	NewAppController(api.Group("/app"))
	NewSubGuideController(api.Group("/subGuide"))

	// Extra routes
	api.POST("/backuptotgbot", a.BackuptoTgbot)
}

// BackuptoTgbot sends a backup of the panel data to Telegram bot admins.
func (a *APIController) BackuptoTgbot(c *gin.Context) {
	a.Tgbot.SendBackupToAdmins()
}
