package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"math/rand/v2"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
)

// Who sets up the other end of a tunnel made from a test's result.
const (
	BenchOtherRelay = "relay"
	BenchOtherLink  = "link"
	BenchOtherCode  = "code"
)

const (
	// benchGrantFor is how long after a test its link's maker lets the other server set up an end.
	benchGrantFor = time.Hour
	// benchGrantTunnels is how many tunnels one test may leave on the maker's server.
	benchGrantTunnels = 5
)

// benchGrant is the leave a link's maker gave the test's other server, held in memory: to
// set up here the mirror of an end the test's catalogue can build, aimed at that server.
type benchGrant struct {
	id    string
	token string
	self  tunnel.BenchSide
	peer  tunnel.BenchSide
	port  int
	until time.Time
	// made are the tunnels set up under it, by pair id.
	made map[string]int
}

// benchPartner is that leave as the server that may use it holds it.
type benchPartner struct {
	id    string
	peer  benchPeer
	self  tunnel.BenchSide
	other tunnel.BenchSide
	until time.Time
}

func (b *benchState) grantLocked() *benchGrant {
	if b.grant != nil && b.now().After(b.grant.until) {
		b.grant = nil
	}
	return b.grant
}

func (b *benchState) partnerLocked() *benchPartner {
	if b.partner != nil && b.now().After(b.partner.until) {
		b.partner = nil
	}
	return b.partner
}

func (b *benchState) grantViewLocked() *TunnelBenchGrant {
	if g := b.grantLocked(); g != nil {
		return &TunnelBenchGrant{Id: g.id, Until: g.until.UnixMilli(), Peer: firstNonEmpty(g.peer.Addr4, g.peer.Addr6), Given: true}
	}
	if p := b.partnerLocked(); p != nil {
		return &TunnelBenchGrant{Id: p.id, Until: p.until.UnixMilli(), Peer: firstNonEmpty(p.other.Addr4, p.other.Addr6)}
	}
	return nil
}

// TunnelBenchCreateRequest makes a tunnel out of one result of a test, with the settings
// that result was measured with.
type TunnelBenchCreateRequest struct {
	Id           string `json:"id" example:"5d1c0a9e7b2f4c11a0e3d8f6"`
	Key          string `json:"key" example:"reverse:tcpmux"`
	Name         string `json:"name" example:"uk-relay"`
	ForwardsText string `json:"forwardsText" example:"443, 51820/udp"`
	// Other says who sets up the other end: a managed relay, the test's other server by its
	// link's leave, or its admin with the pairing code.
	Other   string `json:"other" example:"link"`
	RelayId int    `json:"relayId" example:"0"`
}

// TunnelBenchCreated is the tunnel made, with the pairing code when the other end is still to be made.
type TunnelBenchCreated struct {
	Tunnel  TunnelView `json:"tunnel"`
	Other   string     `json:"other" example:"link"`
	Code    string     `json:"code,omitempty" example:""`
	Address string     `json:"address,omitempty" example:"203.0.113.10"`
}

// TunnelBenchEnds is how both ends of such a tunnel are doing; Remote is empty when the
// other server cannot be asked from here.
type TunnelBenchEnds struct {
	Local  *tunnel.TunnelStatus `json:"local,omitempty"`
	Remote *tunnel.TunnelStatus `json:"remote,omitempty"`
	// RemoteKnown says the other server can be asked, whether or not it answered.
	RemoteKnown bool   `json:"remoteKnown" example:"true"`
	RemoteError string `json:"remoteError,omitempty" example:""`
	// Port is the tunnel port the end of role Listener waits on, 0 for a kernel link.
	Port     int    `json:"port" example:"61022"`
	Listener string `json:"listener,omitempty" example:"server"`
}

// Create makes a tunnel from one result of a finished test and has its other end made.
func (s TunnelBenchService) Create(req TunnelBenchCreateRequest) (*TunnelBenchCreated, error) {
	return s.state().create(req)
}

// Created says whether both ends of a tunnel made from a test came up.
func (s TunnelBenchService) Created(id int) (*TunnelBenchEnds, error) { return s.state().created(id) }

func (b *benchState) reportByID(id string) (*TunnelBenchReport, error) {
	b.mu.Lock()
	last := b.last
	b.mu.Unlock()
	if last != nil && last.Id == id {
		r := copyReport(*last)
		return &r, nil
	}
	row := &model.TunnelBench{}
	if err := database.GetDB().Where("bench_id = ?", id).Order("id desc").First(row).Error; err != nil {
		return nil, common.NewError("this test is no longer in the history")
	}
	var r TunnelBenchReport
	if err := json.Unmarshal([]byte(row.Report), &r); err != nil {
		return nil, fmt.Errorf("tunnel test %s: %w", id, err)
	}
	return &r, nil
}

// sidesOf are the two servers of a test as its report names them; reports before 0.28 keep
// only the other's address, and this server's is looked up again.
func (b *benchState) sidesOf(r *TunnelBenchReport) (self, other tunnel.BenchSide) {
	self = tunnel.BenchSide{Role: r.Role, Addr4: r.Addr4, Addr6: r.Addr6}
	other = tunnel.BenchSide{Role: tunnel.Opposite(r.Role), Addr4: r.PeerAddr4, Addr6: r.PeerAddr6}
	if self.Addr4 == "" && self.Addr6 == "" {
		self.Addr4, self.Addr6 = b.addrs()
	}
	if other.Addr4 == "" && other.Addr6 == "" {
		if a, err := netip.ParseAddr(r.Peer); err == nil && a.Is4() {
			other.Addr4 = r.Peer
		} else {
			other.Addr6 = r.Peer
		}
	}
	return self, other
}

// benchPlace is where a tunnel made from a result lives: its port and its tunnel addresses.
type benchPlace struct {
	Port int          `json:"port"`
	Net4 netip.Prefix `json:"net4"`
	Net6 netip.Prefix `json:"net6"`
}

// benchTunnel is this server's end of a result as a tunnel of its own.
func benchTunnel(c tunnel.BenchCandidate, place benchPlace, self, other tunnel.BenchSide, pairID, token, name string, forwards []tunnel.PortForward) (tunnel.Tunnel, error) {
	slot := tunnel.BenchSlot{TunnelPort: place.Port, ForwardPort: 1, BenchPort: 1, Inner4: place.Net4, Inner6: place.Net6}
	mine, _, err := tunnel.BuildBenchPair(c, slot, self, other, pairID, token)
	if err != nil {
		return mine, err
	}
	mine.Name, mine.DevName = name, ""
	mine.Settings.Forwards = forwards
	mine.Settings.PublicAddr, mine.Settings.PeerAddr = firstNonEmpty(self.Addr4, self.Addr6), firstNonEmpty(other.Addr4, other.Addr6)
	if c.NeedsIPv6() {
		mine.Settings.PublicAddr, mine.Settings.PeerAddr = self.Addr6, other.Addr6
	}
	if mine.Settings.Key != 0 {
		// The MTU was measured with a key's four bytes, and a key keeps two GRE links apart.
		mine.Settings.Key = crc32.ChecksumIEEE([]byte(pairID)) | 1
	}
	return tunnel.Normalize(mine)
}

// usedPrefixes are the networks a new tunnel's addresses must stay off on this server.
func (s *TunnelService) usedPrefixes() []netip.Prefix {
	var used []netip.Prefix
	var ends []model.TunnelEnd
	database.GetDB().Find(&ends)
	for i := range ends {
		if t, err := tunnelFromRow(&ends[i]); err == nil {
			if p, err := netip.ParsePrefix(t.Settings.LocalIP); err == nil {
				used = append(used, p.Masked())
			}
		}
	}
	var inbounds []*model.Inbound
	database.GetDB().Where("protocol IN ? AND node_id IS NULL", tunnelProtocols).Find(&inbounds)
	for _, ib := range inbounds {
		used = append(used, tunnelSubnets(ib)...)
	}
	return append(used, hostNetworks()...)
}

func freeOf(used []netip.Prefix, p netip.Prefix) bool {
	return !slices.ContainsFunc(used, p.Overlaps)
}

// freeNets picks a /30 and a /126 no server of the pair uses.
func freeNets(used []netip.Prefix) (n4, n6 netip.Prefix, err error) {
	for i := range 16384 {
		if !n4.IsValid() {
			if p := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 80, byte(i / 64), byte(i % 64 * 4)}), 30); freeOf(used, p) {
				n4 = p
			}
		}
		if !n6.IsValid() {
			a := [16]byte{0xfd, 0x4d, 0x46, 0x80, 14: byte(i / 64), 15: byte(i % 64 * 4)}
			if p := netip.PrefixFrom(netip.AddrFrom16(a), 126); freeOf(used, p) {
				n6 = p
			}
		}
		if n4.IsValid() && n6.IsValid() {
			return n4, n6, nil
		}
	}
	return n4, n6, common.NewError("no free tunnel addresses are left in 10.80.0.0/16")
}

// tunnelPortFree says whether a new tunnel may use a port: no tunnel has it, whichever of
// its ends listens, and no group, inbound or other program of this server holds it.
func (s *TunnelService) tunnelPortFree(port int) bool {
	var ends []model.TunnelEnd
	database.GetDB().Find(&ends)
	for i := range ends {
		if t, err := tunnelFromRow(&ends[i]); err == nil && t.Settings.Port > 0 && (t.Settings.Port == port || tunnel.ReturnPort(t.Settings.Port) == port) {
			return false
		}
	}
	// BackPack 2's udp transport takes its port over TCP and UDP both, as this asks for any kind.
	probe := tunnel.Tunnel{
		Kind: tunnel.KindReverse, Role: tunnel.RoleServer,
		Settings: tunnel.TunnelSettings{Engine: tunnel.EngineV2, Port: port, Transport: "udp", Dialer: tunnel.RoleClient},
	}
	if s.checkConflicts(probe) != nil {
		return false
	}
	return tunnel.PortIdle(port)
}

// freeTunnelPorts lists ports free here, first those the test itself used: they are known to
// cross the path. In no order, so that a tunnel just deleted or tested rarely had the same.
func (s *TunnelService) freeTunnelPorts(testPort, want int) []int {
	var out []int
	try := func(port int) {
		if len(out) < want && port >= 1024 && port <= 65535 && !slices.Contains(out, port) && s.tunnelPortFree(port) {
			out = append(out, port)
		}
	}
	if testPort > 0 {
		for _, slot := range rand.Perm(tunnel.BenchSlots) {
			try(testPort + 1 + 2*slot)
		}
	}
	for i := 0; i < 200 && len(out) < want; i++ {
		try(20000 + rand.IntN(20000))
	}
	return out
}

func requestOf(t tunnel.Tunnel, relayID int) TunnelRequest {
	return TunnelRequest{Name: t.Name, Kind: t.Kind, Role: t.Role, Enable: true, RelayId: relayID, Settings: t.Settings}
}

// addPaired stores a new end under a pair id both servers already agreed on.
func (s *TunnelService) addPaired(pairID string, req TunnelRequest) (*model.TunnelEnd, tunnel.Tunnel, error) {
	t, err := s.normalizeRequest(0, pairID, req)
	if err != nil {
		return nil, t, err
	}
	row := &model.TunnelEnd{}
	if err := s.save(row, t, req.RelayId); err != nil {
		return nil, t, err
	}
	t.ID = row.Id
	s.RequestReconcile()
	return row, t, nil
}

func (b *benchState) create(req TunnelBenchCreateRequest) (*TunnelBenchCreated, error) {
	r, err := b.reportByID(req.Id)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(r.Results, func(x tunnel.BenchResult) bool { return x.Key == req.Key && x.State == tunnel.BenchOK })
	if at < 0 {
		return nil, common.NewErrorf("%q did not work in this test", req.Key)
	}
	cand := r.Results[at].BenchCandidate
	self, other := b.sidesOf(r)
	s := &TunnelService{}
	c := benchCreation{b: b, s: s, req: req, cand: cand, self: self, other: other, testPort: r.Port}
	c.pairID, c.token = tunnel.NewPairID(), tunnel.NewToken()
	if err := c.readForwards(); err != nil {
		return nil, err
	}
	switch req.Other {
	case BenchOtherRelay:
		return c.withRelay()
	case BenchOtherLink:
		return c.withLink(r.Id)
	case BenchOtherCode:
		return c.withCode()
	}
	return nil, common.NewError("choose who sets up the other end: a managed relay, the test's other server, or its admin with a pairing code")
}

// benchCreation is one tunnel being made from a result, on this server and the other.
type benchCreation struct {
	b           *benchState
	s           *TunnelService
	req         TunnelBenchCreateRequest
	cand        tunnel.BenchCandidate
	self, other tunnel.BenchSide
	testPort    int
	pairID      string
	token       string
	forwards    []tunnel.PortForward
}

func (c *benchCreation) build(place benchPlace) (tunnel.Tunnel, error) {
	return benchTunnel(c.cand, place, c.self, c.other, c.pairID, c.token, c.req.Name, c.forwards)
}

func (c *benchCreation) places(used []netip.Prefix, want int) ([]benchPlace, error) {
	n4, n6, err := freeNets(append(c.s.usedPrefixes(), used...))
	if err != nil {
		return nil, err
	}
	var out []benchPlace
	for _, port := range c.s.freeTunnelPorts(c.testPort, want) {
		out = append(out, benchPlace{Port: port, Net4: n4, Net6: n6})
	}
	if len(out) == 0 {
		return nil, common.NewError("no free port for the tunnel was found on this server")
	}
	return out, nil
}

// readForwards reads the ports as typed and makes every check a save makes, before anything
// is asked of the other server.
func (c *benchCreation) readForwards() error {
	places, err := c.places(nil, 1)
	if err != nil {
		return err
	}
	t, err := c.build(places[0])
	if err != nil {
		return common.NewError(err.Error())
	}
	check := c.s.Check(TunnelCheckRequest{Tunnel: requestOf(t, 0), ForwardsText: c.req.ForwardsText})
	if check.Error != "" {
		return common.NewError(check.Error)
	}
	c.forwards = check.Forwards
	return nil
}

func (c *benchCreation) withCode() (*TunnelBenchCreated, error) {
	places, err := c.places(nil, 1)
	if err != nil {
		return nil, err
	}
	t, err := c.build(places[0])
	if err != nil {
		return nil, common.NewError(err.Error())
	}
	row, t, err := c.s.addPaired(c.pairID, requestOf(t, 0))
	if err != nil {
		return nil, err
	}
	pairing, err := c.s.Pairing(row.Id, "")
	if err != nil {
		return nil, err
	}
	return &TunnelBenchCreated{Tunnel: viewOf(row, t), Other: BenchOtherCode, Code: pairing.Code, Address: pairing.Address}, nil
}

// withRelay has a managed relay make the other end. What the relay already uses is asked
// first; a port or network it still refuses is changed and offered again.
func (c *benchCreation) withRelay() (*TunnelBenchCreated, error) {
	if c.self.Role != tunnel.RoleClient {
		return nil, common.NewError("only the panel's own end of a tunnel can manage a relay")
	}
	views, err := c.s.RelayStatuses(c.req.RelayId)
	if err != nil {
		return nil, common.NewErrorf("the relay cannot be reached: %v", err)
	}
	var used []netip.Prefix
	taken := map[int]bool{}
	for _, v := range views {
		if p, err := netip.ParsePrefix(v.Settings.LocalIP); err == nil {
			used = append(used, p.Masked())
		}
		taken[v.Settings.Port] = true
	}
	places, err := c.places(used, 8)
	if err != nil {
		return nil, err
	}
	var last error
	for _, place := range places {
		if taken[place.Port] {
			continue
		}
		t, err := c.build(place)
		if err != nil {
			return nil, common.NewError(err.Error())
		}
		v, err := c.s.Add(requestOf(t, c.req.RelayId))
		if err == nil {
			return &TunnelBenchCreated{Tunnel: *v, Other: BenchOtherRelay}, nil
		}
		last = err
		if v != nil {
			// Saved here but refused there: a tunnel with one end is worse than none.
			if undo := c.s.Delete(v.Id); undo != nil && !strings.Contains(undo.Error(), "deleted here") {
				return nil, errors.Join(err, undo)
			}
			last = common.NewErrorf("the relay did not take its end: %s", strings.TrimPrefix(err.Error(), "saved here, but the relay was not updated: "))
		}
		var conflict *TunnelPortConflict
		if errors.As(err, &conflict) && conflict.Port != place.Port || conflict == nil && !strings.Contains(err.Error(), "port "+strconv.Itoa(place.Port)) {
			return nil, last
		}
	}
	if last == nil {
		last = common.NewError("no port is free on both servers for the tunnel")
	}
	return nil, last
}

// benchSetup asks the test's other server for its end of a result. It names a candidate and
// the settings measured; that server builds the end itself and picks a place free on both.
type benchSetup struct {
	Key      string               `json:"key"`
	Tuning   tunnel.BenchTuning   `json:"tuning"`
	PairID   string               `json:"pairId"`
	Token    string               `json:"token"`
	Name     string               `json:"name"`
	Forwards []tunnel.PortForward `json:"forwards"`
	Used     []string             `json:"used"`
	Ports    []int                `json:"ports"`
}

type benchPairRef struct {
	PairID string `json:"pairId"`
}

func (c *benchCreation) withLink(benchID string) (*TunnelBenchCreated, error) {
	c.b.mu.Lock()
	p := c.b.partnerLocked()
	c.b.mu.Unlock()
	if p == nil || p.id != benchID {
		return nil, common.NewError("the other server no longer lets this one set up its end; use the pairing code")
	}
	places, err := c.places(nil, 12)
	if err != nil {
		return nil, err
	}
	ask := benchSetup{Key: c.cand.Key, Tuning: c.cand.BenchTuning, PairID: c.pairID, Token: c.token, Name: c.req.Name, Forwards: c.forwards}
	for _, u := range c.s.usedPrefixes() {
		ask.Used = append(ask.Used, u.String())
	}
	for _, place := range places {
		ask.Ports = append(ask.Ports, place.Port)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var place benchPlace
	if err := p.peer.call(ctx, BenchPeerSetup, ask, &place); err != nil {
		if errors.Is(err, errBenchPeerGone) {
			return nil, common.NewError("the other server no longer lets this one set up its end; use the pairing code")
		}
		return nil, common.NewErrorf("the other server did not take its end: %v", err)
	}
	var t tunnel.Tunnel
	if !slices.Contains(ask.Ports, place.Port) || !fromPool(place.Net4, createdPool4, 30) || !fromPool(place.Net6, createdPool6, 126) {
		err = errors.New("the other server picked a port or addresses it was not offered")
	} else {
		t, err = c.build(place)
	}
	if err == nil {
		var row *model.TunnelEnd
		if row, t, err = c.s.addPaired(c.pairID, requestOf(t, 0)); err == nil {
			return &TunnelBenchCreated{Tunnel: viewOf(row, t), Other: BenchOtherLink}, nil
		}
	}
	_ = p.peer.call(ctx, BenchPeerUndo, benchPairRef{PairID: c.pairID}, nil)
	return nil, common.NewError(err.Error())
}

// peerGrant answers the test's other server after the test, by the leave its link gave it.
func (b *benchState) peerGrant(op string, body []byte) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	g := b.grantLocked()
	if g == nil {
		return nil, ErrTunnelBenchGone
	}
	s := &TunnelService{}
	if op == BenchPeerSetup {
		var ask benchSetup
		if err := json.Unmarshal(body, &ask); err != nil {
			return nil, err
		}
		return g.setup(s, ask)
	}
	var ref benchPairRef
	if err := json.Unmarshal(body, &ref); err != nil {
		return nil, err
	}
	id, ok := g.made[ref.PairID]
	if !ok {
		return nil, common.NewError("this test made no such tunnel here")
	}
	if op == BenchPeerUndo {
		delete(g.made, ref.PairID)
		return struct{}{}, s.Withdraw(ref.PairID)
	}
	for _, st := range s.Statuses() {
		if st.ID == id {
			return st, nil
		}
	}
	return tunnel.TunnelStatus{ID: id, State: tunnel.StateConnecting}, nil
}

// withinLeave holds the other server to services of this one: no machine behind it, and not the
// ports this server is run through, which its admin alone may forward.
func (s *TunnelService) withinLeave(forwards []tunnel.PortForward) error {
	kept := append(tunnel.PanelPorts(), [2]int{22, 22}, [2]int{reservedAPIPort(), reservedAPIPort()})
	if port, err := s.settingService.GetPort(); err == nil {
		kept = append(kept, [2]int{port, port})
	}
	for _, l := range tunnelListeners() {
		// Ubuntu has systemd listen for SSH since 22.10.
		if l.Port != 22 && slices.ContainsFunc(forwards, func(f tunnel.PortForward) bool { return f.TargetIn([2]int{l.Port, l.Port}) }) && slices.Contains([]string{"sshd", "systemd"}, programOf(l)) {
			kept = append(kept, [2]int{l.Port, l.Port})
		}
	}
	for _, f := range forwards {
		if strings.TrimSpace(f.Host) != "" {
			return common.NewErrorf("the leave of a test link covers this server alone, not %s behind it; use the pairing code", f.Host)
		}
		if f.TargetIn(kept...) {
			return common.NewErrorf("port %s is one this server is run through, which a test link's leave does not cover; use the pairing code", firstNonEmpty(f.Target, f.Listen))
		}
	}
	return nil
}

func (g *benchGrant) setup(s *TunnelService, ask benchSetup) (*benchPlace, error) {
	if len(g.made) >= benchGrantTunnels {
		return nil, common.NewErrorf("this test already made %d tunnels here", len(g.made))
	}
	c, err := benchCandidate(ask.Key, ask.Tuning)
	if err != nil {
		return nil, err
	}
	if !validBenchSecret(ask.Token) {
		return nil, errors.New("the tunnel's secret is missing")
	}
	if g.self.Role == tunnel.RoleClient {
		if err := s.withinLeave(ask.Forwards); err != nil {
			return nil, err
		}
	}
	used := s.usedPrefixes()
	for _, raw := range ask.Used {
		if p, err := netip.ParsePrefix(raw); err == nil {
			used = append(used, p)
		}
	}
	place := &benchPlace{}
	if place.Net4, place.Net6, err = freeNets(used); err != nil {
		return nil, err
	}
	at := slices.IndexFunc(ask.Ports[:min(len(ask.Ports), 32)], func(port int) bool {
		return port >= 1024 && port <= 65535 && s.tunnelPortFree(port)
	})
	if at < 0 {
		return nil, common.NewError("no port is free on both servers for the tunnel")
	}
	place.Port = ask.Ports[at]
	t, err := benchTunnel(c, *place, g.self, g.peer, ask.PairID, ask.Token, ask.Name, ask.Forwards)
	if err != nil {
		return nil, err
	}
	row, _, err := s.addPaired(ask.PairID, requestOf(t, 0))
	if err != nil {
		return nil, err
	}
	g.made[ask.PairID] = row.Id
	return place, nil
}

func (b *benchState) created(id int) (*TunnelBenchEnds, error) {
	row := &model.TunnelEnd{}
	if err := database.GetDB().First(row, id).Error; err != nil {
		return nil, err
	}
	t, err := tunnelFromRow(row)
	if err != nil {
		return nil, err
	}
	s := &TunnelService{}
	out := &TunnelBenchEnds{}
	if !tunnel.IsKernel(t.Kind) {
		out.Port, out.Listener = t.Settings.Port, tunnel.Opposite(t.Settings.Dialer)
	}
	for _, st := range s.Statuses() {
		if st.ID == id {
			out.Local = &st
		}
	}
	b.mu.Lock()
	p := b.partnerLocked()
	b.mu.Unlock()
	switch {
	case row.RelayId != 0:
		out.RemoteKnown = true
		views, err := s.RelayStatuses(row.RelayId)
		if err != nil {
			out.RemoteError = err.Error()
		}
		for i := range views {
			if views[i].PairId == row.PairId {
				out.Remote = views[i].Status
			}
		}
	case p != nil:
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var st tunnel.TunnelStatus
		switch err := p.peer.call(ctx, BenchPeerCreated, benchPairRef{PairID: row.PairId}, &st); {
		case err == nil:
			out.RemoteKnown, out.Remote = true, &st
		case !errors.Is(err, errBenchPeerGone) && !strings.Contains(err.Error(), "made no such tunnel"):
			out.RemoteKnown, out.RemoteError = true, err.Error()
		}
	}
	return out, nil
}
