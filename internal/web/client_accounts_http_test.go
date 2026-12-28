package web

import (
	"encoding/json"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
)

// A sales bot renews a one-person service into a plan for two through the API: the panel answers
// with both accounts, and a reseller reaches the route for its own users only.
func TestServiceAccountsRoute(t *testing.T) {
	f := newAccessFixture(t)
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	seller, sellerTok := f.reseller(t, "seller", model.User{})
	f.must(t, adminTok, "/clients/add", `{"client":{"email":"house","userLimit":1},"inboundIds":[`+itoa(f.inbound.Id)+`]}`)
	f.must(t, sellerTok, "/clients/add", `{"client":{"email":"bought","userLimit":1},"inboundIds":[`+itoa(f.inbound.Id)+`]}`)

	reply := f.must(t, adminTok, "/clients/house/accounts", `{"count":2,"accounts":[],"userLimit":2}`)
	var got service.ClientAccountsResult
	if err := json.Unmarshal(reply.Obj, &got); err != nil {
		t.Fatalf("answer %s: %v", reply.Obj, err)
	}
	if len(got.Accounts) != 2 || got.Accounts[1].Email != "house_2" || !got.Accounts[1].Created || got.Accounts[1].SubID == "" {
		t.Fatalf("answer = %s", reply.Obj)
	}
	if second, first := storedUser(t, "house_2"), storedUser(t, "house"); second.UserLimit != 2 || first.UserLimit != 2 || second.OwnerId != first.OwnerId {
		t.Fatalf("second account = %+v", second)
	}

	if f.post(t, sellerTok, "/clients/house/accounts", `{"count":2}`).Success {
		t.Fatal("a reseller added an account to a user it does not own")
	}
	if f.post(t, sellerTok, "/clients/bought/accounts", `{"count":1,"accounts":["house_2"]}`).Success {
		t.Fatal("a reseller removed another account's user")
	}
	storedUser(t, "house_2")
	f.must(t, sellerTok, "/clients/bought/accounts", `{"count":2}`)
	if second := storedUser(t, "bought_2"); second.OwnerId != seller.Id {
		t.Fatalf("the reseller's second account belongs to %d, want %d", second.OwnerId, seller.Id)
	}
}
