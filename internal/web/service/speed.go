package service

import (
	"net/netip"
	"strings"
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/l2tp"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/openvpn"
	"github.com/mhsanaei/3x-ui/v3/internal/speedlimit"
)

// hostLimiter is this host's one speed table; every panel, master or node, polices its own traffic.
var hostLimiter = speedlimit.New()

// speedSessions reads the tunnel sessions the speed limit follows; tests substitute their own.
var speedSessions = struct {
	openvpn func() map[string][]netip.Prefix
	l2tp    func() map[string][]string
}{
	openvpn: func() map[string][]netip.Prefix { return openvpn.GetManager().SessionAddresses() },
	l2tp:    func() map[string][]string { return l2tp.GetManager().SessionInterfaces() },
}

// SpeedService keeps the host's speed table in step with its limited users.
type SpeedService struct {
	inboundService InboundService
}

var (
	speedSyncMu  sync.Mutex
	lastSpeedErr string
)

// Sync polices exactly the limited users this host serves, on every engine it runs.
func (s *SpeedService) Sync() {
	speedSyncMu.Lock()
	defer speedSyncMu.Unlock()
	accounts, err := s.DesiredAccounts()
	if err == nil {
		err = hostLimiter.Apply(accounts)
	}
	s.routeLimitedUsers()
	// The same failure every few seconds would bury the log.
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg != "" && msg != lastSpeedErr {
		logger.Warning("speed limit:", msg)
	}
	lastSpeedErr = msg
}

// coreUser is a limited user as the routes in Xray's config name one: by email, per inbound.
type coreUser struct {
	Id         int
	Email, Tag string
}

// coreLimitedUsers are those the core's config was last built with.
var coreLimitedUsers map[coreUser]bool

// applySpeedRoutes brings the running core in step with the config, through its API where that
// can; a core that is down is started with the routes in place. Tests substitute their own.
var applySpeedRoutes = func() {
	process := currentXrayProcess()
	if process == nil || !process.IsRunning() {
		return
	}
	service := &XrayService{}
	if err := service.RestartXray(false); err != nil {
		logger.Warning("speed limit: routing limited users in Xray:", err)
		service.SetToNeedReconcile()
	}
}

// routeLimitedUsers rebuilds the core's config when it serves a limited user that config has no
// route for: a limit just set, a plan renewed, a user renamed or given another inbound.
func (s *SpeedService) routeLimitedUsers() {
	var rows []coreUser
	if err := database.GetDB().Table("clients").Select("clients.id AS id, clients.email AS email, inbounds.tag AS tag").
		Joins("JOIN client_inbounds ON client_inbounds.client_id = clients.id").
		Joins("JOIN inbounds ON inbounds.id = client_inbounds.inbound_id").
		Joins("LEFT JOIN client_traffics ON client_traffics.email = clients.email").
		Where("clients.speed_limit > 0 AND clients.enable = ? AND inbounds.enable = ? AND inbounds.node_id IS NULL", true, true).
		Where("client_traffics.enable = ? OR client_traffics.enable IS NULL", true).
		Where("inbounds.protocol NOT IN ?", enginesOutsideCore).
		Scan(&rows).Error; err != nil {
		logger.Warning("speed limit: reading the limited users of Xray:", err)
		return
	}
	next, unrouted := make(map[coreUser]bool, len(rows)), false
	for _, u := range rows {
		next[u] = true
		unrouted = unrouted || !coreLimitedUsers[u]
	}
	coreLimitedUsers = next
	if unrouted {
		applySpeedRoutes()
	}
}

// DesiredAccounts lists every limited user with the tunnel addresses and interfaces this host carries for it.
func (s *SpeedService) DesiredAccounts() ([]speedlimit.Account, error) {
	var rows []model.ClientRecord
	if err := database.GetDB().Select("id", "email", "speed_limit").
		Where("speed_limit > 0 AND enable = ?", true).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	accounts := make([]speedlimit.Account, len(rows))
	byEmail, byFolded := make(map[string]int, len(rows)), make(map[string]int, len(rows))
	for i, r := range rows {
		accounts[i] = speedlimit.Account{ID: r.Id, Mbps: r.SpeedLimit}
		byEmail[r.Email], byFolded[strings.ToLower(r.Email)] = i, i
	}
	accountOf := func(email string) *speedlimit.Account {
		if i, ok := byEmail[email]; ok {
			return &accounts[i]
		}
		if i, ok := byFolded[strings.ToLower(email)]; ok {
			if same, err := SameUser(database.GetDB(), rows[i].Email, email); err == nil && same {
				return &accounts[i]
			}
		}
		return nil
	}
	addAddrs := func(email string, addrs []netip.Prefix) {
		if a := accountOf(email); a != nil {
			a.Addrs = append(a.Addrs, addrs...)
		}
	}
	wg, err := s.inboundService.DesiredWireGuardInstances()
	if err != nil {
		return nil, err
	}
	for _, inst := range wg {
		for _, peer := range inst.Peers {
			addAddrs(peer.Name, peer.AllowedIPs)
		}
	}
	awg, err := s.inboundService.DesiredAmneziaWGInstances()
	if err != nil {
		return nil, err
	}
	// Only a kernel-mode AmneziaWG forwards in the kernel; the embedded one rides Xray's marks.
	for _, inst := range awg {
		if !inst.KernelMode {
			continue
		}
		for _, peer := range inst.Peers {
			var addrs []netip.Prefix
			for _, raw := range peer.AllowedIPs {
				if p, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil {
					addrs = append(addrs, p)
				}
			}
			addAddrs(peer.Email, addrs)
		}
	}
	for email, addrs := range speedSessions.openvpn() {
		addAddrs(email, addrs)
	}
	for email, ifaces := range speedSessions.l2tp() {
		if a := accountOf(email); a != nil {
			a.Ifaces = append(a.Ifaces, ifaces...)
		}
	}
	return accounts, nil
}

var speedKick = make(chan struct{}, 1)

// KickSpeedSync asks for a sync soon; any number of kicks before it runs make one.
func KickSpeedSync() {
	select {
	case speedKick <- struct{}{}:
	default:
	}
}

// RunSpeedKicks syncs after every kick until the panel stops; a session that just came up
// is policed now rather than at the next tick.
func (s *SpeedService) RunSpeedKicks() {
	for range speedKick {
		s.Sync()
	}
}
