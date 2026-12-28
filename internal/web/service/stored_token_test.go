package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func nodeRequest(change func(*NodeMutationRequest)) *NodeMutationRequest {
	req := &NodeMutationRequest{Name: "edge", Scheme: "https", Address: "node.example.com", Port: 2053, Enable: true}
	if change != nil {
		change(req)
	}
	return req
}

// INFRA-02: an account that may edit nodes could point a node at its own server and be sent the
// token it may not see.
func TestStoredNodeTokenGoesNowhereElse(t *testing.T) {
	setupConflictDB(t)
	svc := &NodeService{}
	token := "stored-token"
	view, err := svc.CreateFromRequest(nodeRequest(func(r *NodeMutationRequest) { r.ApiToken = &token }))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		change func(*NodeMutationRequest)
		want   error
	}{
		"address":             {func(r *NodeMutationRequest) { r.Address = "attacker.example" }, errNodeTokenAgain},
		"port":                {func(r *NodeMutationRequest) { r.Port = 8443 }, errNodeTokenAgain},
		"scheme":              {func(r *NodeMutationRequest) { r.Scheme, r.AllowPlainHttp = "http", true }, errNodeTokenAgain},
		"proxy":               {func(r *NodeMutationRequest) { r.ProxyURL = "http://attacker.example:3128" }, errNodeTokenAgain},
		"certificate ignored": {func(r *NodeMutationRequest) { r.TlsVerifyMode = "skip" }, errNodeTokenAgain},
		"same server":         {func(r *NodeMutationRequest) { r.Address, r.BasePath = "Node.Example.com", "/moved/" }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			node, err := svc.RuntimeNodeFromRequest(view.Id, nodeRequest(tc.change))
			if !errors.Is(err, tc.want) {
				t.Fatalf("testing the changed node: %v, want %v", err, tc.want)
			}
			if tc.want == nil && node.ApiToken != token {
				t.Fatalf("the node is tested with token %q", node.ApiToken)
			}
			if err := svc.UpdateFromRequest(view.Id, nodeRequest(tc.change)); !errors.Is(err, tc.want) {
				t.Fatalf("saving the changed node: %v, want %v", err, tc.want)
			}
			if tc.want == nil {
				return
			}
			saved, err := svc.GetById(view.Id)
			if err != nil || !strings.EqualFold(saved.Address, "node.example.com") || saved.Port != 2053 || saved.ProxyURL != "" {
				t.Fatalf("the refused change was saved: %+v (%v)", saved, err)
			}
			typed := "typed-again"
			again := nodeRequest(tc.change)
			again.ApiToken = &typed
			if node, err = svc.RuntimeNodeFromRequest(view.Id, again); err != nil || node.ApiToken != typed {
				t.Fatalf("with the token typed again: %+v, %v", node, err)
			}
		})
	}
}

func TestStoredRelayTokenGoesNowhereElse(t *testing.T) {
	setupConflictDB(t)
	received := map[string]string{}
	listen := func(name string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received[name] = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"success":true,"obj":[]}`))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	own, other := listen("own"), listen("other")
	s := &TunnelService{}
	relay, err := s.SaveRelay(0, "uk", own.URL+"/secret/", "relay-token", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveRelay(relay.Id, "uk", other.URL+"/secret/", "", false); !errors.Is(err, errRelayTokenAgain) {
		t.Fatalf("moving the relay without its token: %v, want %v", err, errRelayTokenAgain)
	}
	if _, err := s.SaveRelay(relay.Id, "london", own.URL+"/moved/", " ", false); err != nil {
		t.Fatalf("a new name and path on the same server: %v", err)
	}
	if _, err := s.RelayStatuses(relay.Id); err != nil {
		t.Fatal(err)
	}
	if received["own"] != "Bearer relay-token" || received["other"] != "" {
		t.Fatalf("tokens received: %v", received)
	}
	if _, err := s.SaveRelay(relay.Id, "uk", other.URL, "new-token", false); err != nil {
		t.Fatalf("moving the relay with a token: %v", err)
	}
	if _, err := s.RelayStatuses(relay.Id); err != nil || received["other"] != "Bearer new-token" {
		t.Fatalf("the moved relay received %q (%v)", received["other"], err)
	}
}

// A relay's answer must not send the pairing code, which holds the tunnel's secret, to another server.
func TestRelayRedirectIsNotFollowedElsewhere(t *testing.T) {
	setupConflictDB(t)
	reached := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer elsewhere.Close()
	relay := httptest.NewServer(http.RedirectHandler(elsewhere.URL+"/", http.StatusTemporaryRedirect))
	defer relay.Close()
	s := &TunnelService{}
	row, err := s.SaveRelay(0, "uk", relay.URL, "relay-token", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.withdrawFrom(row.Id, "5d1c0a9e7b2f4c11a0e3d8f6"); err == nil || !strings.Contains(err.Error(), "307") || reached {
		t.Fatalf("a redirecting relay: %v, the other server was reached: %v", err, reached)
	}
}

// INFRA-10: a token on http:// is readable to everyone between the two servers.
func TestPlainHTTPToAPublicAddressNeedsConsent(t *testing.T) {
	setupConflictDB(t)
	nodes, tunnels := &NodeService{}, &TunnelService{}
	token := "t"
	for host, public := range map[string]bool{
		"node.example.com": true, "203.0.113.9": true, "2001:db8::1": true, "10.0.0.7.example.com": true,
		"127.0.0.1": false, "::1": false, "localhost": false, "10.80.0.1": false, "192.168.1.4": false, "100.64.3.2": false, "fd00::2": false,
	} {
		t.Run(host, func(t *testing.T) {
			var want error
			if public {
				want = errPlainHTTP
			}
			req := nodeRequest(func(r *NodeMutationRequest) { r.Name, r.Scheme, r.Address, r.ApiToken = host, "http", host, &token })
			if _, err := nodes.RuntimeNodeFromRequest(0, req); !errors.Is(err, want) {
				t.Fatalf("testing a new node: %v, want %v", err, want)
			}
			if _, err := nodes.CreateFromRequest(req); !errors.Is(err, want) {
				t.Fatalf("adding a node: %v, want %v", err, want)
			}
			urlHost := host
			if strings.Contains(host, ":") {
				urlHost = "[" + host + "]"
			}
			if _, err := tunnels.SaveRelay(0, "uk", "http://"+urlHost+":2053/", token, false); !errors.Is(err, want) {
				t.Fatalf("adding a relay: %v, want %v", err, want)
			}
			req.Name, req.AllowPlainHttp = "accepted "+host, true
			if _, err := nodes.CreateFromRequest(req); err != nil {
				t.Fatalf("adding a node the admin accepts: %v", err)
			}
			if _, err := tunnels.SaveRelay(0, "uk", "http://"+urlHost+":2053/", token, true); err != nil {
				t.Fatalf("adding a relay the admin accepts: %v", err)
			}
		})
	}
}

func TestExistingPlainHTTPNodesAndRelaysStayEditable(t *testing.T) {
	setupConflictDB(t)
	node := &model.Node{Name: "old", Scheme: "http", Address: "203.0.113.9", Port: 2053, BasePath: "/", ApiToken: "t", Enable: true, TlsVerifyMode: "skip"}
	relay := &model.TunnelRelay{Name: "old", Url: "http://203.0.113.9:2053/"}
	for _, row := range []any{node, relay} {
		if err := database.GetDB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	svc, tunnels := &NodeService{}, &TunnelService{}
	rename := nodeRequest(func(r *NodeMutationRequest) {
		r.Name, r.Scheme, r.Address, r.TlsVerifyMode = "renamed", "http", "203.0.113.9", "skip"
	})
	if err := svc.UpdateFromRequest(node.Id, rename); err != nil {
		t.Fatalf("renaming a node on http: %v", err)
	}
	if _, err := tunnels.SaveRelay(relay.Id, "renamed", "http://203.0.113.9:2053/", "", false); err != nil {
		t.Fatalf("renaming a relay on http: %v", err)
	}
	token := "t"
	rename.Port, rename.ApiToken = 2054, &token
	if err := svc.UpdateFromRequest(node.Id, rename); !errors.Is(err, errPlainHTTP) {
		t.Fatalf("moving it to another port on http: %v, want %v", err, errPlainHTTP)
	}
}
