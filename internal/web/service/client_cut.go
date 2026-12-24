package service

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"os/exec"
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

// The core ends no session when it drops a client: the credential goes, the connections it was
// serving stay. Replacing the process ended them, and everybody else's with them. The kernel can
// close just the client's: they come from the addresses the core counts it online at, to the
// ports of the inbounds that served it. The process is replaced only for what that leaves over.

const (
	cutCommandTimeout = 10 * time.Second
	// The core takes a moment to notice that a connection was closed under it.
	cutSettles = 1500 * time.Millisecond
	// A client the core counts nowhere, as behind a loopback tunnel, shows by its traffic.
	cutWatches = 3 * time.Second
	// ss takes its filter as arguments; a client with more addresses than this is cut in rounds.
	cutAddressesAtOnce = 64
)

// clientCuts are the clients whose sessions are to be ended, with the configs that served them.
var clientCuts struct {
	sync.Mutex
	waiting map[string][]*xray.Config
	running bool
}

// clientCutter is what a cut needs of the core and the kernel; tests substitute their own.
type clientCutter struct {
	online func() (users []xray.OnlineUser, supported bool, err error)
	// served are the ports of the inbounds each client may still use.
	served  func(emails []string) (map[string][]int, error)
	traffic func() ([]*xray.ClientTraffic, error)
	closed  func(ports []int, addresses []netip.Addr) error
	pause   func(time.Duration)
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
		clientCuts.waiting = map[string][]*xray.Config{}
	}
	for _, email := range emails {
		if !slices.Contains(clientCuts.waiting[email], config) {
			clientCuts.waiting[email] = append(clientCuts.waiting[email], config)
		}
	}
	if !clientCuts.running {
		clientCuts.running = true
		common.GoRecover("client-cuts", runClientCuts)
	}
}

func runClientCuts() {
	for {
		// A bulk change asks for its clients one by one; they go together.
		time.Sleep(200 * time.Millisecond)
		clientCuts.Lock()
		waiting := clientCuts.waiting
		clientCuts.waiting = nil
		if len(waiting) == 0 {
			clientCuts.running = false
			clientCuts.Unlock()
			return
		}
		clientCuts.Unlock()
		if process := currentXrayProcess(); process == nil || !process.IsRunning() {
			continue
		}
		if left := newClientCutter().cut(waiting); len(left) > 0 {
			logger.Infof("restarting Xray to end the sessions of %d client(s) that could not be closed one by one", len(left))
			service := XrayService{}
			service.SetToNeedRestart()
			service.ApplyPendingRestart()
		}
	}
}

func newClientCutter() *clientCutter {
	service := &XrayService{}
	api := &xray.XrayAPI{}
	return &clientCutter{
		online: service.GetOnlineUsers,
		served: portsStillServed,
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
		closed: closeConnections,
		pause:  time.Sleep,
	}
}

// cut closes the connections of every client waiting and returns those that are connected still.
func (c *clientCutter) cut(waiting map[string][]*xray.Config) (left []string) {
	emails := slices.Sorted(maps.Keys(waiting))
	addresses, err := c.addresses(emails)
	if err != nil {
		return emails
	}
	served, err := c.served(emails)
	if err != nil {
		return emails
	}
	for _, email := range emails {
		ports := slices.DeleteFunc(servedPorts(waiting[email], email), func(port int) bool { return slices.Contains(served[email], port) })
		if err := c.closed(ports, addresses[email]); err != nil {
			logger.Debug("closing the connections of", email, ":", err)
		}
	}
	// A client another inbound still serves is connected by right, and cannot be told apart there.
	emails = slices.DeleteFunc(emails, func(email string) bool { return len(served[email]) > 0 })
	if len(emails) == 0 {
		return nil
	}
	c.pause(cutSettles)
	if _, err := c.traffic(); err != nil {
		return emails
	}
	c.pause(cutWatches)
	moved, err := c.traffic()
	if err != nil {
		return emails
	}
	if addresses, err = c.addresses(emails); err != nil {
		return emails
	}
	for _, email := range emails {
		moving := slices.ContainsFunc(moved, func(t *xray.ClientTraffic) bool { return t.Email == email && t.Up+t.Down > 0 })
		if moving || len(addresses[email]) > 0 {
			left = append(left, email)
		}
	}
	return left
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

func portsStillServed(emails []string) (map[string][]int, error) {
	out := map[string][]int{}
	for _, batch := range chunkStrings(emails, sqlInChunk) {
		var rows []struct {
			Email string
			Port  int
		}
		if err := database.GetDB().Table("clients").Select("clients.email AS email, inbounds.port AS port").
			Joins("JOIN client_inbounds ON client_inbounds.client_id = clients.id").
			Joins("JOIN inbounds ON inbounds.id = client_inbounds.inbound_id").
			Joins("LEFT JOIN client_traffics ON client_traffics.email = clients.email").
			Where("clients.email IN ? AND clients.enable = ? AND inbounds.enable = ? AND inbounds.node_id IS NULL", batch, true, true).
			Where("client_traffics.enable = ? OR client_traffics.enable IS NULL", true).
			Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.Email] = append(out[r.Email], r.Port)
		}
	}
	return out, nil
}

// servedPorts are the ports of the inbounds that served a client in any of the configs.
func servedPorts(configs []*xray.Config, email string) []int {
	var ports []int
	for _, config := range configs {
		if config == nil {
			continue
		}
		for _, inbound := range config.InboundConfigs {
			if inbound.Port > 0 && !slices.Contains(ports, inbound.Port) && inboundServes(inbound, email) {
				ports = append(ports, inbound.Port)
			}
		}
	}
	return ports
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

// closeConnections has the kernel close every TCP connection from these addresses to these local
// ports. Others behind the same address lose theirs too, and connect again at once.
func closeConnections(ports []int, addresses []netip.Addr) error {
	if len(ports) == 0 || len(addresses) == 0 {
		return nil
	}
	for batch := range slices.Chunk(addresses, cutAddressesAtOnce) {
		if err := killConnections(connectionFilter(ports, batch)); err != nil {
			return err
		}
	}
	return nil
}

func killConnections(filter []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), cutCommandTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ss", append([]string{"-K", "-H", "-t", "-n"}, filter...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ss: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// endInboundSessions closes what a local inbound that is off or gone still carries: dropping it
// closes the core's listener and leaves every open connection running. Tests substitute their own.
var endInboundSessions = func(ib *model.Inbound) {
	process := currentXrayProcess()
	if runtime.GOOS != "linux" || process == nil || !process.IsRunning() || ib.Port <= 0 {
		return
	}
	filter := []string{"sport", "=", fmt.Sprintf(":%d", ib.Port)}
	// Another inbound may have the same port on another address.
	if listen, err := netip.ParseAddr(strings.Trim(ib.Listen, "[]")); err == nil && !listen.IsUnspecified() {
		src := listen.String()
		if listen.Is6() {
			src = "[" + src + "]"
		}
		filter = append(filter, "and", "src", src)
	} else if ib.Listen != "" && err != nil {
		return
	}
	if err := killConnections(filter); err != nil {
		logger.Warningf("inbound %s is off, and its open connections could not be closed: %v", ib.Tag, err)
	}
}

// connectionFilter is ss's filter for connections from any of the addresses to any of the ports.
func connectionFilter(ports []int, addresses []netip.Addr) []string {
	either := func(terms []string) []string {
		out := []string{"("}
		for i, term := range terms {
			if i > 0 {
				out = append(out, "or")
			}
			out = append(out, strings.Fields(term)...)
		}
		return append(out, ")")
	}
	var local, remote []string
	for _, port := range ports {
		local = append(local, fmt.Sprintf("sport = :%d", port))
	}
	for _, a := range addresses {
		if a.Is6() {
			remote = append(remote, fmt.Sprintf("dst [%s]", a))
		} else {
			remote = append(remote, fmt.Sprintf("dst %s", a))
		}
	}
	return slices.Concat(either(local), []string{"and"}, either(remote))
}
