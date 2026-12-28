package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
)

// States of a tunnel test, as both servers report it.
const (
	BenchWaiting   = "waiting"
	BenchRunning   = "running"
	BenchDone      = "done"
	BenchFailed    = "failed"
	BenchCancelled = "cancelled"
)

// TunnelBenchReport is a tunnel test as this server sees it, under way or finished. Both
// servers hold one; the server that runs the test sends its own to the other as it goes.
type TunnelBenchReport struct {
	Id string `json:"id" example:"5d1c0a9e7b2f4c11a0e3d8f6"`
	// Proto is the test's own version; a report without one is from before results shared a scale.
	Proto       int    `json:"proto" example:"2"`
	State       string `json:"state" example:"running"`
	Stage       string `json:"stage" example:"screen"`
	Initiator   bool   `json:"initiator" example:"true"`
	Role        string `json:"role" example:"client"`
	Peer        string `json:"peer" example:"198.51.100.7"`
	PeerVersion string `json:"peerVersion" example:"0.28.0"`
	Profile     string `json:"profile" example:"standard"`
	Current     string `json:"current" example:"reverse:tcpmux"`
	Phase       string `json:"phase" example:"download"`
	Done        int    `json:"done" example:"12"`
	Total       int    `json:"total" example:"36"`
	Round       int    `json:"round" example:"2"`
	Rounds      int    `json:"rounds" example:"3"`
	// LeftSeconds is about how long the test still takes, by the pace it has gone at so far.
	LeftSeconds int                  `json:"leftSeconds" example:"340"`
	Results     []tunnel.BenchResult `json:"results"`
	Tuning      []tunnel.BenchResult `json:"tuning"`
	Path        *tunnel.BenchPath    `json:"path,omitempty"`
	// Findings name what the path between the servers does, the most telling first.
	Findings []string          `json:"findings" example:"[\"loss\",\"perFlow\"]"`
	Best     *TunnelBenchPick  `json:"best,omitempty"`
	BestTCP  *TunnelBenchPick  `json:"bestTcp,omitempty"`
	BestUDP  *TunnelBenchPick  `json:"bestUdp,omitempty"`
	Warnings []string          `json:"warnings"`
	Notes    []TunnelBenchNote `json:"notes"`
	Error    string            `json:"error,omitempty" example:""`
	// ErrorCode names the error for the page to say in the admin's language.
	ErrorCode string `json:"errorCode,omitempty" example:""`
	Bytes     int64  `json:"bytes" example:"1073741824"`
	MaxBytes  int64  `json:"maxBytes" example:"6442450944"`
	// The two servers' addresses as the test used them, and the first of its ports.
	Addr4      string `json:"addr4" example:"203.0.113.10"`
	Addr6      string `json:"addr6" example:""`
	PeerAddr4  string `json:"peerAddr4" example:"198.51.100.7"`
	PeerAddr6  string `json:"peerAddr6" example:""`
	Port       int    `json:"port" example:"62140"`
	StartedAt  int64  `json:"startedAt" example:"1763300000000"`
	FinishedAt int64  `json:"finishedAt" example:"1763300900000"`
}

// Codes of what an admin should know of a test beside its results.
const (
	benchNoteFirewall = "firewall"
	benchNoteBusyNet  = "busyNet"
	benchNoteBusyCPU  = "busyCpu"
	benchNoteNoPath   = "pathClosed"
	benchNoteNarrow   = "narrowMtu"
)

// TunnelBenchNote is one of those, about one server (client or server) when it has a side.
type TunnelBenchNote struct {
	Code  string  `json:"code" example:"busyNet"`
	Side  string  `json:"side,omitempty" example:"server"`
	Value float64 `json:"value,omitempty" example:"84.5"`
	Text  string  `json:"text,omitempty" example:""`
}

// Codes of why a test ended without a result.
const (
	benchErrVersion   = "version"
	benchErrGone      = "peerGone"
	benchErrNothing   = "nothingWorked"
	benchErrAddress   = "noAddress"
	benchErrCancelled = "cancelled"
	benchErrQuiet     = "peerQuiet"
	benchErrOther     = "other"
)

// TunnelBenchPick is a tunnel the test recommends, with the settings it found best, as
// the tunnel form of the panel that serves the accounts (the client end) takes them.
type TunnelBenchPick struct {
	Key       string  `json:"key" example:"l3:udp:client"`
	Kind      string  `json:"kind" example:"l3"`
	Transport string  `json:"transport,omitempty" example:""`
	Carrier   string  `json:"carrier,omitempty" example:"udp"`
	Dialer    string  `json:"dialer,omitempty" example:"client"`
	MTU       int     `json:"mtu,omitempty" example:"1360"`
	Score     float64 `json:"score" example:"92.4"`
	// RemoteAddr is what the client end dials: the relay's address, or empty when it listens.
	RemoteAddr string `json:"remoteAddr,omitempty" example:"198.51.100.7"`
	// Tuned says one of its settings beat the kind's default when both were measured in turn.
	Tuned bool `json:"tuned" example:"true"`
}

// TunnelBenchLink is a test link this server made, waiting for the other to import it.
type TunnelBenchLink struct {
	Code    string `json:"code" example:"manifold-tunnel-test://eyJ2Ijox..."`
	Role    string `json:"role" example:"server"`
	Url     string `json:"url" example:"https://relay.example.com:2053/path/"`
	Addr4   string `json:"addr4" example:"198.51.100.7"`
	Addr6   string `json:"addr6" example:""`
	Port    int    `json:"port" example:"62140"`
	Expires int64  `json:"expires" example:"1763301800000"`
	Allow   bool   `json:"allow" example:"true"`
}

// TunnelBenchLinkRequest is what making a test link takes; empty fields are detected.
type TunnelBenchLinkRequest struct {
	Role    string `json:"role" example:"server"`
	Url     string `json:"url" example:"https://relay.example.com:2053/path/"`
	Addr4   string `json:"addr4" example:"198.51.100.7"`
	Addr6   string `json:"addr6" example:""`
	Minutes int    `json:"minutes" example:"30"`
	// Allow lets the other server set up this server's end of a tunnel the test measured, for
	// an hour after it, aimed at that server alone.
	Allow bool `json:"allow" example:"true"`
}

// TunnelBenchStartRequest starts a test from the other server's link; empty addresses
// of this server are detected, as for a link.
type TunnelBenchStartRequest struct {
	Code    string   `json:"code" example:"manifold-tunnel-test://eyJ2Ijox..."`
	Profile string   `json:"profile" example:"standard"`
	Keys    []string `json:"keys" example:"[\"gre\",\"reverse:tcpmux\"]"`
	Addr4   string   `json:"addr4" example:"203.0.113.10"`
	Addr6   string   `json:"addr6" example:""`
}

// TunnelBenchProfile is one way to run a test: how long and how hard each round pushes.
type TunnelBenchProfile struct {
	Name      string `json:"name" example:"standard"`
	Finalists int    `json:"finalists" example:"5"`
	Rounds    int    `json:"rounds" example:"3"`
	Tuned     int    `json:"tuned" example:"2"`
	// MaxBytes is the most data the test moves between the two servers with every tunnel
	// chosen, each at its cap; a slower path moves less.
	MaxBytes int64 `json:"maxBytes" example:"6442450944"`
	Minutes  int   `json:"minutes" example:"14"`
	// A test of fewer tunnels takes the base and one candidate share for each.
	BaseBytes        int64 `json:"baseBytes" example:"4294967296"`
	CandidateBytes   int64 `json:"candidateBytes" example:"37748736"`
	BaseSeconds      int   `json:"baseSeconds" example:"520"`
	CandidateSeconds int   `json:"candidateSeconds" example:"8"`
}

// TunnelBenchGrant says a test's maker let the other server set up one end of a result.
type TunnelBenchGrant struct {
	Id    string `json:"id" example:"5d1c0a9e7b2f4c11a0e3d8f6"`
	Until int64  `json:"until" example:"1763304500000"`
	Peer  string `json:"peer" example:"198.51.100.7"`
	// Given is true on the server that allowed it, false on the one that may use it.
	Given bool `json:"given" example:"false"`
}

// TunnelBenchState is what the tunnel test page shows: the test under way or its link,
// the last one finished here, and what a new one can try.
type TunnelBenchState struct {
	Active    *TunnelBenchReport      `json:"active,omitempty"`
	Link      *TunnelBenchLink        `json:"link,omitempty"`
	Last      *TunnelBenchReport      `json:"last,omitempty"`
	Grant     *TunnelBenchGrant       `json:"grant,omitempty"`
	Catalogue []tunnel.BenchCandidate `json:"catalogue"`
	Profiles  []TunnelBenchProfile    `json:"profiles"`
}

// benchProfile is what each stage of a test measures: path, screen, tune and full are plans
// of their own, hold says how long a flow must last.
type benchProfile struct {
	name                     string
	path, screen, tune, full tunnel.BenchPlan
	hold                     tunnel.BenchPlan
	finalists, rounds        int
	// tuned is how many candidates have settings tried on them and tries how many each.
	tuned, tries, held, runoff int
}

const mib = 1 << 20

var benchProfiles = []benchProfile{
	{
		name:      "quick",
		path:      tunnel.BenchPlan{Setup: 6 * time.Second, Phase: 1500 * time.Millisecond, Cap: 12 * mib, UDPPings: 200, Hold: 10 * time.Second, HoldCap: 12 * mib},
		screen:    tunnel.BenchPlan{Setup: 12 * time.Second, Phase: time.Second, Cap: 6 * mib, UDPCap: 3 * mib, Pings: 8, UDPPings: 20, UDPSteps: 1},
		tune:      tunnel.BenchPlan{Setup: 12 * time.Second, Phase: 1500 * time.Millisecond, Cap: 12 * mib, UDPCap: 4 * mib, Pings: 8, UDPPings: 30, UDPSteps: 1, Streams: 4},
		full:      tunnel.BenchPlan{Setup: 12 * time.Second, Phase: 2 * time.Second, Cap: 16 * mib, UDPCap: 12 * mib, Pings: 12, UDPPings: 40, UDPSteps: 2, Streams: 4},
		hold:      tunnel.BenchPlan{Setup: 12 * time.Second, Hold: 12 * time.Second, HoldCap: 20 * mib},
		finalists: 3, rounds: 2, tuned: 1, tries: 2, held: 2, runoff: 1,
	},
	{
		name:      "standard",
		path:      tunnel.BenchPlan{Setup: 8 * time.Second, Phase: 2500 * time.Millisecond, Cap: 24 * mib, UDPPings: 300, Hold: 15 * time.Second, HoldCap: 24 * mib},
		screen:    tunnel.BenchPlan{Setup: 15 * time.Second, Phase: 1500 * time.Millisecond, Cap: 12 * mib, UDPCap: 6 * mib, Pings: 10, UDPPings: 25, UDPSteps: 1},
		tune:      tunnel.BenchPlan{Setup: 15 * time.Second, Phase: 2 * time.Second, Cap: 16 * mib, UDPCap: 6 * mib, Pings: 10, UDPPings: 40, UDPSteps: 1, Streams: 6},
		full:      tunnel.BenchPlan{Setup: 15 * time.Second, Phase: 3 * time.Second, Cap: 24 * mib, UDPCap: 16 * mib, Pings: 15, UDPPings: 60, UDPSteps: 2, Streams: 8},
		hold:      tunnel.BenchPlan{Setup: 15 * time.Second, Hold: 20 * time.Second, HoldCap: 48 * mib},
		finalists: 5, rounds: 3, tuned: 2, tries: 2, held: 3, runoff: 2,
	},
	{
		name:      "thorough",
		path:      tunnel.BenchPlan{Setup: 10 * time.Second, Phase: 4 * time.Second, Cap: 48 * mib, UDPPings: 400, Hold: 25 * time.Second, HoldCap: 48 * mib},
		screen:    tunnel.BenchPlan{Setup: 20 * time.Second, Phase: 2 * time.Second, Cap: 24 * mib, UDPCap: 12 * mib, Pings: 15, UDPPings: 50, UDPSteps: 2},
		tune:      tunnel.BenchPlan{Setup: 20 * time.Second, Phase: 3 * time.Second, Cap: 32 * mib, UDPCap: 12 * mib, Pings: 12, UDPPings: 50, UDPSteps: 2, Streams: 8},
		full:      tunnel.BenchPlan{Setup: 20 * time.Second, Phase: 5 * time.Second, Cap: 64 * mib, UDPCap: 48 * mib, Pings: 20, UDPPings: 100, UDPSteps: 3, Streams: 16},
		hold:      tunnel.BenchPlan{Setup: 20 * time.Second, Hold: 30 * time.Second, HoldCap: 96 * mib},
		finalists: 8, rounds: 4, tuned: 3, tries: 3, held: 5, runoff: 2,
	},
}

func profileNamed(name string) (benchProfile, bool) {
	i := slices.IndexFunc(benchProfiles, func(p benchProfile) bool { return p.name == name })
	if i < 0 {
		return benchProfile{}, false
	}
	return benchProfiles[i], true
}

// planBytes is the most one measurement moves: a stream each way, the load's streams each
// way, and UDP each way.
func planBytes(p tunnel.BenchPlan) int64 {
	n := 2 * p.Cap
	if p.Streams > 0 {
		n += 2 * p.Cap
	}
	return n + 2*p.UDPCap
}

// planSeconds is about how long one measurement of a candidate that answers takes.
func planSeconds(p tunnel.BenchPlan) float64 {
	phases := 2.0
	if p.Streams > 0 {
		phases = 3
	}
	udp := 2 * (float64(p.UDPSteps)*max(p.Phase.Seconds()/float64(max(p.UDPSteps, 1)), 0.5) + 1)
	return 1 + float64(p.Pings)*0.12 + float64(p.UDPPings)*0.02 + phases*(p.Phase.Seconds()+0.3) + udp
}

// extraFinalists are the best for TCP and for UDP alone, measured in full beside the best overall.
const extraFinalists = 2

// A path may cut or slow what led; the next in line is then measured over lateRounds rounds
// and held too, for as many as lateFinalists within the volume told before the start.
const (
	lateFinalists = 2
	lateRounds    = 2
)

func (p benchProfile) lateBytes() int64 { return lateRounds*planBytes(p.full) + p.hold.HoldCap }

func (p benchProfile) lateSeconds() float64 {
	return lateRounds*planSeconds(p.full) + max(p.hold.Hold, minIdle).Seconds()
}

// holdSeconds is the long flow of one candidate with what goes before and after it.
func (p benchProfile) holdSeconds() float64 { return p.hold.Hold.Seconds() + 6 }

func (p benchProfile) screenSeconds() float64 { return planSeconds(p.screen) + 1 }

// faultyTimes is how many times as long as stated a test may take on a path whose faults
// have it try more tunnels; the page says so before the start.
const faultyTimes = 2

// tuneRuns is what trying one setting costs: it and the one before it, measured in turn twice.
const tuneRuns = 4

func (p benchProfile) baseBytes(candidates int) int64 {
	full := int64(min(p.finalists+extraFinalists, candidates))
	n := 3*p.path.Cap + p.path.HoldCap + full*int64(p.rounds)*planBytes(p.full)
	n += int64(min(2, candidates)*p.runoff) * planBytes(p.full)
	n += int64(min(p.tuned, candidates)*p.tries*tuneRuns) * planBytes(p.tune)
	n += int64(min(lateFinalists, candidates)) * p.lateBytes()
	return n + int64(min(p.held, candidates))*p.hold.HoldCap
}

func (p benchProfile) baseSeconds(candidates int) float64 {
	path := 6 + 4*p.path.Phase.Seconds() + p.path.Hold.Seconds()
	full := float64(min(p.finalists+extraFinalists, candidates)*p.rounds) * planSeconds(p.full)
	tune := float64(min(p.tuned, candidates)*p.tries*tuneRuns) * planSeconds(p.tune)
	held := float64(min(p.held, candidates)) * p.holdSeconds()
	return path + full + tune + held + 10
}

// view is the profile for the whole catalogue, with what each candidate less saves.
func (p benchProfile) view(candidates int) TunnelBenchProfile {
	bytes, secs := p.baseBytes(candidates), p.baseSeconds(candidates)
	each := p.screenSeconds()
	return TunnelBenchProfile{
		Name: p.name, Finalists: p.finalists, Rounds: p.rounds, Tuned: p.tuned,
		MaxBytes:  bytes + int64(candidates)*planBytes(p.screen),
		Minutes:   int((secs+each*float64(candidates))/60) + 1,
		BaseBytes: bytes, CandidateBytes: planBytes(p.screen), BaseSeconds: int(secs), CandidateSeconds: int(each + 0.5),
	}
}

// benchSelf is what a test needs to know of this server; tests substitute it. The
// addresses are looked up only when the admin gave none.
type benchSelf struct {
	Version string
	Edition string
	Used    []netip.Prefix
}

func osBenchAddrs() (string, string) {
	return (&TunnelService{}).PublicAddress(), localIPv6()
}

func osBenchSelf() benchSelf {
	self := benchSelf{Version: config.GetProductVersion(), Edition: "full"}
	if config.IsTunnelEdition() {
		self.Edition = "relay"
	}
	var rows []model.TunnelEnd
	if err := database.GetDB().Find(&rows).Error; err == nil {
		for i := range rows {
			if t, err := tunnelFromRow(&rows[i]); err == nil {
				if p, err := netip.ParsePrefix(t.Settings.LocalIP); err == nil {
					self.Used = append(self.Used, p.Masked())
				}
			}
		}
	}
	return self
}

// localIPv6 is the global IPv6 address this server sends from: connecting a UDP socket
// picks the route's source address and sends nothing.
func localIPv6() string {
	c, err := (&net.Dialer{}).DialContext(context.Background(), "udp6", "[2001:4860:4860::8888]:53")
	if err != nil {
		return ""
	}
	defer c.Close()
	a, ok := netip.AddrFromSlice(c.LocalAddr().(*net.UDPAddr).IP)
	if !ok || !a.IsGlobalUnicast() || netip.MustParsePrefix("fc00::/7").Contains(a) {
		return ""
	}
	return a.String()
}

// benchHost is this server's side of a link it made: waiting, then under test.
type benchHost struct {
	inv     tunnel.BenchInvite
	claimed bool
	key     []byte
	driver  tunnel.BenchSide
	self    tunnel.BenchSide
	net4    netip.Prefix
	net6    netip.Prefix
	server  interface{ Close() error }
	ends    map[int]benchEnd
	built   map[int]tunnel.Tunnel
	jobs    map[string]*benchJob
	seen    time.Time
	report  TunnelBenchReport
}

// benchJob is a piece of work this server does for the one that drives the test.
type benchJob struct {
	slot    int
	done    bool
	phase   string
	outcome tunnel.BenchOutcome
	cancel  func()
}

// benchRun is a test this server runs from the other server's link.
type benchRun struct {
	cancel func()
	report TunnelBenchReport
	done   chan struct{}
}

// benchState is one server's tunnel test: at most one link or one run at a time.
type benchState struct {
	mu     sync.Mutex
	engine benchEngine
	self   func() benchSelf
	addrs  func() (v4, v6 string)
	client func(pin string) *http.Client
	now    func() time.Time
	host   *benchHost
	run    *benchRun
	last   *TunnelBenchReport
	// grant lets the other server of the last test set up this server's end of a result;
	// partner is the same as the server that may use it holds it.
	grant   *benchGrant
	partner *benchPartner
	idle    time.Duration
	// pollEvery is how often the driver asks the relay how its measurement goes.
	pollEvery time.Duration
	cleaned   bool
	// watching counts the watchers of links, so whoever ends this state can wait them out.
	watching sync.WaitGroup
}

var defaultBench = &benchState{
	engine:    osBenchEngine{},
	self:      osBenchSelf,
	addrs:     osBenchAddrs,
	client:    benchHTTPClient,
	now:       time.Now,
	idle:      90 * time.Second,
	pollEvery: 500 * time.Millisecond,
}

// TunnelBenchService runs tunnel tests between this server and another.
type TunnelBenchService struct{}

func (TunnelBenchService) state() *benchState { return defaultBench }

// Cleanup takes down what a test this panel never finished left on the host, at start.
func (s TunnelBenchService) Cleanup() { s.state().cleanupOnce() }

func (b *benchState) cleanupOnce() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.cleaned && b.host == nil && b.run == nil {
		b.engine.cleanup()
		b.cleaned = true
	}
}

// Shutdown ends the test under way when the panel stops, telling the other server.
func (s TunnelBenchService) Shutdown() { s.state().shutdown() }

func (b *benchState) shutdown() {
	b.mu.Lock()
	run := b.run
	if b.host != nil {
		b.closeHostLocked(BenchCancelled, "the panel of this server stopped")
	}
	b.mu.Unlock()
	if run != nil {
		run.cancel()
		select {
		case <-run.done:
		case <-time.After(30 * time.Second):
		}
	}
}

// State is the test under way or waiting here, the last one finished, and the choices.
func (s TunnelBenchService) State() TunnelBenchState { return s.state().view() }

func (b *benchState) view() TunnelBenchState {
	b.mu.Lock()
	defer b.mu.Unlock()
	cat := tunnel.BenchCatalogue()
	out := TunnelBenchState{Catalogue: cat}
	for _, p := range benchProfiles {
		out.Profiles = append(out.Profiles, p.view(len(cat)))
	}
	switch {
	case b.run != nil:
		r := copyReport(b.run.report)
		out.Active = &r
	case b.host != nil:
		r := copyReport(b.host.report)
		out.Active = &r
		if !b.host.claimed {
			code, _ := b.host.inv.Code()
			out.Link = &TunnelBenchLink{
				Code: code, Role: b.host.inv.Role, Url: b.host.inv.URL, Addr4: b.host.inv.Addr4, Addr6: b.host.inv.Addr6,
				Port: b.host.inv.Port, Expires: b.host.inv.Expires, Allow: b.host.inv.Allow,
			}
		}
	}
	if b.last != nil {
		r := copyReport(*b.last)
		out.Last = &r
	}
	out.Grant = b.grantViewLocked()
	return out
}

func copyReport(r TunnelBenchReport) TunnelBenchReport {
	r.Results = slices.Clone(r.Results)
	r.Tuning = slices.Clone(r.Tuning)
	r.Warnings = slices.Clone(r.Warnings)
	r.Notes = slices.Clone(r.Notes)
	r.Findings = slices.Clone(r.Findings)
	return r
}

var errBenchBusy = common.NewError("a tunnel test is already under way on this server; cancel it first")

// MakeLink makes a test link for the other server to import, and waits for it.
func (s TunnelBenchService) MakeLink(req TunnelBenchLinkRequest) (*TunnelBenchLink, error) {
	return s.state().makeLink(req)
}

func (b *benchState) makeLink(req TunnelBenchLinkRequest) (*TunnelBenchLink, error) {
	if req.Role != tunnel.RoleClient && req.Role != tunnel.RoleServer {
		return nil, common.NewError("choose whether this server is the panel that serves the accounts or the relay")
	}
	minutes := req.Minutes
	if minutes <= 0 {
		minutes = 30
	}
	if minutes > 24*60 {
		return nil, common.NewError("a test link lasts at most a day")
	}
	addr4, addr6 := strings.TrimSpace(req.Addr4), strings.TrimSpace(req.Addr6)
	if addr4 == "" && addr6 == "" {
		addr4, addr6 = b.addrs()
	}
	panelURL, pin, err := benchPanelURL(req.Url)
	if err != nil {
		return nil, err
	}
	token := make([]byte, 32)
	_, _ = rand.Read(token)
	inv := tunnel.BenchInvite{
		Version: tunnel.BenchProto, ID: tunnel.NewPairID(), Product: b.self().Version, Allow: req.Allow, URL: panelURL, Token: hex.EncodeToString(token), Pin: pin,
		Role: req.Role, Addr4: addr4, Addr6: addr6, Expires: b.now().Add(time.Duration(minutes) * time.Minute).UnixMilli(),
	}
	if hn, err := os.Hostname(); err == nil {
		inv.Host = hn
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.run != nil || (b.host != nil && b.host.claimed) {
		return nil, errBenchBusy
	}
	b.grant, b.partner = nil, nil
	if b.host != nil {
		b.closeHostLocked(BenchCancelled, "replaced by a new link")
	}
	if inv.Port, err = b.freeBase(); err != nil {
		return nil, err
	}
	if err := inv.Check(b.now()); err != nil {
		return nil, common.NewError(err.Error())
	}
	b.host = &benchHost{
		inv: inv, ends: map[int]benchEnd{}, built: map[int]tunnel.Tunnel{}, jobs: map[string]*benchJob{}, self: tunnel.BenchSide{Role: inv.Role, Addr4: addr4, Addr6: addr6},
		report: TunnelBenchReport{
			Id: inv.ID, Proto: tunnel.BenchProto, State: BenchWaiting, Role: inv.Role, Results: []tunnel.BenchResult{},
			Tuning: []tunnel.BenchResult{}, Findings: []string{}, Notes: []TunnelBenchNote{}, Warnings: []string{},
			Addr4: addr4, Addr6: addr6, Port: inv.Port, StartedAt: b.now().UnixMilli(),
		},
	}
	b.watching.Add(1)
	go func(h *benchHost) {
		defer b.watching.Done()
		b.watch(h)
	}(b.host)
	code, err := inv.Code()
	if err != nil {
		return nil, err
	}
	return &TunnelBenchLink{Code: code, Role: inv.Role, Url: inv.URL, Addr4: addr4, Addr6: addr6, Port: inv.Port, Expires: inv.Expires, Allow: inv.Allow}, nil
}

// freeBase picks the first port of a span that nothing on this server uses.
func (b *benchState) freeBase() (int, error) {
	base, err := tunnel.PickBenchBase(b.engine.ephemeralPorts(), b.engine.portsFree)
	if err != nil {
		return 0, common.NewError(err.Error())
	}
	return base, nil
}

// benchPanelURL is how the other server reaches this panel, and its certificate's pin.
func benchPanelURL(requested string) (string, string, error) {
	var settings SettingService
	certFile, _ := settings.GetCertFile()
	raw := strings.TrimSpace(requested)
	if raw == "" {
		scheme := "http"
		if certFile != "" {
			scheme = "https"
		}
		host, _ := settings.GetWebDomain()
		if host == "" {
			host = (&TunnelService{}).PublicAddress()
		}
		if host == "" {
			return "", "", common.NewError("this panel's address could not be found; enter it")
		}
		port, _ := settings.GetPort()
		path, _ := settings.GetBasePath()
		raw = (&url.URL{Scheme: scheme, Host: net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port)), Path: path}).String()
	}
	u, err := normalizeRelayURL(raw)
	if err != nil {
		return "", "", common.NewError("the panel address must be its URL, such as https://relay.example.com:2053/path/")
	}
	pin := ""
	if strings.HasPrefix(u, "https://") && certFile != "" {
		pin = certFilePin(certFile)
	}
	if pin != "" && anotherAnswersAt(u, pin) {
		pin = ""
	}
	return u, pin, nil
}

// anotherAnswersAt reports a proxy or CDN before this panel: it shows a certificate of its own that
// any server can check, so pinning this panel's file would refuse it.
func anotherAnswersAt(panelURL, pin string) bool {
	u, err := url.Parse(panelURL)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dialer := &tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12}}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), cmp.Or(u.Port(), "443")))
	if err != nil {
		return false
	}
	defer conn.Close()
	sum := sha256.Sum256(conn.(*tls.Conn).ConnectionState().PeerCertificates[0].Raw)
	return base64.StdEncoding.EncodeToString(sum[:]) != pin
}

func certFilePin(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return ""
	}
	sum := sha256.Sum256(block.Bytes)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// TokenMatches reports whether a bearer token is the credential of this server's test link.
func (s TunnelBenchService) TokenMatches(token string) bool { return s.state().tokenMatches(token) }

func (b *benchState) tokenMatches(token string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	h := b.host
	if token == "" {
		return false
	}
	if g := b.grantLocked(); g != nil && subtle.ConstantTimeCompare([]byte(token), []byte(g.token)) == 1 {
		return true
	}
	if h == nil || (!h.claimed && b.now().UnixMilli() > h.inv.Expires) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(h.inv.Token)) == 1
}

// Cancel stops the test under way or withdraws the link waiting here.
func (s TunnelBenchService) Cancel() error { return s.state().cancel() }

func (b *benchState) cancel() error {
	b.mu.Lock()
	switch {
	case b.run != nil:
		run := b.run
		b.mu.Unlock()
		run.cancel()
		<-run.done
		return nil
	case b.host != nil:
		b.closeHostLocked(BenchCancelled, "cancelled on this server")
		b.mu.Unlock()
		return nil
	case b.grantLocked() != nil:
		b.grant = nil
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()
	return common.NewError("no tunnel test is under way on this server")
}

// watch ends a link nobody imported in time, and a test whose driver went quiet.
func (b *benchState) watch(h *benchHost) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		b.mu.Lock()
		if b.host != h {
			b.mu.Unlock()
			return
		}
		now := b.now()
		switch {
		case !h.claimed && now.UnixMilli() > h.inv.Expires:
			b.host = nil
			b.mu.Unlock()
			return
		case h.claimed && now.Sub(h.seen) > b.idle:
			b.closeHostLocked(BenchFailed, "the other server stopped talking to this one")
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
	}
}

// closeHostLocked takes down this server's side of a link and keeps its report.
func (b *benchState) closeHostLocked(state, reason string) {
	h := b.host
	if h == nil {
		return
	}
	b.host = nil
	for _, job := range h.jobs {
		if !job.done {
			job.cancel()
		}
	}
	var stopping sync.WaitGroup
	for _, end := range h.ends {
		stopping.Go(end.Stop)
	}
	stopping.Wait()
	if h.server != nil {
		_ = h.server.Close()
	}
	if h.claimed {
		b.engine.closeFirewall()
	}
	if !h.claimed {
		return
	}
	r := h.report
	if r.State == BenchWaiting || r.State == BenchRunning {
		r.State = state
		if state != BenchDone && r.Error == "" {
			r.Error, r.ErrorCode = reason, benchErrCancelled
			if state == BenchFailed {
				r.ErrorCode = benchErrQuiet
			}
		}
	}
	if r.FinishedAt == 0 {
		r.FinishedAt = b.now().UnixMilli()
	}
	r.Current, r.Phase, r.LeftSeconds = "", "", 0
	b.last = &r
	saveBenchReport(r)
	if h.inv.Allow && r.State == BenchDone {
		b.grant = &benchGrant{
			id: h.inv.ID, token: h.inv.Token, self: h.self, peer: h.driver, port: h.inv.Port,
			until: b.now().Add(benchGrantFor), made: map[string]int{},
		}
	}
}

// saveBenchReport keeps a finished test in this server's history.
func saveBenchReport(r TunnelBenchReport) {
	raw, err := json.Marshal(r)
	if err != nil {
		logger.Warning("tunnel test: ", err)
		return
	}
	row := &model.TunnelBench{
		BenchId: r.Id, Initiator: r.Initiator, Side: r.Role, Peer: r.Peer, State: r.State,
		Report: string(raw), FinishedAt: r.FinishedAt,
	}
	if r.Best != nil {
		row.Best = r.Best.Key
	}
	if err := database.GetDB().Create(row).Error; err != nil {
		logger.Warning("tunnel test: saving the report failed: ", err)
	}
}

// History lists the tests this server took part in, newest first.
func (s TunnelBenchService) History() ([]model.TunnelBench, error) {
	var rows []model.TunnelBench
	err := database.GetDB().Order("id desc").Limit(100).Find(&rows).Error
	return rows, err
}

// Report reads one finished test of the history.
func (s TunnelBenchService) Report(id int) (*TunnelBenchReport, error) {
	row := &model.TunnelBench{}
	if err := database.GetDB().First(row, id).Error; err != nil {
		return nil, err
	}
	var r TunnelBenchReport
	if err := json.Unmarshal([]byte(row.Report), &r); err != nil {
		return nil, fmt.Errorf("tunnel test %d: %w", id, err)
	}
	return &r, nil
}

// Delete removes a test from the history.
func (s TunnelBenchService) Delete(id int) error {
	return database.GetDB().Delete(&model.TunnelBench{}, id).Error
}

// pickFor turns a result into the tunnel the client end would create, given the relay's addresses.
func pickFor(r tunnel.BenchResult, score float64, relay tunnel.BenchSide) *TunnelBenchPick {
	p := &TunnelBenchPick{
		Key: r.Key, Kind: r.Kind, Transport: r.Transport, Carrier: r.Carrier, Dialer: r.Dialer,
		MTU: r.MTU, Score: score, Tuned: r.Tuned,
	}
	addr := relay.Addr4
	if r.NeedsIPv6() {
		addr = relay.Addr6
	}
	if r.Kind != tunnel.KindL3 || r.Dialer == tunnel.RoleClient {
		p.RemoteAddr = addr
	}
	return p
}
