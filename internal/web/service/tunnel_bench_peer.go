package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

// Operations the server that runs a test asks of the other, at /tunnels/bench/peer/<op>.
const (
	BenchPeerHello  = "hello"
	BenchPeerEnd    = "end"
	BenchPeerTask   = "task"
	BenchPeerReport = "report"
	BenchPeerClose  = "close"
	// After a test whose link allows it: set up an end of a result, ask after it, take it back.
	BenchPeerSetup   = "setup"
	BenchPeerCreated = "created"
	BenchPeerUndo    = "undo"
)

// benchHello is how the server that imported a link introduces itself.
type benchHello struct {
	ID      string   `json:"id"`
	Proto   int      `json:"proto"`
	Kinds   string   `json:"kinds"`
	Version string   `json:"version"`
	Role    string   `json:"role"`
	Addr4   string   `json:"addr4"`
	Addr6   string   `json:"addr6"`
	Key     string   `json:"key"`
	Used    []string `json:"used"`
}

type benchHelloReply struct {
	Version  string            `json:"version"`
	Edition  string            `json:"edition"`
	Addr4    string            `json:"addr4"`
	Addr6    string            `json:"addr6"`
	BackPack bool              `json:"backpack"`
	Net4     string            `json:"net4"`
	Net6     string            `json:"net6"`
	Notes    []TunnelBenchNote `json:"notes"`
}

// catalogueID tells whether two panels try the same tunnels under the same names.
func catalogueID() string {
	h := sha256.New()
	for _, c := range tunnel.BenchCatalogue() {
		_, _ = io.WriteString(h, c.Key+"\n")
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// benchEndRequest names a candidate of the catalogue with the settings to try and gives the
// secrets of its two ends; the receiving server builds its end itself.
type benchEndRequest struct {
	Op     string             `json:"op"`
	Slot   int                `json:"slot"`
	Key    string             `json:"key"`
	Tuning tunnel.BenchTuning `json:"tuning"`
	PairID string             `json:"pairId"`
	Token  string             `json:"token"`
}

// benchEndReply says why this server's end had stopped by itself, when it had.
type benchEndReply struct {
	Stopped string `json:"stopped"`
}

type benchTaskRequest struct {
	Op   string           `json:"op"`
	Slot int              `json:"slot"`
	Task tunnel.BenchTask `json:"task"`
}

type benchTaskReply struct {
	Done    bool                `json:"done"`
	Phase   string              `json:"phase"`
	Outcome tunnel.BenchOutcome `json:"outcome"`
}

type benchCloseRequest struct {
	State  string             `json:"state"`
	Error  string             `json:"error"`
	Report *TunnelBenchReport `json:"report,omitempty"`
}

// ErrTunnelBenchGone answers a peer call for a test this server no longer holds.
var ErrTunnelBenchGone = common.NewError("this server holds no tunnel test for that link")

// Peer answers one operation of the server that runs the test, for its bench token.
func (s TunnelBenchService) Peer(op string, body []byte) (any, error) {
	return s.state().peer(op, body)
}

func (b *benchState) peer(op string, body []byte) (any, error) {
	switch op {
	case BenchPeerEnd:
		var req benchEndRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		return b.peerEnd(req)
	case BenchPeerSetup, BenchPeerCreated, BenchPeerUndo:
		return b.peerGrant(op, body)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	h, err := b.claimedLocked(op == BenchPeerHello)
	if err != nil {
		return nil, err
	}
	switch op {
	case BenchPeerHello:
		var req benchHello
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		return b.helloLocked(h, req)
	case BenchPeerTask:
		var req benchTaskRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		return b.taskLocked(h, req)
	case BenchPeerReport:
		var r TunnelBenchReport
		if err := json.Unmarshal(body, &r); err != nil {
			return nil, err
		}
		h.report = mirrorReport(r, h)
		return struct{}{}, nil
	case BenchPeerClose:
		var req benchCloseRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		if req.Report != nil {
			h.report = mirrorReport(*req.Report, h)
		}
		state := req.State
		if state != BenchDone && state != BenchCancelled {
			state = BenchFailed
		}
		b.closeHostLocked(state, req.Error)
		return struct{}{}, nil
	}
	return nil, common.NewErrorf("unknown tunnel test operation %q", op)
}

// claimedLocked is the link under test here, seen alive now; a greeting may find it unclaimed.
func (b *benchState) claimedLocked(greeting bool) (*benchHost, error) {
	h := b.host
	switch {
	case h == nil:
		return nil, ErrTunnelBenchGone
	case !greeting && !h.claimed:
		return nil, common.NewError("the test has not started")
	}
	h.seen = b.now()
	return h, nil
}

// mirrorReport is the driver's report as this server tells it: its own role, the other
// server as the peer, and never as the server that ran the test.
func mirrorReport(r TunnelBenchReport, h *benchHost) TunnelBenchReport {
	r.Id, r.Initiator, r.Role = h.inv.ID, false, h.inv.Role
	r.Peer = firstNonEmpty(h.driver.Addr4, h.driver.Addr6)
	r.Addr4, r.Addr6, r.PeerAddr4, r.PeerAddr6 = h.self.Addr4, h.self.Addr6, h.driver.Addr4, h.driver.Addr6
	r.PeerVersion = h.report.PeerVersion
	if r.Results == nil {
		r.Results = []tunnel.BenchResult{}
	}
	if r.Tuning == nil {
		r.Tuning = []tunnel.BenchResult{}
	}
	if r.Warnings == nil {
		r.Warnings = []string{}
	}
	if r.Findings == nil {
		r.Findings = []string{}
	}
	if r.Notes == nil {
		r.Notes = []TunnelBenchNote{}
	}
	return r
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func parseSideAddrs(addr4, addr6 string) error {
	if addr4 == "" && addr6 == "" {
		return errors.New("the other server sent no address")
	}
	if a, err := netip.ParseAddr(addr4); addr4 != "" && (err != nil || !a.Is4()) {
		return fmt.Errorf("%q is not an IPv4 address", addr4)
	}
	if a, err := netip.ParseAddr(addr6); addr6 != "" && (err != nil || !a.Is6() || a.Is4In6()) {
		return fmt.Errorf("%q is not an IPv6 address", addr6)
	}
	for _, a := range sideAddrs(tunnel.BenchSide{Addr4: addr4, Addr6: addr6}) {
		if a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() {
			return fmt.Errorf("%s is not an address another server can have", a)
		}
	}
	return nil
}

func sideAddrs(s tunnel.BenchSide) []netip.Addr {
	var out []netip.Addr
	for _, raw := range []string{s.Addr4, s.Addr6} {
		if a, err := netip.ParseAddr(raw); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// The tunnel addresses of tests and of the tunnels made from them. What the other server picks
// is taken from here alone: any other network would be routed into the tunnel.
var (
	benchPool4   = netip.MustParsePrefix("10.79.0.0/16")
	benchPool6   = netip.MustParsePrefix("fd4d:5454::/32")
	createdPool4 = netip.MustParsePrefix("10.80.0.0/16")
	createdPool6 = netip.MustParsePrefix("fd4d:4680::/32")
)

func fromPool(p, pool netip.Prefix, bits int) bool {
	return p.IsValid() && p.Bits() == bits && pool.Contains(p.Addr())
}

// benchNets picks the test's tunnel addresses where neither server has a tunnel.
func benchNets(used []netip.Prefix) (netip.Prefix, netip.Prefix, error) {
	for x := range 256 {
		n4 := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 79, byte(x), 0}), 24)
		n6 := netip.PrefixFrom(netip.AddrFrom16([16]byte{0xfd, 0x4d, 0x54, 0x54, 0, byte(x)}), 64)
		if !slices.ContainsFunc(used, func(p netip.Prefix) bool { return p.Overlaps(n4) || p.Overlaps(n6) }) {
			return n4, n6, nil
		}
	}
	return netip.Prefix{}, netip.Prefix{}, errors.New("no free tunnel addresses are left in 10.79.0.0/16 for the test")
}

func (b *benchState) helloLocked(h *benchHost, req benchHello) (*benchHelloReply, error) {
	if req.ID != h.inv.ID {
		return nil, ErrTunnelBenchGone
	}
	if req.Proto != tunnel.BenchProto || req.Kinds != catalogueID() {
		return nil, fmt.Errorf("%w: Manifold %s here and %s there; update the older one", tunnel.ErrBenchVersion, b.self().Version, req.Version)
	}
	key, err := hex.DecodeString(req.Key)
	if err != nil || len(key) < 16 {
		return nil, errors.New("the test's key is missing")
	}
	if h.claimed {
		if subtle.ConstantTimeCompare(key, h.key) != 1 {
			return nil, common.NewError("this link was used by another server already")
		}
	} else {
		if req.Role != tunnel.Opposite(h.inv.Role) {
			return nil, common.NewError("both servers took the same side; make the link again with the other side")
		}
		if err := parseSideAddrs(req.Addr4, req.Addr6); err != nil {
			return nil, err
		}
		self := b.self()
		used := slices.Clone(self.Used)
		for _, raw := range req.Used {
			if p, err := netip.ParsePrefix(raw); err == nil {
				used = append(used, p)
			}
		}
		if h.net4, h.net6, err = benchNets(used); err != nil {
			return nil, err
		}
		if err := b.engine.portsFree(h.inv.Port); err != nil {
			return nil, err
		}
		h.key, h.claimed = key, true
		h.driver = tunnel.BenchSide{Role: req.Role, Addr4: req.Addr4, Addr6: req.Addr6}
		if err := b.engine.openFirewall(sideAddrs(h.driver), h.inv.Port); err != nil {
			h.report.Notes = append(h.report.Notes, TunnelBenchNote{Code: benchNoteFirewall, Side: h.inv.Role, Text: err.Error()})
		}
		if h.inv.Role == tunnel.RoleClient {
			srv, err := b.engine.listen(h.inv.Port, key, benchAllows(h.net4, h.net6, h.driver))
			if err != nil {
				h.claimed = false
				b.engine.closeFirewall()
				return nil, err
			}
			h.server = srv
		}
		h.report.State, h.report.PeerVersion = BenchRunning, req.Version
		h.report.Peer = firstNonEmpty(req.Addr4, req.Addr6)
		h.report.PeerAddr4, h.report.PeerAddr6 = req.Addr4, req.Addr6
	}
	self := b.self()
	return &benchHelloReply{
		Version: self.Version, Edition: self.Edition, Addr4: h.self.Addr4, Addr6: h.self.Addr6,
		BackPack: b.engine.hasBackPack(), Net4: h.net4.String(), Net6: h.net6.String(), Notes: slices.Clone(h.report.Notes),
	}, nil
}

// benchAllows lets the origin's test port serve what came through a test tunnel, and the
// other server itself for the look at the bare path.
func benchAllows(n4, n6 netip.Prefix, other tunnel.BenchSide) func(local, remote netip.Addr) bool {
	from := sideAddrs(other)
	return func(local, remote netip.Addr) bool {
		return local.IsLoopback() || n4.Contains(local) || n6.Contains(local) || slices.Contains(from, remote)
	}
}

// benchCandidate is a candidate of this panel's own catalogue with the settings the other
// server asks for, refused when no test tries them.
func benchCandidate(key string, tuning tunnel.BenchTuning) (tunnel.BenchCandidate, error) {
	c, ok := tunnel.BenchCandidateByKey(key)
	if !ok {
		return c, fmt.Errorf("%q is not a tunnel this server's test knows", key)
	}
	c.BenchTuning = tuning
	return c, c.CheckTuning()
}

func validBenchSecret(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) >= 32 && len(s) <= 128
}

// peerEnd starts or stops this server's end of a candidate. BackPack takes seconds to stop,
// so none of it holds the state's lock while other candidates are asked after.
func (b *benchState) peerEnd(req benchEndRequest) (*benchEndReply, error) {
	b.mu.Lock()
	h, err := b.claimedLocked(false)
	if err == nil && req.Op != "start" && req.Op != "stop" {
		err = fmt.Errorf("unknown end operation %q", req.Op)
	}
	if err != nil {
		b.mu.Unlock()
		return nil, err
	}
	for id, job := range h.jobs {
		if job.slot == req.Slot {
			job.cancel()
			delete(h.jobs, id)
		}
	}
	prev := h.ends[req.Slot]
	delete(h.ends, req.Slot)
	delete(h.built, req.Slot)
	port, net4, net6, self, driver := h.inv.Port, h.net4, h.net6, h.self, h.driver
	b.mu.Unlock()
	reply := &benchEndReply{}
	if prev != nil {
		if err := prev.Err(); err != nil {
			reply.Stopped = err.Error()
		}
		prev.Stop()
	}
	if req.Op == "stop" {
		return reply, nil
	}
	c, err := benchCandidate(req.Key, req.Tuning)
	if err != nil {
		return nil, err
	}
	if !validBenchSecret(req.Token) {
		return nil, errors.New("the candidate's secret is missing")
	}
	slot, err := tunnel.BenchSlotAt(req.Slot, port, net4, net6)
	if err != nil {
		return nil, err
	}
	mine, _, err := tunnel.BuildBenchPair(c, slot, self, driver, req.PairID, req.Token)
	if err != nil {
		return nil, err
	}
	if err := linkInUse(mine); err != nil {
		return nil, err
	}
	end, err := b.engine.startEnd(mine)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	stale := b.host != h
	if !stale {
		if other := h.ends[req.Slot]; other != nil {
			defer other.Stop()
		}
		h.ends[req.Slot], h.built[req.Slot] = end, mine
	}
	b.mu.Unlock()
	if stale {
		end.Stop()
		return nil, ErrTunnelBenchGone
	}
	return reply, nil
}

// fillPlan gives a task what only the server that does it knows: where the tunnel leads.
func fillPlan(t *tunnel.BenchTask, built tunnel.Tunnel, other tunnel.BenchSide, port int, key []byte) {
	t.Plan.Key = key
	switch t.Kind {
	case tunnel.BenchTaskHelpers:
	case tunnel.BenchTaskPath, tunnel.BenchTaskLoad:
		t.Plan.Dial = net.JoinHostPort(firstNonEmpty(other.Addr4, other.Addr6), strconv.Itoa(port))
	default:
		t.Plan.Dial, t.Plan.Echo = tunnel.BenchTarget(built, port)
		if built.HasInterface() {
			t.Plan.Dev = built.Device()
		}
	}
}

func jobID(kind string, slot int) string { return kind + ":" + strconv.Itoa(slot) }

func (b *benchState) taskLocked(h *benchHost, req benchTaskRequest) (*benchTaskReply, error) {
	id := jobID(req.Task.Kind, req.Slot)
	switch req.Op {
	case "start":
		ofTunnel := !slices.Contains([]string{tunnel.BenchTaskPath, tunnel.BenchTaskLoad, tunnel.BenchTaskHelpers}, req.Task.Kind)
		if h.inv.Role != tunnel.RoleServer && (ofTunnel || req.Task.Kind == tunnel.BenchTaskPath) {
			return nil, errors.New("this server is the origin; the relay measures")
		}
		if err := req.Task.Plan.Check(); err != nil {
			return nil, err
		}
		built, running := h.built[req.Slot]
		if !running && ofTunnel {
			return nil, fmt.Errorf("slot %d has no end running", req.Slot)
		}
		if prev := h.jobs[id]; prev != nil && !prev.done {
			prev.cancel()
		}
		fillPlan(&req.Task, built, h.driver, h.inv.Port, h.key)
		ctx, cancel := context.WithCancel(context.Background())
		job := &benchJob{slot: req.Slot, cancel: cancel}
		h.jobs[id] = job
		go func() {
			defer cancel()
			out := b.engine.run(ctx, req.Task, func(phase string) {
				b.mu.Lock()
				job.phase = phase
				b.mu.Unlock()
			})
			b.mu.Lock()
			job.outcome, job.done = out, true
			b.mu.Unlock()
		}()
		return &benchTaskReply{}, nil
	case "poll":
		job := h.jobs[id]
		if job == nil {
			return nil, fmt.Errorf("no %s of slot %d is under way", req.Task.Kind, req.Slot)
		}
		return &benchTaskReply{Done: job.done, Phase: job.phase, Outcome: job.outcome}, nil
	}
	return nil, fmt.Errorf("unknown task operation %q", req.Op)
}

// benchPeer is the other server's panel as the server that runs the test reaches it.
type benchPeer struct {
	base   string
	token  string
	client *http.Client
}

var errBenchPeerGone = errors.New("the other server no longer holds this test: it was cancelled there or its link expired")

func (p benchPeer) call(ctx context.Context, op string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+"panel/api/tunnels/bench/peer/"+op, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("the other panel cannot be reached at %s: %w", p.base, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusUnauthorized ||
		resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound:
		return errBenchPeerGone
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("the other panel answered %s", resp.Status)
	}
	var msg struct {
		Success bool            `json:"success"`
		Msg     string          `json:"msg"`
		Obj     json.RawMessage `json:"obj"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		return errors.New("the other server did not answer as a Manifold panel")
	}
	if !msg.Success {
		return errors.New(msg.Msg)
	}
	if out != nil && len(msg.Obj) > 0 && string(msg.Obj) != "null" {
		return json.Unmarshal(msg.Obj, out)
	}
	return nil
}

// benchHTTPClient trusts the certificate the link pinned, which may be self-signed, or
// one the system trusts for the address, as behind a proxy with a certificate of its own.
func benchHTTPClient(pin string) *http.Client {
	want, _ := runtime.DecodeCertPin(pin)
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // lgtm[go/disabled-certificate-check] VerifyConnection checks the pin or the chain
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("the other panel presented no certificate")
			}
			if len(want) == sha256.Size {
				sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
				if subtle.ConstantTimeCompare(sum[:], want) == 1 {
					return nil
				}
			}
			inter := x509.NewCertPool()
			for _, c := range cs.PeerCertificates[1:] {
				inter.AddCert(c)
			}
			if _, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{DNSName: cs.ServerName, Intermediates: inter}); err != nil {
				return fmt.Errorf("the other panel's certificate is neither the one in the link nor one this server trusts: %w", err)
			}
			return nil
		},
	}
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:     tlsCfg,
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConnsPerHost: 8,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
