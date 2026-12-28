package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
)

// M3: the OpenVPN form learns from the panel which of its extra lines profiles leave out, and why.
func TestTheOpenVPNFormIsToldWhichExtraLinesProfilesLeaveOut(t *testing.T) {
	f := newAccessFixture(t)
	token := f.token(t, "owner", panel.TokenAccess{UserId: f.owner.Id})
	ask := func(lines string) []service.OpenVPNRefusedLine {
		t.Helper()
		form := url.Values{"lines": {lines}}
		req := httptest.NewRequest(http.MethodPost, "/panel/api/server/openvpnProfileLines", strings.NewReader(form.Encode()))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		f.engine.ServeHTTP(rec, req)
		var reply apiReply
		var refused []service.OpenVPNRefusedLine
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || !reply.Success || json.Unmarshal(reply.Obj, &refused) != nil || refused == nil {
			t.Fatalf("answer %d %s", rec.Code, rec.Body.String())
		}
		return refused
	}
	if got := ask("sndbuf 0\nroute-nopull"); len(got) != 0 {
		t.Fatalf("connection settings were refused: %+v", got)
	}
	got := ask("sndbuf 0\nhttp-proxy proxy.example 8080 logins.txt\nmanagement 0.0.0.0 7505")
	if len(got) != 2 || got[0].Line != "http-proxy proxy.example 8080 logins.txt" || !strings.Contains(got[0].Reason, "names a file") ||
		got[1].Line != "management 0.0.0.0 7505" || !strings.Contains(got[1].Reason, "not a connection setting") {
		t.Fatalf("refused %+v", got)
	}
}
