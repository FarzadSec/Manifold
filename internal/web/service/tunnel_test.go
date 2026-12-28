package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

type quietEngine struct{}

func (quietEngine) Reconcile([]tunnel.Tunnel)       {}
func (quietEngine) ReconcileGroups([]tunnel.Group)  {}
func (quietEngine) Statuses() []tunnel.TunnelStatus { return nil }

func initTunnelDB(t *testing.T) *TunnelService {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dir)
	dbtest.InitDB(t, filepath.Join(dir, "x-ui.db"))
	prev, prevListeners, prevChanged := tunnelManager, tunnelListeners, tunnelsChanged
	tunnelManager = func() tunnelEngine { return quietEngine{} }
	// What listens on the machine the tests run on is no part of them.
	tunnelListeners = func() []tunnel.Listener { return nil }
	tunnelsChanged = func() <-chan struct{} { return nil }
	relayFeatures.Clear()
	t.Cleanup(func() { tunnelManager, tunnelListeners, tunnelsChanged = prev, prevListeners, prevChanged })
	return &TunnelService{}
}

type recordingEngine struct{ applied chan []tunnel.Tunnel }

func (e recordingEngine) Reconcile(desired []tunnel.Tunnel) { e.applied <- desired }
func (recordingEngine) Statuses() []tunnel.TunnelStatus     { return nil }
func (recordingEngine) ReconcileGroups([]tunnel.Group)      {}

// A save is applied by the server's request loop, and the loop ends with the
// server's context, so no reconcile outlives a shutdown or the database.
func TestASavedTunnelIsAppliedByTheRequestLoopUntilItStops(t *testing.T) {
	s := initTunnelDB(t)
	engine := recordingEngine{applied: make(chan []tunnel.Tunnel, 4)}
	tunnelManager = func() tunnelEngine { return engine }
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { s.ServeReconcileRequests(ctx); close(stopped) }()
	t.Cleanup(func() { cancel(); <-stopped })

	v, err := s.Add(relayEnd(8443, tunnel.PortForward{Listen: "443"}))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for applied := false; !applied; {
		select {
		case desired := <-engine.applied:
			applied = len(desired) == 1 && desired[0].ID == v.Id
		case <-deadline:
			t.Fatalf("tunnel %d was not applied", v.Id)
		}
	}

	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the request loop kept running after its context ended")
	}
	// A request queued before the stop may have been applied already; only later ones count.
	for drained := false; !drained; {
		select {
		case <-engine.applied:
		default:
			drained = true
		}
	}
	if err := s.Delete(v.Id); err != nil {
		t.Fatal(err)
	}
	select {
	case desired := <-engine.applied:
		t.Fatalf("applied %+v after the loop stopped", desired)
	case <-time.After(200 * time.Millisecond):
	}
}

func relayEnd(port int, forwards ...tunnel.PortForward) TunnelRequest {
	return TunnelRequest{
		Name: "relay", Kind: tunnel.KindReverse, Role: tunnel.RoleServer, Enable: true,
		Settings: tunnel.TunnelSettings{Transport: "tcpmux", Port: port, Forwards: forwards},
	}
}

func TestTunnelSaveRefusesWhatAnotherUserHolds(t *testing.T) {
	s := initTunnelDB(t)
	if _, err := s.Add(relayEnd(8443, tunnel.PortForward{Listen: "443"})); err != nil {
		t.Fatal(err)
	}
	gre := TunnelRequest{
		Name: "gre", Kind: tunnel.KindGRE, Role: tunnel.RoleClient, Enable: true,
		Settings: tunnel.TunnelSettings{RemoteAddr: "198.51.100.7", LocalIP: "10.80.0.2/30", PeerIP: "10.80.0.1"},
	}
	if _, err := s.Add(gre); err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Create(&model.Inbound{Port: 9443, Enable: true, Protocol: model.VLESS, Tag: "in-9443"}).Error; err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		req     TunnelRequest
		wantErr string
	}{
		{"tunnel port of another tunnel", relayEnd(8443), "port 8443 is already used by tunnel"},
		{"forwarded port of another tunnel", relayEnd(8444, tunnel.PortForward{Listen: "440-445"}), "port 443 is already used by tunnel"},
		{"port of an inbound", relayEnd(9443), "port 9443 is used by an inbound"},
		{"SSH", relayEnd(8445, tunnel.PortForward{Listen: "22"}), "port 22 belongs to SSH"},
		{"overlapping tunnel addresses", TunnelRequest{
			Name: "gre2", Kind: tunnel.KindGRE, Role: tunnel.RoleClient,
			Settings: tunnel.TunnelSettings{RemoteAddr: "198.51.100.8", LocalIP: "10.80.0.1/29", PeerIP: "10.80.0.3"},
		}, `overlap those of tunnel "gre"`},
		{"a second link of a kind to the same server", TunnelRequest{
			Name: "gre3", Kind: tunnel.KindGRE, Role: tunnel.RoleClient, Enable: true,
			Settings: tunnel.TunnelSettings{RemoteAddr: "198.51.100.7", LocalIP: "10.80.1.2/30", PeerIP: "10.80.1.1"},
		}, `tunnel "gre" is already the one gre link the kernel can hold to 198.51.100.7`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.Add(tt.req)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
	gre.Name, gre.Settings.LocalIP, gre.Settings.PeerIP, gre.Settings.Key = "keyed", "10.80.1.2/30", "10.80.1.1", 7
	if _, err := s.Add(gre); err != nil {
		t.Errorf("a GRE link told apart by its key: %v", err)
	}
}

// The owning panel updates its relay by sending the code again: the relay must
// change its end in place, not add a second one on the same ports.
func TestImportReplacesTheEndOfTheSamePair(t *testing.T) {
	owner := initTunnelDB(t)
	v, err := owner.Add(TunnelRequest{
		Name: "iran", Kind: tunnel.KindReverse, Role: tunnel.RoleClient, Enable: true,
		Settings: tunnel.TunnelSettings{Transport: "tcpmux", Port: 8443, RemoteAddr: "relay.example.com", Forwards: []tunnel.PortForward{{Listen: "443"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := owner.Pairing(v.Id, "203.0.113.10")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Delete(&model.TunnelEnd{}, v.Id).Error; err != nil {
		t.Fatal(err)
	}

	imported, err := owner.Import(first.Code)
	if err != nil {
		t.Fatal(err)
	}
	if imported.Role != tunnel.RoleServer || imported.PairId != v.PairId {
		t.Fatalf("imported end = %+v", imported)
	}
	end, _ := tunnelFromRow(&model.TunnelEnd{Id: imported.Id, PairId: imported.PairId, Name: "iran", Kind: imported.Kind, Role: imported.Role, Settings: `{"transport":"tcpmux","port":8443,"forwards":[{"listen":"443"},{"listen":"8080"}]}`})
	end.Role = tunnel.RoleClient
	end.Settings.RemoteAddr = "relay.example.com"
	second, err := tunnel.PairingCode(end, "203.0.113.10")
	if err != nil {
		t.Fatal(err)
	}
	again, err := owner.Import(second)
	if err != nil {
		t.Fatal(err)
	}
	var count int64
	database.GetDB().Model(&model.TunnelEnd{}).Count(&count)
	if again.Id != imported.Id || count != 1 || len(again.Settings.Forwards) != 2 {
		t.Fatalf("second import: id %d (want %d), %d rows, forwards %+v", again.Id, imported.Id, count, again.Settings.Forwards)
	}
}

type fakeRelay struct {
	mu    sync.Mutex
	calls []string
	codes []string
	// engines is what a relay of 0.28 or later answers of itself; an older one has no such page.
	engines *TunnelEngines
	// refuses is the error it gives instead of taking a tunnel.
	refuses string
	// silent is how many of the next imports it takes and then drops the connection on, unanswered.
	silent int
	// helpers are the archives it was sent, by tool.
	helpers map[string]string
}

func (f *fakeRelay) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer relay-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = r.ParseMultipartForm(1 << 20)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		w.Header().Set(VersionHeader, "0.13.0")
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/engines") && f.engines == nil:
			w.WriteHeader(http.StatusNotFound)
			return
		case strings.HasSuffix(path, "/engines"):
			raw, _ := json.Marshal(f.engines)
			_, _ = fmt.Fprintf(w, `{"success":true,"obj":%s}`, raw)
			return
		case strings.HasSuffix(path, "/helpers/install"):
			file, _, err := r.FormFile("archive")
			if err != nil {
				_, _ = w.Write([]byte(`{"success":false,"msg":"no archive"}`))
				return
			}
			raw, _ := io.ReadAll(file)
			f.helpers[r.FormValue("tool")] = string(raw)
		case strings.HasSuffix(path, "/import") && f.refuses != "":
			_, _ = fmt.Fprintf(w, `{"success":false,"msg":%q}`, f.refuses)
			return
		}
		if code := r.PostForm.Get("code"); code != "" {
			f.codes = append(f.codes, code)
			if f.silent > 0 {
				f.silent--
				panic(http.ErrAbortHandler)
			}
		}
		if id := r.PostForm.Get("pairId"); id != "" {
			f.calls[len(f.calls)-1] += " " + id
		}
		_, _ = w.Write([]byte(`{"success":true,"msg":"","obj":null}`))
	})
}

func TestARelayedTunnelIsSetUpAndRemovedOnTheRelay(t *testing.T) {
	s := initTunnelDB(t)
	relay := &fakeRelay{}
	srv := httptest.NewServer(relay.handler())
	t.Cleanup(srv.Close)
	row, err := s.SaveRelay(0, "uk", srv.URL+"/secret", "relay-secret", false)
	if err != nil {
		t.Fatal(err)
	}
	if row.Url != srv.URL+"/secret/" {
		t.Fatalf("url = %q, want the base path to end in a slash", row.Url)
	}
	v, err := s.Add(TunnelRequest{
		Name: "uk", Kind: tunnel.KindGRE, Role: tunnel.RoleClient, Enable: true, RelayId: row.Id,
		Settings: tunnel.TunnelSettings{
			RemoteAddr: "198.51.100.7", PublicAddr: "203.0.113.10", LocalIP: "10.80.0.2/30", PeerIP: "10.80.0.1",
			Forwards: []tunnel.PortForward{{Listen: "443"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(relay.codes) != 1 {
		t.Fatalf("the relay got %d codes, want 1 (calls %v)", len(relay.codes), relay.calls)
	}
	other, err := tunnel.ParsePairingCode(relay.codes[0])
	if err != nil {
		t.Fatal(err)
	}
	if other.Role != tunnel.RoleServer || other.Settings.RemoteAddr != "203.0.113.10" || other.Settings.PeerIP != "10.80.0.2" {
		t.Fatalf("relay's end = %+v", other)
	}
	var seen model.TunnelRelay
	database.GetDB().First(&seen, row.Id)
	if seen.Version != "0.13.0" {
		t.Fatalf("the relay's version is recorded as %q after it answered as 0.13.0", seen.Version)
	}
	if err := s.Delete(v.Id); err != nil {
		t.Fatal(err)
	}
	want := "POST /secret/panel/api/tunnels/withdraw " + v.PairId
	if last := relay.calls[len(relay.calls)-1]; last != want {
		t.Fatalf("last relay call = %q, want %q", last, want)
	}
}

// strongSwan on this server holds UDP 500 and 4500 for its L2TP inbound; a relay forward there
// would take IPsec away from that inbound's users.
func TestTunnelCannotForwardIPsecPortsOfThisServersL2TP(t *testing.T) {
	s := initTunnelDB(t)
	ipsec := relayEnd(8446, tunnel.PortForward{Listen: "500", Proto: tunnel.ProtoBoth})
	if _, err := s.Add(ipsec); err != nil {
		t.Fatalf("UDP 500 with no L2TP inbound here: %v", err)
	}
	if err := database.GetDB().Create(&model.Inbound{Port: 1701, Enable: true, Protocol: model.L2TP, Tag: "l2tp"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(relayEnd(8447, tunnel.PortForward{Listen: "4500", Proto: tunnel.ProtoBoth})); err == nil || !strings.Contains(err.Error(), "port 4500 belongs to this server's L2TP inbound") {
		t.Fatalf("error = %v", err)
	}
}

func TestGroupKeepsItsBackupsAndStickiness(t *testing.T) {
	s := initTunnelDB(t)
	var ids []int
	for i := range 3 {
		v, err := s.Add(TunnelRequest{
			Name: fmt.Sprintf("gre%d", i), Kind: tunnel.KindGRE, Role: tunnel.RoleServer, Enable: true,
			Settings: tunnel.TunnelSettings{RemoteAddr: fmt.Sprintf("198.51.100.%d", 10+i), LocalIP: fmt.Sprintf("10.8%d.0.1/30", i), PeerIP: fmt.Sprintf("10.8%d.0.2", i)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, v.Id)
	}
	saved, err := s.SaveGroup(0, TunnelGroupRequest{
		Name: "ipsec", Mode: tunnel.ModeBalance, Members: ids[:2], Backups: ids[2:], Sticky: true, Enable: true,
		Forwards: []tunnel.PortForward{{Listen: "500", Proto: tunnel.ProtoUDP}, {Listen: "4500", Proto: tunnel.ProtoUDP}},
	})
	if err != nil {
		t.Fatal(err)
	}
	groups, err := s.ListGroups()
	if err != nil || len(groups) != 1 || !groups[0].Sticky || len(groups[0].Backups) != 1 || groups[0].Backups[0] != ids[2] || groups[0].Id != saved.Id {
		t.Fatalf("groups = %+v (%v)", groups, err)
	}
	if err := s.Delete(ids[2]); err == nil || !strings.Contains(err.Error(), "ipsec") {
		t.Fatalf("deleting a backup the group lists: %v", err)
	}
}

// 0.27 let two keyless GRE links to one server be stored with one of them off. The kernel holds the one that is on,
// and that one could not be edited any more; what has to be refused is having both on.
func TestATwinLinkThatIsOffDoesNotBlockTheOneThatIsOn(t *testing.T) {
	s := initTunnelDB(t)
	link := func(name string, n int, on bool, ports ...string) TunnelRequest {
		return TunnelRequest{Name: name, Kind: tunnel.KindGRE, Role: tunnel.RoleClient, Enable: on, Settings: tunnel.TunnelSettings{
			RemoteAddr: "198.51.100.7", PublicAddr: "203.0.113.10", LocalIP: fmt.Sprintf("10.80.%d.2/30", n), PeerIP: fmt.Sprintf("10.80.%d.1", n), Forwards: forwardsOn(ports...),
		}}
	}
	a, err := s.Add(link("a", 0, true, "443"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Add(link("b", 1, false, "443"))
	if err != nil {
		t.Fatalf("a twin that is off: %v", err)
	}
	if b.Enable || storedTunnel(t, b.Id).Enabled {
		t.Fatal("a tunnel that was added switched off is on")
	}
	if _, err := s.Update(a.Id, link("a", 0, true, "443", "8443")); err != nil {
		t.Fatalf("a port for the link that is on: %v", err)
	}
	if _, err := s.Update(b.Id, link("b", 1, true, "443")); err == nil || !strings.Contains(err.Error(), `tunnel "a" is already the one gre link`) {
		t.Fatalf("both on: %v", err)
	}
	if _, err := s.Add(link("c", 2, true, "443")); err == nil || !strings.Contains(err.Error(), "already the one gre link") {
		t.Fatalf("a new twin that is on: %v", err)
	}
	// Both on is what 0.27 stored as well; each must be free to change, or neither could be put right.
	if err := database.GetDB().Model(&model.TunnelEnd{}).Where("id = ?", b.Id).Update("enable", true).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(a.Id, link("a", 0, true, "9443")); err != nil {
		t.Fatalf("a change of one of two that were both on before: %v", err)
	}
}

func TestGUEIsRefusedBesideAPlainIPIPLink(t *testing.T) {
	s := initTunnelDB(t)
	at := func(name string, n int, kind string, more tunnel.TunnelSettings) TunnelRequest {
		more.RemoteAddr, more.PublicAddr = "198.51.100.7", "203.0.113.10"
		more.LocalIP, more.PeerIP = fmt.Sprintf("10.80.%d.2/30", n), fmt.Sprintf("10.80.%d.1", n)
		return TunnelRequest{Name: name, Kind: kind, Role: tunnel.RoleClient, Enable: true, Settings: more}
	}
	backpack := func(carrier string, key uint32) tunnel.TunnelSettings {
		return tunnel.TunnelSettings{Engine: tunnel.EngineV2, Carrier: carrier, Port: 8443, Token: v2TestToken, Key: key}
	}
	if _, err := s.Add(at("plain", 0, tunnel.KindIPIP, tunnel.TunnelSettings{})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(at("gue", 1, tunnel.KindL3, backpack(tunnel.CarrierGUEIPIP, 0))); err == nil || !strings.Contains(err.Error(), `tunnel "plain" is already the one ipip link`) {
		t.Fatalf("gue-ipip beside a plain ipip link: %v", err)
	}
	// BackPack's GRE links have a key, which tells them from the panel's own unless it is the same.
	if _, err := s.Add(at("gre", 2, tunnel.KindGRE, tunnel.TunnelSettings{Key: 7})); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(at("same key", 3, tunnel.KindL3, backpack(tunnel.CarrierFOUGRE, 7))); err == nil || !strings.Contains(err.Error(), `tunnel "gre" is already the one gre link`) {
		t.Fatalf("fou-gre with the key of a gre link: %v", err)
	}
	if _, err := s.Add(at("own key", 3, tunnel.KindL3, backpack(tunnel.CarrierFOUGRE, 0))); err != nil {
		t.Fatalf("fou-gre with a key of its own: %v", err)
	}
}
