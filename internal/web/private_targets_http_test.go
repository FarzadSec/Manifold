package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
)

// countingServer answers every request with status and a body the caller must never see.
func countingServer(t *testing.T, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write([]byte("internal-service-secret"))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// P6-02: an account limited to managing users must not have the server read a service on its
// own loopback or network for it; the account that runs the panel may import from one.
func TestImportFromAPanelOnAPrivateAddressNeedsAFullAdmin(t *testing.T) {
	f := newAccessFixture(t)
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator})
	srv, hits := countingServer(t, http.StatusBadGateway)
	body, _ := json.Marshal(map[string]string{"kind": "remnawave", "url": srv.URL, "token": "t"})

	for name, token := range map[string]string{
		"an operator":              f.token(t, "op", panel.TokenAccess{UserId: op.Id}),
		"a token with users:write": f.token(t, "users", panel.TokenAccess{UserId: f.owner.Id, Permissions: []string{access.UsersWrite}}),
	} {
		_, reply := f.call(t, token, http.MethodPost, "/import/remote", string(body))
		if reply.Success || !strings.Contains(reply.Msg, "blocked private/internal address") || hits.Load() != 0 {
			t.Fatalf("%s reached a loopback service: %q, %d requests", name, reply.Msg, hits.Load())
		}
	}
	admin := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	_, reply := f.call(t, admin, http.MethodPost, "/import/remote", string(body))
	if hits.Load() != 1 || reply.Success || strings.Contains(reply.Msg, "internal-service-secret") {
		t.Fatalf("full admin: %q after %d requests", reply.Msg, hits.Load())
	}
}

// postForm sends values the way the panel's forms do, as application/x-www-form-urlencoded.
func (f *accessFixture) postForm(t *testing.T, token, path string, values url.Values) apiReply {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/panel/api"+path, strings.NewReader(values.Encode()))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	f.engine.ServeHTTP(rec, req)
	var reply apiReply
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return reply
}

const refusedPrivateReach = "only an account that runs the panel"

// P6-04: allowPrivate was a form field any tools:write account set for itself, which turned the
// certificate and REALITY probes into a port scanner of the server's own network.
func TestOnlyAFullAdminLiftsTheGuardForAProbe(t *testing.T) {
	f := newAccessFixture(t)
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator})
	opTok := f.token(t, "op", panel.TokenAccess{UserId: op.Id})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	target := strings.TrimPrefix(srv.URL, "https://")

	if reply := f.postForm(t, opTok, "/server/getRemoteCertHash", url.Values{"server": {target}, "allowPrivate": {"true"}}); reply.Success || !strings.Contains(reply.Msg, refusedPrivateReach) {
		t.Fatalf("an operator pinned a loopback server: %+v", reply)
	}
	if reply := f.postForm(t, opTok, "/server/scanRealityTarget", url.Values{"target": {target}, "allowPrivate": {"true"}}); reply.Success || !strings.Contains(reply.Msg, refusedPrivateReach) {
		t.Fatalf("an operator scanned a loopback server: %+v", reply)
	}
	if conns.Load() != 0 {
		t.Fatalf("the operator's probes reached the server %d times", conns.Load())
	}
	reply := f.postForm(t, adminTok, "/server/getRemoteCertHash", url.Values{"server": {target}, "allowPrivate": {"true"}})
	sum := sha256.Sum256(srv.Certificate().Raw)
	if !reply.Success || !strings.Contains(string(reply.Obj), hex.EncodeToString(sum[:])) {
		t.Fatalf("a full admin could not pin a server on this machine: %+v", reply)
	}
}

// P6-04: allowPrivate was stored on the subscription as its creator asked, so any pool:write
// account could fetch from the server's own network for good.
func TestOnlyAFullAdminLetsAnOutboundSubscriptionReachPrivateAddresses(t *testing.T) {
	f := newAccessFixture(t)
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator})
	opTok := f.token(t, "op", panel.TokenAccess{UserId: op.Id})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	srv, hits := countingServer(t, http.StatusOK)
	sub := func(u, remark string) url.Values {
		return url.Values{"url": {u}, "remark": {remark}, "allowPrivate": {"true"}, "enabled": {"false"}}
	}
	stored := func() []model.OutboundSubscription {
		var rows []model.OutboundSubscription
		database.GetDB().Order("id").Find(&rows)
		return rows
	}

	if reply := f.postForm(t, opTok, "/xray/outbound-subs/parse", sub(srv.URL+"/a", "")); reply.Success || !strings.Contains(reply.Msg, refusedPrivateReach) || hits.Load() != 0 {
		t.Fatalf("an operator previewed a loopback subscription: %+v, %d requests", reply, hits.Load())
	}
	if reply := f.postForm(t, opTok, "/xray/outbound-subs", sub(srv.URL+"/a", "op")); reply.Success || len(stored()) != 0 {
		t.Fatalf("an operator stored a loopback subscription: %+v", reply)
	}
	if reply := f.postForm(t, adminTok, "/xray/outbound-subs", sub(srv.URL+"/a", "owner")); !reply.Success {
		t.Fatalf("a full admin could not add a subscription on this machine: %s", reply.Msg)
	}
	id := strconv.Itoa(stored()[0].Id)
	if reply := f.postForm(t, opTok, "/xray/outbound-subs/"+id, sub(srv.URL+"/a", "renamed")); !reply.Success {
		t.Fatalf("an operator could not rename the full admin's subscription: %s", reply.Msg)
	}
	if reply := f.postForm(t, opTok, "/xray/outbound-subs/"+id, sub(srv.URL+"/b", "moved")); reply.Success || !strings.Contains(reply.Msg, refusedPrivateReach) {
		t.Fatalf("an operator moved the allowance to another address: %+v", reply)
	}
	if got := stored()[0]; got.Remark != "renamed" || got.Url != srv.URL+"/a" || !got.AllowPrivate {
		t.Fatalf("stored subscription = %+v", got)
	}
}

// P6-04: a node's allowPrivateAddress let any nodes:write account probe the server's own network.
func TestOnlyAFullAdminLetsANodeReachPrivateAddresses(t *testing.T) {
	f := newAccessFixture(t)
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator})
	opTok := f.token(t, "op", panel.TokenAccess{UserId: op.Id})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	home, homeHits := countingServer(t, http.StatusOK)
	other, otherHits := countingServer(t, http.StatusOK)
	port := func(s *httptest.Server) int { return s.Listener.Addr().(*net.TCPAddr).Port }
	node := func(name string, p int) string {
		body, _ := json.Marshal(map[string]any{
			"name": name, "scheme": "http", "address": "127.0.0.1", "port": p, "basePath": "/",
			"apiToken": "tok", "enable": true, "allowPrivateAddress": true,
		})
		return string(body)
	}

	for _, path := range []string{"/nodes/test", "/nodes/certFingerprint", "/nodes/add"} {
		if _, reply := f.call(t, opTok, http.MethodPost, path, node("n1", port(other))); reply.Success || !strings.Contains(reply.Msg, refusedPrivateReach) {
			t.Fatalf("%s for an operator: %+v", path, reply)
		}
	}
	if otherHits.Load() != 0 {
		t.Fatalf("the operator's node requests reached a loopback service %d times", otherHits.Load())
	}
	if _, reply := f.call(t, adminTok, http.MethodPost, "/nodes/test", node("n1", port(other))); strings.Contains(reply.Msg, refusedPrivateReach) || otherHits.Load() == 0 {
		t.Fatalf("a full admin could not test a node on this network: %+v", reply)
	}
	stored := model.Node{Name: "lan", Scheme: "http", Address: "127.0.0.1", Port: port(home), BasePath: "/", ApiToken: "tok", Enable: true, AllowPrivateAddress: true}
	if err := database.GetDB().Create(&stored).Error; err != nil {
		t.Fatal(err)
	}
	update := "/nodes/update/" + strconv.Itoa(stored.Id)
	if _, reply := f.call(t, opTok, http.MethodPost, update, node("lan", port(home))); strings.Contains(reply.Msg, refusedPrivateReach) || homeHits.Load() == 0 {
		t.Fatalf("an operator could not edit a node the full admin put on this network: %+v", reply)
	}
	before := otherHits.Load()
	if _, reply := f.call(t, opTok, http.MethodPost, update, node("lan", port(other))); reply.Success || !strings.Contains(reply.Msg, refusedPrivateReach) || otherHits.Load() != before {
		t.Fatalf("an operator moved the node's allowance to another address: %+v", reply)
	}
}

// PA-16 left an operator's external subscription free to name an address on this server's network,
// which the subscription then fetched, with its outcome shown back as the link's last error.
func TestOnlyAFullAdminPointsAnExternalSubscriptionInside(t *testing.T) {
	f := newAccessFixture(t)
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator})
	opTok := f.token(t, "op", panel.TokenAccess{UserId: op.Id})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	if reply := f.addClient(t, adminTok, "c1"); !reply.Success {
		t.Fatalf("add client: %s", reply.Msg)
	}
	links := func(values ...string) string {
		var rows []map[string]string
		for _, v := range values {
			rows = append(rows, map[string]string{"kind": "subscription", "value": v})
		}
		body, _ := json.Marshal(map[string]any{"externalLinks": rows})
		return string(body)
	}
	stored := func() []string {
		var values []string
		database.GetDB().Model(&model.ClientExternalLink{}).Order("sort_index").Pluck("value", &values)
		return values
	}
	const inside, other, public = "http://127.0.0.1:2096/sub/x", "http://10.0.0.5/sub/y", "https://provider.example/sub/z"

	if _, reply := f.call(t, opTok, http.MethodPost, "/clients/c1/externalLinks", links(inside)); reply.Success || !strings.Contains(reply.Msg, refusedPrivateReach) {
		t.Fatalf("an operator pointed a subscription at this server: %+v", reply)
	}
	if got := stored(); len(got) != 0 {
		t.Fatalf("stored %v after a refusal", got)
	}
	if _, reply := f.call(t, adminTok, http.MethodPost, "/clients/c1/externalLinks", links(inside)); !reply.Success {
		t.Fatalf("a full admin could not: %s", reply.Msg)
	}
	if _, reply := f.call(t, opTok, http.MethodPost, "/clients/c1/externalLinks", links(inside, public)); !reply.Success {
		t.Fatalf("an operator could not add a link beside the full admin's: %s", reply.Msg)
	}
	if _, reply := f.call(t, opTok, http.MethodPost, "/clients/c1/externalLinks", links(other)); reply.Success || !strings.Contains(reply.Msg, refusedPrivateReach) {
		t.Fatalf("an operator swapped in another inside address: %+v", reply)
	}
	if got := stored(); strings.Join(got, " ") != inside+" "+public {
		t.Fatalf("stored %v", got)
	}
}
