package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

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
