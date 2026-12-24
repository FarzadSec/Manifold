package service

import (
	"encoding/json"
	"maps"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// The core goes on serving the connections of a client it dropped. The kernel closes those from
// the client's addresses; replacing the core, which ends everybody's, is for what is left.

const (
	cutCommandTimeout = 10 * time.Second
	// The core takes a moment to notice that a connection was closed under it.
	cutSettles = 1500 * time.Millisecond
	// A client the core counts nowhere, as behind a loopback tunnel, shows by its traffic.
	cutWatches = 3 * time.Second
	// A bulk change asks for its clients one by one; they go together.
	cutGathers = 200 * time.Millisecond
	// A restart the core refused, for a port that is taken say, is tried again after this.
	cutRetries = 30 * time.Second
)

// tunnelEnd is where a tunnel that ends on this host hands its connections over from.
var tunnelEnd = []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1}), netip.IPv6Loopback()}

// droppedClient is what may still carry a client's sessions: the core that dropped it, and the
// configs that core served it with.
type droppedClient struct {
	process *xray.Process
	configs []*xray.Config
}

// clientCuts are the clients whose sessions are to be ended.
var clientCuts struct {
	sync.Mutex
	waiting map[string]droppedClient
	running bool
}

// carrier is an inbound that served a client. The kernel closes what its TCP listener accepted;
// hidden sessions, over UDP or a unix socket, end with the core alone.
type carrier struct {
	tag    string
	listen netip.AddrPort
	tcp    bool
	hidden bool
}

// clientCutter is what a cut needs of the core and the kernel; tests substitute their own.
type clientCutter struct {
	online func() (users []xray.OnlineUser, supported bool, err error)
	// served are the inbounds of the core each client may still use, by tag.
	served  func(emails []string) (map[string][]string, error)
	traffic func() ([]*xray.ClientTraffic, error)
	closed  func(listeners []netip.AddrPort, from []netip.Addr) error
	// closedAll closes the connections of everybody the listeners accepted.
	closedAll func(listeners []netip.AddrPort) error
	pause     func(time.Duration)
}

// canCutClients reports whether the core says where its clients are connected from, without which
// neither the connections to close nor whether that worked is known.
func canCutClients(process *xray.Process) bool {
	return runtime.GOOS == "linux" && process != nil && process.OnlineAPISupport() == xray.OnlineAPISupported
}

// endDroppedClients ends the live sessions of clients the core just stopped serving, as
// restartXrayOnClientDisable asks for. True means that only replacing the process can.
func endDroppedClients(emails ...string) (needRestart bool) {
	return endClientsOf(runningConfig(), emails)
}

func runningConfig() *xray.Config {
	if process := currentXrayProcess(); process != nil {
		return process.GetConfig()
	}
	return nil
}

// endPushedOff is endDroppedClients for an edited inbound. A node keeps the default of the
// setting, so there the master that pushed the edit decides.
func (s *InboundService) endPushedOff(emails []string) (needRestart bool) {
	if !s.FromNodeSync {
		return endDroppedClients(emails...)
	}
	return s.EndsDropped && endConnected(runningConfig(), emails)
}

// endClientsOf is endDroppedClients for clients that config, already replaced, was serving.
func endClientsOf(config *xray.Config, emails []string) (needRestart bool) {
	on, err := (&SettingService{}).GetRestartXrayOnClientDisable()
	if err != nil {
		logger.Warning("get RestartXrayOnClientDisable failed:", err)
	}
	return on && endConnected(config, emails)
}

func endConnected(config *xray.Config, emails []string) (needRestart bool) {
	connected := connectedClients(emails)
	if len(connected) == 0 {
		return false
	}
	if !canCutClients(currentXrayProcess()) {
		return true
	}
	requestClientCut(config, connected)
	return false
}

func requestClientCut(config *xray.Config, emails []string) {
	clientCuts.Lock()
	defer clientCuts.Unlock()
	if clientCuts.waiting == nil {
		clientCuts.waiting = map[string]droppedClient{}
	}
	process := currentXrayProcess()
	for _, email := range emails {
		dropped := clientCuts.waiting[email]
		if dropped.process != process {
			dropped = droppedClient{process: process}
		}
		if !slices.Contains(dropped.configs, config) {
			dropped.configs = append(dropped.configs, config)
		}
		clientCuts.waiting[email] = dropped
	}
	if !clientCuts.running {
		clientCuts.running = true
		common.GoRecover("client-cuts", runClientCuts)
	}
}

func runClientCuts() {
	for wait := cutGathers; ; {
		time.Sleep(wait)
		wait = cutGathers
		process := currentXrayProcess()
		clientCuts.Lock()
		if len(clientCuts.waiting) == 0 {
			clientCuts.running = false
			clientCuts.Unlock()
			return
		}
		waiting := map[string][]*xray.Config{}
		for email, dropped := range clientCuts.waiting {
			// A core that was replaced since took the client's sessions with it.
			if dropped.process == process {
				waiting[email] = dropped.configs
			}
		}
		clientCuts.waiting = nil
		clientCuts.Unlock()
		if len(waiting) == 0 || process == nil || !process.IsRunning() {
			continue
		}
		left := newClientCutter().cut(waiting)
		if len(left) == 0 {
			continue
		}
		logger.Infof("restarting Xray to end the sessions of %d client(s) that could not be closed one by one", len(left))
		if err := (&XrayService{}).replaceCore(process); err != nil {
			logger.Warningf("the sessions of %d dropped client(s) go on, Xray could not be restarted: %v", len(left), err)
			wait = cutRetries
			for _, email := range left {
				for _, config := range waiting[email] {
					requestClientCut(config, []string{email})
				}
			}
		}
	}
}

func newClientCutter() *clientCutter {
	service := &XrayService{}
	api := &xray.XrayAPI{}
	return &clientCutter{
		online: service.GetOnlineUsers,
		served: func(emails []string) (map[string][]string, error) {
			inbounds, err := servingInbounds(emails)
			tags := map[string][]string{}
			for _, ib := range inbounds {
				tags[ib.Email] = append(tags[ib.Email], ib.Tag)
			}
			return tags, err
		},
		traffic: func() ([]*xray.ClientTraffic, error) {
			process := currentXrayProcess()
			if process == nil {
				return nil, common.NewError("xray is not running")
			}
			if err := api.Init(process.GetAPIPort()); err != nil {
				return nil, err
			}
			defer api.Close()
			if api.StatsLastValues == nil {
				api.StatsLastValues = map[string]int64{}
			}
			_, clients, err := api.GetTraffic()
			return clients, err
		},
		closed:    closeConnections,
		closedAll: closeEveryConnection,
		pause:     time.Sleep,
	}
}

// cut closes the connections of every client waiting and returns those whose sessions only the
// core's end can end. Each step reaches further than the one before, the restart furthest.
func (c *clientCutter) cut(waiting map[string][]*xray.Config) (left []string) {
	emails, carriers := slices.Sorted(maps.Keys(waiting)), map[string][]carrier{}
	for email, configs := range waiting {
		carriers[email] = carriersOf(configs, email)
	}
	addresses, err := c.addresses(emails)
	if err != nil {
		return emails
	}
	dropped, err := c.unserved(emails, carriers)
	if err != nil {
		return emails
	}
	for _, email := range emails {
		if err := c.closed(tcpListeners(carriers[email]), addresses[email]); err != nil {
			logger.Debug("closing the connections of", email, ":", err)
		}
	}
	left, seen := c.connected(dropped)
	// What is left comes through a tunnel that ends here or a proxy that hands on its address.
	for _, everybody := range []bool{false, true} {
		if left, err = c.unserved(left, carriers); err != nil || len(left) == 0 {
			return left
		}
		var listeners []netip.AddrPort
		for _, email := range left {
			on := tcpListeners(carriers[email])
			hidden := slices.ContainsFunc(carriers[email], func(of carrier) bool { return of.hidden })
			// Closing everybody's connections would not reach this one: the core has to end.
			if len(on) == 0 || hidden && (everybody || len(seen[email]) > 0) {
				return left
			}
			listeners = append(listeners, on...)
		}
		if everybody {
			err = c.closedAll(listeners)
		} else {
			err = c.closed(listeners, tunnelEnd)
		}
		if err != nil {
			logger.Debug("closing the connections of clients behind a tunnel or proxy:", err)
			return left
		}
		left, seen = c.connected(left)
	}
	left, _ = c.unserved(left, carriers)
	return left
}

// unserved returns those of emails that no inbound of the core serves any more, all of them when
// that cannot be read, and takes the inbounds that serve a client again off its carriers.
func (c *clientCutter) unserved(emails []string, carriers map[string][]carrier) ([]string, error) {
	served, err := c.served(emails)
	if err != nil {
		return emails, err
	}
	var gone []string
	for _, email := range emails {
		carriers[email] = slices.DeleteFunc(carriers[email], func(of carrier) bool { return slices.Contains(served[email], of.tag) })
		// A client another inbound serves is connected by right, and cannot be told apart there.
		if len(served[email]) == 0 {
			gone = append(gone, email)
		}
	}
	return gone, nil
}

// connected returns those of emails that the core still counts online or moves traffic for, all
// of them when it does not say, and the addresses it counts them at.
func (c *clientCutter) connected(emails []string) (left []string, seen map[string][]netip.Addr) {
	if len(emails) == 0 {
		return nil, nil
	}
	c.pause(cutSettles)
	if _, err := c.traffic(); err != nil {
		return emails, nil
	}
	c.pause(cutWatches)
	moved, err := c.traffic()
	if err != nil {
		return emails, nil
	}
	seen, err = c.addresses(emails)
	if err != nil {
		return emails, nil
	}
	for _, email := range emails {
		moving := slices.ContainsFunc(moved, func(t *xray.ClientTraffic) bool { return t.Email == email && t.Up+t.Down > 0 })
		if moving || len(seen[email]) > 0 {
			left = append(left, email)
		}
	}
	return left, seen
}

func (c *clientCutter) addresses(emails []string) (map[string][]netip.Addr, error) {
	users, supported, err := c.online()
	if err != nil || !supported {
		return nil, common.NewError("the core does not say who is connected:", err)
	}
	out := map[string][]netip.Addr{}
	for _, u := range users {
		if !slices.Contains(emails, u.Email) {
			continue
		}
		for _, ip := range u.IPs {
			if addr, err := netip.ParseAddr(strings.Trim(ip.IP, "[]")); err == nil {
				out[u.Email] = append(out[u.Email], addr.Unmap())
			}
		}
	}
	return out, nil
}

// enginesOutsideCore serve their clients without Xray, which knows nothing of their sessions.
var enginesOutsideCore = []model.Protocol{model.WireGuard, model.OpenVPN, model.L2TP, model.MTProto, model.Browser}

// servingInbound is a local inbound of the core that a client may use right now.
type servingInbound struct {
	Email, Tag, Listen string
	Id, Port           int
}

func servingInbounds(emails []string) ([]servingInbound, error) {
	var out []servingInbound
	for _, batch := range chunkStrings(emails, sqlInChunk) {
		var rows []servingInbound
		if err := database.GetDB().Table("clients").
			Select("clients.email AS email, inbounds.id AS id, inbounds.tag AS tag, inbounds.listen AS listen, inbounds.port AS port").
			Joins("JOIN client_inbounds ON client_inbounds.client_id = clients.id").
			Joins("JOIN inbounds ON inbounds.id = client_inbounds.inbound_id").
			Joins("LEFT JOIN client_traffics ON client_traffics.email = clients.email").
			Where("clients.email IN ? AND clients.enable = ? AND inbounds.enable = ? AND inbounds.node_id IS NULL", batch, true, true).
			Where("client_traffics.enable = ? OR client_traffics.enable IS NULL", true).
			Where("inbounds.protocol NOT IN ?", enginesOutsideCore).
			Order("inbounds.id").Scan(&rows).Error; err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

// carriersOf are the inbounds that served a client in any of the configs.
func carriersOf(configs []*xray.Config, email string) []carrier {
	var out []carrier
	for _, config := range configs {
		if config == nil {
			continue
		}
		for i := range config.InboundConfigs {
			inbound := &config.InboundConfigs[i]
			if !inboundServes(*inbound, email) {
				continue
			}
			transports := configTransports(inbound)
			of := carrier{tag: inbound.Tag, tcp: transports&transportTCP != 0, hidden: transports&transportUDP != 0}
			if address, ok := listenAddress(configListen(inbound.Listen)); ok && inbound.Port > 0 {
				of.listen = netip.AddrPortFrom(address, uint16(inbound.Port))
			} else {
				of.tcp, of.hidden = false, true
			}
			if !slices.Contains(out, of) {
				out = append(out, of)
			}
		}
	}
	return out
}

func tcpListeners(carriers []carrier) (listeners []netip.AddrPort) {
	for _, of := range carriers {
		if of.tcp && !slices.Contains(listeners, of.listen) {
			listeners = append(listeners, of.listen)
		}
	}
	return listeners
}

// listenAddress reads an inbound's listen field, false when it is no address but a unix socket.
func listenAddress(listen string) (netip.Addr, bool) {
	if isAnyListen(listen) {
		return netip.IPv4Unspecified(), true
	}
	address, err := netip.ParseAddr(strings.Trim(listen, "[]"))
	return address, err == nil
}

func inboundServes(inbound xray.InboundConfig, email string) bool {
	// Most inbounds do not name the client at all, and parsing them all is what costs.
	if !strings.Contains(string(inbound.Settings), email) {
		return false
	}
	var settings struct {
		Clients []struct {
			Email string `json:"email"`
		} `json:"clients"`
		Users []struct {
			Email string `json:"email"`
		} `json:"users"`
		Accounts []struct {
			User string `json:"user"`
		} `json:"accounts"`
	}
	if json.Unmarshal(inbound.Settings, &settings) != nil {
		return false
	}
	for _, c := range append(settings.Clients, settings.Users...) {
		if c.Email == email {
			return true
		}
	}
	for _, a := range settings.Accounts {
		if a.User == email {
			return true
		}
	}
	return false
}

// closeConnections has the kernel close the TCP connections these listeners accepted from these
// addresses. Others behind the same address lose theirs too, and connect again at once.
func closeConnections(listeners []netip.AddrPort, addresses []netip.Addr) error {
	if len(listeners) == 0 || len(addresses) == 0 {
		return nil
	}
	from := map[netip.Addr]bool{}
	for _, a := range addresses {
		from[a] = true
	}
	_, err := xray.CloseConnections(listeners, from)
	return err
}

func closeEveryConnection(listeners []netip.AddrPort) error {
	_, err := xray.CloseConnections(listeners, nil)
	return err
}

// endInboundSessions closes what a local inbound that is off or gone still carries: the core ends
// the sessions of the UDP socket it closes, and none a TCP listener accepted. Tests substitute it.
var endInboundSessions = func(ib *model.Inbound) {
	process := currentXrayProcess()
	if runtime.GOOS != "linux" || process == nil || !process.IsRunning() || ib.Port <= 0 {
		return
	}
	if slices.Contains(enginesOutsideCore, ib.Protocol) || inboundTransports(ib.Protocol, ib.StreamSettings, ib.Settings)&transportTCP == 0 {
		return
	}
	listen, ok := listenAddress(ib.Listen)
	if !ok {
		return
	}
	if err := closeEveryConnection([]netip.AddrPort{netip.AddrPortFrom(listen, uint16(ib.Port))}); err != nil {
		logger.Warningf("inbound %s is off, and its open connections could not be closed: %v", ib.Tag, err)
	}
}
