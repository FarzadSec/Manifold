package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

const createdFrom = "5d1c0a9e7b2f4c11a0e3d8f6"

// savedBench is a finished test in the history: a layer-3 tunnel tuned to MTU 1360, a
// reverse one, and one that failed.
func savedBench(t *testing.T, role string) *benchState {
	t.Helper()
	initTunnelDB(t)
	row := func(key, state string, mtu int) tunnel.BenchResult {
		c, ok := tunnel.BenchCandidateByKey(key)
		if !ok {
			t.Fatalf("%s left the catalogue", key)
		}
		c.MTU = mtu
		return tunnel.BenchResult{BenchCandidate: c, State: state, Score: 90, Stage: tunnel.BenchStageFull}
	}
	r := TunnelBenchReport{
		Id: createdFrom, Proto: tunnel.BenchProto, State: BenchDone, Role: role, Port: 61000,
		Addr4: "203.0.113.10", PeerAddr4: "198.51.100.7", Peer: "198.51.100.7",
		Results: []tunnel.BenchResult{row("l3:xdi:client", tunnel.BenchOK, 1360), row("reverse:tcpmux", tunnel.BenchOK, 0), row("gre", tunnel.BenchFailed, 0)},
	}
	if role == tunnel.RoleServer {
		r.Addr4, r.PeerAddr4, r.Peer = "198.51.100.7", "203.0.113.10", "203.0.113.10"
	}
	saveBenchReport(r)
	return &benchState{engine: newFakeBenchEngine(), self: benchSelfOf, addrs: addrsAt("192.0.2.1"), now: time.Now}
}

func storedTunnels(t *testing.T) []tunnel.Tunnel {
	t.Helper()
	var rows []model.TunnelEnd
	database.GetDB().Order("id").Find(&rows)
	var out []tunnel.Tunnel
	for i := range rows {
		tt, err := tunnelFromRow(&rows[i])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, tt)
	}
	return out
}

// The settings a result was measured with used to be the admin's to copy by hand.
func TestTunnelBenchCreatesATunnelWithTheMeasuredSettings(t *testing.T) {
	b := savedBench(t, tunnel.RoleClient)
	made, err := b.create(TunnelBenchCreateRequest{Id: createdFrom, Key: "l3:xdi:client", Name: "best", ForwardsText: "443, 51820/both", Other: BenchOtherCode})
	if err != nil {
		t.Fatal(err)
	}
	got := storedTunnels(t)
	if len(got) != 1 {
		t.Fatalf("%d tunnels stored", len(got))
	}
	s := got[0].Settings
	if got[0].Name != "best" || got[0].Kind != tunnel.KindL3 || got[0].Role != tunnel.RoleClient || !got[0].Enabled ||
		s.Carrier != "xdi" || s.Dialer != tunnel.RoleClient || s.MTU != 1360 || s.RemoteAddr != "198.51.100.7" || s.PublicAddr != "203.0.113.10" || s.PeerAddr != "198.51.100.7" {
		t.Fatalf("stored %+v", got[0])
	}
	// The port is one the test used, so it is known to cross the path; the addresses are free.
	if s.Port < 61000 || s.Port >= 61000+tunnel.BenchPortSpan || s.LocalIP != "10.80.0.2/30" || len(s.Token) < 32 || len(s.Forwards) != 2 {
		t.Fatalf("placed at port %d with %s, %d forwards", s.Port, s.LocalIP, len(s.Forwards))
	}
	far, err := tunnel.ParsePairingCode(made.Code)
	if err != nil {
		t.Fatal(err)
	}
	if far.PairID != got[0].PairID || far.Role != tunnel.RoleServer || far.Settings.MTU != 1360 || far.Settings.Token != s.Token ||
		far.Settings.PeerAddr != "203.0.113.10" || far.Settings.PeerIP != "10.80.0.2" {
		t.Fatalf("the code makes %+v", far)
	}
	// A second one from the same test takes a place of its own.
	if _, err := b.create(TunnelBenchCreateRequest{Id: createdFrom, Key: "reverse:tcpmux", Name: "second", ForwardsText: "8443", Other: BenchOtherCode}); err != nil {
		t.Fatal(err)
	}
	if got = storedTunnels(t); got[1].Settings.Port == s.Port || got[1].Settings.Transport != "tcpmux" {
		t.Fatalf("the second is %+v", got[1])
	}
}

func TestTunnelBenchCreateRefusesBeforeAnythingIsMade(t *testing.T) {
	b := savedBench(t, tunnel.RoleClient)
	for want, req := range map[string]TunnelBenchCreateRequest{
		"no longer in the history": {Id: "ffffffffffffffffffffffff", Key: "l3:xdi:client", Name: "x", Other: BenchOtherCode},
		"did not work":             {Id: createdFrom, Key: "gre", Name: "x", Other: BenchOtherCode},
		"a name is":                {Id: createdFrom, Key: "l3:xdi:client", Other: BenchOtherCode},
		"not a port":               {Id: createdFrom, Key: "l3:xdi:client", Name: "x", ForwardsText: "http", Other: BenchOtherCode},
		"no longer lets":           {Id: createdFrom, Key: "l3:xdi:client", Name: "x", Other: BenchOtherLink},
		"choose who":               {Id: createdFrom, Key: "l3:xdi:client", Name: "x"},
	} {
		if _, err := b.create(req); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", req, err, want)
		}
	}
	if n := len(storedTunnels(t)); n != 0 {
		t.Fatalf("%d tunnels were stored", n)
	}
}

// createRelay is a managed relay that refuses the first ports it is offered: when it is asked, before
// anything is saved, or only when it gets its end, as when the port went in between.
type createRelay struct {
	mu       sync.Mutex
	late     bool
	refuse   int
	refusal  string
	imported []tunnel.Tunnel
	removed  int
}

func (f *createRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set(TunnelFeaturesHeader, TunnelFeatures)
	switch {
	case strings.HasSuffix(r.URL.Path, "/tunnels/engines"):
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": TunnelEngines{V2: true}})
		return
	case strings.HasSuffix(r.URL.Path, "/tunnels/import/check"):
		var answer TunnelCheck
		if t, err := tunnel.ParsePairingCode(r.PostForm.Get("code")); err == nil && f.refuse > 0 && !f.late {
			f.refuse--
			answer.Error = fmt.Sprintf(f.refusal, t.Settings.Port)
			answer.Conflict = &TunnelPortConflict{Port: t.Settings.Port, Proto: tunnel.ProtoTCP, Holder: heldByInbound}
			if strings.HasPrefix(f.refusal, "port 443 ") {
				answer.Conflict.Port = 443
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": answer})
		return
	case strings.HasSuffix(r.URL.Path, "/tunnels/list"):
		_, _ = w.Write([]byte(`{"success":true,"obj":[{"id":4,"pairId":"aa","settings":{"localIp":"10.80.0.1/30","port":61001}}]}`))
		return
	case strings.HasSuffix(r.URL.Path, "/tunnels/withdraw"):
		f.removed++
	case strings.HasSuffix(r.URL.Path, "/tunnels/import"):
		t, err := tunnel.ParsePairingCode(r.PostForm.Get("code"))
		if err == nil && f.refuse > 0 {
			f.refuse--
			err = fmt.Errorf(f.refusal, t.Settings.Port)
		}
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "msg": err.Error()})
			return
		}
		f.imported = append(f.imported, t)
	}
	_, _ = w.Write([]byte(`{"success":true,"obj":null}`))
}

func TestTunnelBenchCreateHasTheManagedRelayTakeItsEnd(t *testing.T) {
	for name, late := range map[string]bool{"refused when asked": false, "refused when it gets its end": true} {
		t.Run(name, func(t *testing.T) { relayTakesItsEnd(t, late) })
	}
}

func relayTakesItsEnd(t *testing.T, late bool) {
	b := savedBench(t, tunnel.RoleClient)
	relay := &createRelay{late: late, refuse: 2, refusal: "port %d is used by an inbound on this server"}
	srv := httptest.NewServer(relay)
	t.Cleanup(srv.Close)
	row, err := (&TunnelService{}).SaveRelay(0, "uk", srv.URL, "relay-secret", false)
	if err != nil {
		t.Fatal(err)
	}
	req := TunnelBenchCreateRequest{Id: createdFrom, Key: "l3:xdi:client", Name: "best", ForwardsText: "443", Other: BenchOtherRelay, RelayId: row.Id}
	if _, err := b.create(req); err != nil {
		t.Fatal(err)
	}
	mine := storedTunnels(t)
	if len(mine) != 1 || len(relay.imported) != 1 {
		t.Fatalf("%d ends here and %d on the relay", len(mine), len(relay.imported))
	}
	theirs := relay.imported[0]
	// Off the port and the network the relay already uses, though both are free here.
	if theirs.PairID != mine[0].PairID || theirs.Settings.Port != mine[0].Settings.Port || theirs.Settings.Port == 61001 ||
		netip.MustParsePrefix(theirs.Settings.LocalIP).Masked().String() == "10.80.0.0/30" {
		t.Fatalf("here %+v\nthere %+v", mine[0].Settings, theirs.Settings)
	}

	// A refusal no other port cures leaves no half of a tunnel behind.
	relay.refuse, relay.refusal = 99, "port 443 is used by an inbound on this server%.0d"
	req.Name = "again"
	if _, err := b.create(req); err == nil || !strings.Contains(err.Error(), "port 443 is used") {
		t.Fatalf("got %v, want the relay's refusal", err)
	}
	if n := len(storedTunnels(t)); n != 1 {
		t.Fatalf("%d tunnels stored after the refusal", n)
	}
}

func TestTunnelBenchCreateByTheLinksLeave(t *testing.T) {
	b := savedBench(t, tunnel.RoleServer)
	var mu sync.Mutex
	var ops []string
	var asked benchSetup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		op := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		ops = append(ops, op)
		raw, _ := io.ReadAll(r.Body)
		if op == BenchPeerSetup {
			_ = json.Unmarshal(raw, &asked)
			place := benchPlace{Port: asked.Ports[2], Net4: netip.MustParsePrefix("10.80.3.4/30"), Net6: netip.MustParsePrefix("fd4d:4680::4/126")}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": place})
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"obj":{"id":3,"state":"up"}}`))
	}))
	t.Cleanup(srv.Close)
	b.partner = &benchPartner{id: createdFrom, peer: benchPeer{base: srv.URL + "/", token: "t", client: srv.Client()}, until: time.Now().Add(time.Minute)}

	made, err := b.create(TunnelBenchCreateRequest{Id: createdFrom, Key: "l3:xdi:client", Name: "best", ForwardsText: "443", Other: BenchOtherLink})
	if err != nil {
		t.Fatal(err)
	}
	mine := storedTunnels(t)[0]
	// This is the relay's side: the accounts' panel dials it, and the place is the other's pick.
	if mine.Role != tunnel.RoleServer || mine.Settings.RemoteAddr != "" || mine.Settings.Port != asked.Ports[2] || mine.Settings.LocalIP != "10.80.3.5/30" ||
		mine.Settings.MTU != 1360 || asked.Tuning.MTU != 1360 || asked.PairID != mine.PairID || asked.Token != mine.Settings.Token {
		t.Fatalf("here %+v\nasked %+v", mine, asked)
	}
	ends, err := b.created(made.Tunnel.Id)
	if err != nil || !ends.RemoteKnown || ends.Remote == nil || ends.Remote.State != tunnel.StateUp || ends.Listener != tunnel.RoleServer || ends.Port != mine.Settings.Port {
		t.Fatalf("both ends read as %+v (%v)", ends, err)
	}
	// What cannot be saved here is taken back there: the same ports cannot go twice.
	if _, err := b.create(TunnelBenchCreateRequest{Id: createdFrom, Key: "reverse:tcpmux", Name: "again", ForwardsText: "443", Other: BenchOtherLink}); err == nil {
		t.Fatal("a port taken by the first tunnel was forwarded again")
	}
	b.partner.until = time.Now().Add(-time.Second)
	if _, err := b.create(TunnelBenchCreateRequest{Id: createdFrom, Key: "reverse:tcpmux", Name: "late", ForwardsText: "444", Other: BenchOtherLink}); err == nil || !strings.Contains(err.Error(), "no longer lets") {
		t.Fatalf("after the leave ran out: %v", err)
	}
	if got := strings.Join(ops, " "); got != "setup created" {
		t.Fatalf("asked %q of the other server", got)
	}
}

// The panel that serves the accounts makes a link, and its holder asks for an end whose ports lead
// to a machine of its network, or to what the panel itself is run through; both were saved.
func TestTunnelBenchLinksLeaveCoversPlainServicesAlone(t *testing.T) {
	b := savedBench(t, tunnel.RoleClient)
	secret := strings.Repeat("5a", 32)
	b.grant = &benchGrant{
		id: createdFrom, token: secret, until: time.Now().Add(benchGrantFor), made: map[string]int{},
		self: tunnel.BenchSide{Role: tunnel.RoleClient, Addr4: "203.0.113.10"}, peer: tunnel.BenchSide{Role: tunnel.RoleServer, Addr4: "198.51.100.7"},
	}
	if err := (&SettingService{}).SetPort(2053); err != nil {
		t.Fatal(err)
	}
	listeners, program := tunnelListeners, programOf
	tunnelListeners = func() []tunnel.Listener {
		return []tunnel.Listener{{Proto: "tcp", Port: 2222}, {Proto: "tcp", Port: 8443}}
	}
	programOf = func(l tunnel.Listener) string { return map[int]string{2222: "sshd", 8443: "nginx"}[l.Port] }
	t.Cleanup(func() { tunnelListeners, programOf = listeners, program })
	ask := func(key string, f tunnel.PortForward) error {
		raw, _ := json.Marshal(benchSetup{Key: key, PairID: tunnel.NewPairID(), Token: tunnel.NewToken(), Name: "x", Ports: []int{80, 61003, 61005, 61007}, Forwards: []tunnel.PortForward{f}})
		_, err := b.peer(BenchPeerSetup, raw)
		return err
	}
	for _, key := range []string{"l3:awg:client", "reverse:tcpmux", "gre"} {
		for name, f := range map[string]tunnel.PortForward{
			"another machine":        {Listen: "8080", Host: "10.0.0.5", Target: "80", Proto: "tcp"},
			"the panel":              {Listen: "8080", Target: "2053"},
			"Xray's API":             {Listen: "8080", Target: "62789"},
			"a range over Xray's":    {Listen: "62700-62799"},
			"SSH":                    {Listen: "8022", Target: "22"},
			"SSH on another port":    {Listen: "8022", Target: "2222"},
			"the tunnels' own check": {Listen: "61990"},
		} {
			if err := ask(key, f); err == nil || !strings.Contains(err.Error(), "use the pairing code") {
				t.Errorf("%s to %s: %v", key, name, err)
			}
		}
	}
	if n := len(storedTunnels(t)); n != 0 {
		t.Fatalf("%d tunnels were saved", n)
	}
	if err := ask("l3:awg:client", tunnel.PortForward{Listen: "443", Target: "8443"}); err != nil {
		t.Fatalf("an ordinary service: %v", err)
	}
	// The port the tunnel itself waits on is none that needs a privilege, though 80 was free.
	if port := storedTunnels(t)[0].Settings.Port; port < 1024 {
		t.Errorf("the tunnel took port %d", port)
	}
}

// The server that uses a leave takes the port and addresses the other one picks: any network
// named there would be routed into the tunnel.
func TestTunnelBenchCreateTakesOnlyWhatItOffered(t *testing.T) {
	for name, place := range map[string]benchPlace{
		"another network": {Port: 0, Net4: netip.MustParsePrefix("8.8.8.0/30"), Net6: netip.MustParsePrefix("fd4d:4680::4/126")},
		"a wide network":  {Port: 0, Net4: netip.MustParsePrefix("10.80.0.0/16"), Net6: netip.MustParsePrefix("fd4d:4680::4/126")},
		"another port":    {Port: 22, Net4: netip.MustParsePrefix("10.80.3.4/30"), Net6: netip.MustParsePrefix("fd4d:4680::4/126")},
	} {
		b := savedBench(t, tunnel.RoleServer)
		undone := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var asked benchSetup
			_ = json.NewDecoder(r.Body).Decode(&asked)
			undone = undone || strings.HasSuffix(r.URL.Path, BenchPeerUndo)
			answer := place
			if answer.Port == 0 && len(asked.Ports) > 0 {
				answer.Port = asked.Ports[0]
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": answer})
		}))
		b.partner = &benchPartner{id: createdFrom, peer: benchPeer{base: srv.URL + "/", token: "t", client: srv.Client()}, until: time.Now().Add(time.Minute)}
		_, err := b.create(TunnelBenchCreateRequest{Id: createdFrom, Key: "l3:xdi:client", Name: "best", ForwardsText: "443", Other: BenchOtherLink})
		if err == nil || !strings.Contains(err.Error(), "not offered") || len(storedTunnels(t)) != 0 || !undone {
			t.Errorf("%s: %v, %d tunnels here, taken back there %v", name, err, len(storedTunnels(t)), undone)
		}
		srv.Close()
	}
}

// A pck tunnel saved on a port another one had just left stood there broken for a minute. The
// refusal names the port, so "Create tunnel" on a managed relay goes on to the next.
func TestAPckEndIsNotPutOnAPortStillClosing(t *testing.T) {
	s := initTunnelDB(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	served, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	_ = served.Close()
	_, _ = io.Copy(io.Discard, c)
	_ = c.Close()
	_ = l.Close()
	end := func(transport string) TunnelRequest {
		return TunnelRequest{Name: transport, Kind: tunnel.KindReverse, Role: tunnel.RoleServer, Enable: true, Settings: tunnel.TunnelSettings{
			Engine: tunnel.EngineV2, Transport: transport, Dialer: tunnel.RoleClient, Port: port, Token: tunnel.NewToken(),
		}}
	}
	if _, err := s.Add(end("pck")); err == nil || !strings.Contains(err.Error(), "port "+strconv.Itoa(port)) {
		t.Errorf("a pck end: %v", err)
	}
	off := end("pck")
	off.Enable = false
	made, err := s.Add(off)
	if err != nil {
		t.Fatalf("a pck end that is off and opens nothing: %v", err)
	}
	if err := s.Delete(made.Id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(end("tcpmux")); err != nil {
		t.Errorf("a tcpmux end, which does not mind them: %v", err)
	}
}

// The leave a link gives covers what its test can build, aimed at the test's other server,
// for a while, and nothing else of this panel.
func TestTunnelBenchLinksLeaveIsLimited(t *testing.T) {
	b := savedBench(t, tunnel.RoleServer)
	now := time.Now()
	b.now = func() time.Time { return now }
	secret := strings.Repeat("5a", 32)
	b.grant = &benchGrant{
		id: createdFrom, token: secret, until: now.Add(benchGrantFor), made: map[string]int{},
		self: tunnel.BenchSide{Role: tunnel.RoleServer, Addr4: "198.51.100.7"}, peer: tunnel.BenchSide{Role: tunnel.RoleClient, Addr4: "203.0.113.10"},
	}
	ask := func(change func(*benchSetup)) (*benchPlace, error) {
		a := benchSetup{
			Key: "l3:xdi:server", PairID: tunnel.NewPairID(), Token: tunnel.NewToken(), Name: "best",
			Used: []string{"10.80.0.0/30"}, Ports: []int{61003, 61005, 61007, 61009, 61011, 61013, 61015},
		}
		change(&a)
		raw, _ := json.Marshal(a)
		got, err := b.peer(BenchPeerSetup, raw)
		if err != nil {
			return nil, err
		}
		return got.(*benchPlace), nil
	}
	var pair string
	place, err := ask(func(a *benchSetup) {
		pair, a.Tuning.MTU = a.PairID, 1360
		a.Forwards = []tunnel.PortForward{{Listen: "443"}}
	})
	if err != nil {
		t.Fatal(err)
	}
	made := storedTunnels(t)[0]
	// The relay dials this kind, and it dials the server the test ran with, whatever was sent.
	if made.PairID != pair || made.Role != tunnel.RoleServer || made.Settings.RemoteAddr != "203.0.113.10" || made.Settings.MTU != 1360 ||
		made.Settings.Port != place.Port || place.Net4.String() != "10.80.0.4/30" {
		t.Fatalf("made %+v at %+v", made, place)
	}
	if !b.tokenMatches(secret) {
		t.Fatal("the link's credential no longer reaches its own leave")
	}
	for want, change := range map[string]func(*benchSetup){
		"not a tunnel":            func(a *benchSetup) { a.Key = "wireguard" },
		"MTU 9000":                func(a *benchSetup) { a.Tuning.MTU = 9000 },
		"secret is missing":       func(a *benchSetup) { a.Token = "short" },
		"port 443 is already":     func(a *benchSetup) { a.Forwards = []tunnel.PortForward{{Listen: "443"}} },
		"belongs to SSH":          func(a *benchSetup) { a.Forwards = []tunnel.PortForward{{Listen: "22"}} },
		"no port is free on both": func(a *benchSetup) { a.Ports = []int{place.Port} },
	} {
		if _, err := ask(change); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	for _, op := range []string{BenchPeerHello, BenchPeerEnd, BenchPeerTask, BenchPeerReport} {
		if _, err := b.peer(op, []byte(`{"op":"stop"}`)); !errors.Is(err, ErrTunnelBenchGone) {
			t.Errorf("%s after the test: %v", op, err)
		}
	}
	raw, _ := json.Marshal(benchPairRef{PairID: "0123456789abcdef"})
	if _, err := b.peer(BenchPeerUndo, raw); err == nil {
		t.Error("a tunnel this test did not make was taken away")
	}
	for range benchGrantTunnels - 1 {
		if _, err := ask(func(*benchSetup) {}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ask(func(*benchSetup) {}); err == nil || !strings.Contains(err.Error(), "already made") {
		t.Errorf("one tunnel too many: %v", err)
	}
	now = now.Add(benchGrantFor + time.Second)
	if b.tokenMatches(secret) {
		t.Error("the credential outlives the leave")
	}
	if _, err := ask(func(*benchSetup) {}); !errors.Is(err, ErrTunnelBenchGone) {
		t.Errorf("after an hour: %v", err)
	}
}

// A group sends its UDP ports on with a rule of the firewall, which no look at the open sockets shows: a kcp
// tunnel put on such a port would never hear from its other end.
func TestAPortAGroupForwardsIsNotFreeForATunnel(t *testing.T) {
	s := initTunnelDB(t)
	port := 0
	for p := 41000; port == 0; p++ {
		if s.tunnelPortFree(p) {
			port = p
		}
	}
	group := model.TunnelGroup{Name: "wg", Mode: tunnel.ModeFailover, Enable: true, Forwards: fmt.Sprintf(`[{"listen":"%d","proto":"udp"}]`, port)}
	if err := database.GetDB().Create(&group).Error; err != nil {
		t.Fatal(err)
	}
	if s.tunnelPortFree(port) {
		t.Fatalf("UDP %d is a group's and was offered to a tunnel", port)
	}
}
