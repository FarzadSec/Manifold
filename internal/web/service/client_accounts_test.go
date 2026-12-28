package service

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
)

func intPtr(v int) *int { return &v }

var mainAdmin = ClientAccess{Actor: &access.Actor{UserId: 1, Tier: access.TierAdmin}}

// accountsFixture is one sold service on two WireGuard locations, a VLESS and an OpenVPN inbound.
type accountsFixture struct {
	svc            *ClientService
	inboundSvc     *InboundService
	de, nl, vl, ov *model.Inbound
}

func newAccountsFixture(t *testing.T, owner int) accountsFixture {
	t.Helper()
	setupBulkDB(t)
	f := accountsFixture{svc: &ClientService{}, inboundSvc: &InboundService{}}
	f.de = mkInbound(t, 52330, model.WireGuard, `{"secretKey":"`+wgTestSecretKey()+`","subnetIp":"10.66.0.0","subnetCidr":24,"clients":[]}`)
	f.nl = mkInbound(t, 52331, model.WireGuard, `{"secretKey":"`+wgTestSecretKey()+`","subnetIp":"10.67.0.0","subnetCidr":24,"clients":[]}`)
	f.vl = mkInbound(t, 52332, model.VLESS, `{"clients":[],"decryption":"none"}`)
	f.ov = mkInbound(t, 52333, model.OpenVPN, openvpnSettings(t, `{"clients":[]}`))
	if _, err := f.svc.CreateOwned(f.inboundSvc, &ClientCreatePayload{
		Client: model.Client{
			Email: "svc", Enable: true, UserLimit: 1, TotalGB: 50 << 30, ExpiryTime: time.Now().Add(30 * 24 * time.Hour).UnixMilli(),
			TgID: 777, Group: "shop", Comment: "bot sale",
		},
		InboundIds: []int{f.de.Id, f.nl.Id, f.vl.Id, f.ov.Id},
		LimitHwid:  1,
	}, owner); err != nil {
		t.Fatalf("create the sold service: %v", err)
	}
	return f
}

func (f accountsFixture) peer(t *testing.T, ib *model.Inbound, email string) (model.Client, bool) {
	t.Helper()
	fresh, err := f.inboundSvc.GetInbound(ib.Id)
	if err != nil {
		t.Fatal(err)
	}
	clients, err := f.inboundSvc.GetClients(fresh)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range clients {
		if c.Email == email {
			return c, true
		}
	}
	return model.Client{}, false
}

func (f accountsFixture) record(t *testing.T, email string) *model.ClientRecord {
	t.Helper()
	rec, err := f.svc.GetRecordByEmail(nil, email)
	if err != nil {
		t.Fatalf("record %s: %v", email, err)
	}
	return rec
}

func recordCount(t *testing.T) int64 {
	t.Helper()
	var n int64
	if err := database.GetDB().Model(&model.ClientRecord{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// The bug: a one-user service renewed as a two-user plan kept one WireGuard config and a
// limit of one. The second person must get an account of their own, the first keeps its own.
func TestUpgradeToTwoAccountsGivesTheSecondPersonTheirOwnConfigs(t *testing.T) {
	f := newAccountsFixture(t, 0)
	baseDE, _ := f.peer(t, f.de, "svc")
	baseNL, _ := f.peer(t, f.nl, "svc")
	before := f.record(t, "svc")

	res, _, err := f.svc.SetAccounts(mainAdmin, f.inboundSvc, "svc", ClientAccountsRequest{
		Count: 2, UserLimit: intPtr(2), LimitHwid: intPtr(2),
	})
	if err != nil {
		t.Fatalf("SetAccounts: %v", err)
	}
	if len(res.Accounts) != 2 || res.Accounts[0].Email != "svc" || res.Accounts[0].Created ||
		res.Accounts[1].Email != "svc_2" || !res.Accounts[1].Created || len(res.Removed) != 0 {
		t.Fatalf("result = %+v", res)
	}

	for _, ib := range []*model.Inbound{f.de, f.nl} {
		base, _ := f.peer(t, ib, "svc")
		want := baseDE
		if ib == f.nl {
			want = baseNL
		}
		if base.PublicKey != want.PublicKey || base.PrivateKey != want.PrivateKey || !slices.Equal(base.AllowedIPs, want.AllowedIPs) {
			t.Fatalf("inbound %d: the first person's config changed: %+v, was %+v", ib.Id, base, want)
		}
	}
	secondDE, okDE := f.peer(t, f.de, "svc_2")
	secondNL, okNL := f.peer(t, f.nl, "svc_2")
	if !okDE || !okNL {
		t.Fatalf("the second account is missing from a WireGuard location: de=%v nl=%v", okDE, okNL)
	}
	if secondDE.PublicKey == "" || secondDE.PublicKey == baseDE.PublicKey || secondDE.PublicKey != secondNL.PublicKey {
		t.Fatalf("second account's keys: de %q nl %q, first %q", secondDE.PublicKey, secondNL.PublicKey, baseDE.PublicKey)
	}
	if len(secondDE.AllowedIPs) != 1 || !strings.HasPrefix(secondDE.AllowedIPs[0], "10.66.") || secondDE.AllowedIPs[0] == baseDE.AllowedIPs[0] ||
		len(secondNL.AllowedIPs) != 1 || !strings.HasPrefix(secondNL.AllowedIPs[0], "10.67.") || secondNL.AllowedIPs[0] == baseNL.AllowedIPs[0] {
		t.Fatalf("second account's addresses: de %v nl %v; first de %v nl %v", secondDE.AllowedIPs, secondNL.AllowedIPs, baseDE.AllowedIPs, baseNL.AllowedIPs)
	}
	if _, ok := f.peer(t, f.vl, "svc_2"); !ok {
		t.Fatal("the second account is missing from the VLESS inbound")
	}

	base, second := f.record(t, "svc"), f.record(t, "svc_2")
	if base.UUID != before.UUID || base.SubID != before.SubID || base.Password != before.Password {
		t.Fatalf("the first account's credentials changed: %+v, was %+v", base, before)
	}
	if base.Password == "" || second.UUID == "" || second.UUID == base.UUID || second.SubID == "" || second.SubID == base.SubID ||
		second.Password == "" || second.Password == base.Password {
		t.Fatalf("the second account shares credentials: %+v / %+v", second, base)
	}
	if second.TotalGB != base.TotalGB || second.ExpiryTime != base.ExpiryTime || second.TgID != 777 || second.Group != "shop" || !second.Enable {
		t.Fatalf("the second account is not the first one's plan: %+v", second)
	}
	for _, rec := range []*model.ClientRecord{base, second} {
		if rec.UserLimit != 2 || rec.LimitHwid != 2 {
			t.Fatalf("%s limits = user %d, devices %d; want 2 and 2", rec.Email, rec.UserLimit, rec.LimitHwid)
		}
	}
	ids, err := f.svc.GetInboundIdsForEmail(nil, "svc_2")
	if err != nil || !slices.Equal(ids, []int{f.de.Id, f.nl.Id, f.vl.Id, f.ov.Id}) {
		t.Fatalf("second account's inbounds = %v (%v)", ids, err)
	}
}

// Selling the same plan again changes nothing, and a smaller plan takes the last accounts away.
func TestAccountsFollowTheCountBothWays(t *testing.T) {
	f := newAccountsFixture(t, 0)
	if _, _, err := f.svc.SetAccounts(mainAdmin, f.inboundSvc, "svc", ClientAccountsRequest{Count: 3}); err != nil {
		t.Fatalf("to three: %v", err)
	}
	again, _, err := f.svc.SetAccounts(mainAdmin, f.inboundSvc, "svc", ClientAccountsRequest{Count: 3, Accounts: []string{"svc_2", "svc_3"}})
	if err != nil {
		t.Fatalf("three again: %v", err)
	}
	if n := recordCount(t); n != 3 || slices.ContainsFunc(again.Accounts, func(a ClientAccount) bool { return a.Created }) {
		t.Fatalf("the same count made accounts: %d records, %+v", n, again)
	}
	baseDE, _ := f.peer(t, f.de, "svc")
	down, _, err := f.svc.SetAccounts(mainAdmin, f.inboundSvc, "svc", ClientAccountsRequest{Count: 1, Accounts: []string{"svc_2", "svc_3"}})
	if err != nil {
		t.Fatalf("to one: %v", err)
	}
	if !slices.Equal(down.Removed, []string{"svc_2", "svc_3"}) || len(down.Accounts) != 1 || down.Accounts[0].Email != "svc" {
		t.Fatalf("result = %+v", down)
	}
	for _, email := range []string{"svc_2", "svc_3"} {
		if _, err := f.svc.GetRecordByEmail(nil, email); err == nil {
			t.Fatalf("%s is still stored", email)
		}
		if _, ok := f.peer(t, f.de, email); ok {
			t.Fatalf("%s is still a WireGuard peer", email)
		}
	}
	if base, _ := f.peer(t, f.de, "svc"); base.PublicKey != baseDE.PublicKey || !slices.Equal(base.AllowedIPs, baseDE.AllowedIPs) {
		t.Fatalf("the first account changed on the way down: %+v, was %+v", base, baseDE)
	}
}

// L2: a downgrade whose removal fails keeps the plan's limits as they were and says which
// accounts were already removed; it changed the limits first and named none of them.
func TestADowngradeThatCannotRemoveAnAccountLeavesTheLimitsAsTheyWere(t *testing.T) {
	f := newAccountsFixture(t, 0)
	if _, _, err := f.svc.SetAccounts(mainAdmin, f.inboundSvc, "svc", ClientAccountsRequest{Count: 3}); err != nil {
		t.Fatalf("to three: %v", err)
	}
	stuck := "CREATE TRIGGER keep_svc_3 BEFORE DELETE ON clients WHEN OLD.email = 'svc_3' BEGIN SELECT RAISE(ABORT, 'held'); END"
	if err := database.GetDB().Exec(stuck).Error; err != nil {
		t.Fatal(err)
	}
	_, _, err := f.svc.SetAccounts(mainAdmin, f.inboundSvc, "svc", ClientAccountsRequest{Count: 1, Accounts: []string{"svc_2", "svc_3"}, UserLimit: intPtr(5)})
	if err == nil || !strings.Contains(err.Error(), "removing svc_3") || !strings.Contains(err.Error(), "svc_2") {
		t.Fatalf("the failed downgrade said %v, want svc_3 named and svc_2 reported as removed", err)
	}
	if limit := f.record(t, "svc").UserLimit; limit != 1 {
		t.Fatalf("the user limit became %d on a downgrade that failed", limit)
	}
}

// Someone else's user already holds the name the second account would get.
func TestTheSecondAccountTakesAFreeName(t *testing.T) {
	f := newAccountsFixture(t, 0)
	if _, err := f.svc.Create(f.inboundSvc, &ClientCreatePayload{
		Client: model.Client{Email: "svc_2", Enable: true, TotalGB: 1}, InboundIds: []int{f.vl.Id},
	}); err != nil {
		t.Fatal(err)
	}
	other := f.record(t, "svc_2")
	res, _, err := f.svc.SetAccounts(mainAdmin, f.inboundSvc, "svc", ClientAccountsRequest{Count: 2})
	if err != nil {
		t.Fatalf("SetAccounts: %v", err)
	}
	name := res.Accounts[1].Email
	if name == "svc_2" || !strings.HasPrefix(name, "svc_2") {
		t.Fatalf("second account named %q", name)
	}
	if again := f.record(t, "svc_2"); again.UUID != other.UUID || again.TotalGB != 1 || again.SubID != other.SubID {
		t.Fatalf("the other user was changed: %+v, was %+v", again, other)
	}
}

// A refused request changes nothing at all: no account made, no limit moved.
func TestAnAccountsRequestIsRefusedWhole(t *testing.T) {
	cases := []struct {
		name string
		req  ClientAccountsRequest
	}{
		{"no accounts", ClientAccountsRequest{Count: 0, UserLimit: intPtr(5)}},
		{"more than twenty", ClientAccountsRequest{Count: 21, UserLimit: intPtr(5)}},
		{"a listed account that does not exist", ClientAccountsRequest{Count: 3, Accounts: []string{"nobody"}, UserLimit: intPtr(5)}},
		{"the first account listed as another", ClientAccountsRequest{Count: 2, Accounts: []string{"svc"}, UserLimit: intPtr(5)}},
		{"an account listed twice", ClientAccountsRequest{Count: 3, Accounts: []string{"spare", "spare"}, UserLimit: intPtr(5)}},
		{"a negative limit", ClientAccountsRequest{Count: 2, UserLimit: intPtr(-1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAccountsFixture(t, 0)
			if _, err := f.svc.Create(f.inboundSvc, &ClientCreatePayload{
				Client: model.Client{Email: "spare", Enable: true}, InboundIds: []int{f.vl.Id},
			}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.svc.SetAccounts(mainAdmin, f.inboundSvc, "svc", tc.req); err == nil {
				t.Fatal("accepted")
			}
			if n := recordCount(t); n != 2 {
				t.Fatalf("%d records after a refused request, want 2", n)
			}
			if rec := f.record(t, "svc"); rec.UserLimit != 1 {
				t.Fatalf("user limit moved to %d", rec.UserLimit)
			}
		})
	}
}

// A reseller pays for every account it holds, and reaches only its own users.
func TestAResellerUpgradesOnlyWithinItsOwnUsers(t *testing.T) {
	t.Run("no room for a second account", func(t *testing.T) {
		setupBulkDB(t)
		r := model.User{Username: "seller", Tier: access.TierReseller, MayEditUsers: true, MaxUsers: 1, ResetCycle: CycleNone}
		if err := database.GetDB().Create(&r).Error; err != nil {
			t.Fatal(err)
		}
		f := accountsFixtureOn(t, r.Id)
		ca := ClientAccess{Actor: &access.Actor{UserId: r.Id, Tier: access.TierReseller, ReadScope: access.ScopeOwn, WriteScope: access.ScopeOwn}}
		_, _, err := f.svc.SetAccounts(ca, f.inboundSvc, "svc", ClientAccountsRequest{Count: 2, UserLimit: intPtr(2)})
		if err == nil || !strings.Contains(err.Error(), "at most 1 users") {
			t.Fatalf("err = %v, want the reseller's user cap", err)
		}
		if n := recordCount(t); n != 1 {
			t.Fatalf("%d records", n)
		}
		if rec := f.record(t, "svc"); rec.UserLimit != 1 {
			t.Fatalf("user limit moved to %d", rec.UserLimit)
		}
	})
	t.Run("someone else's user listed as an account", func(t *testing.T) {
		setupBulkDB(t)
		r := model.User{Username: "seller", Tier: access.TierReseller, MayEditUsers: true, ResetCycle: CycleNone}
		if err := database.GetDB().Create(&r).Error; err != nil {
			t.Fatal(err)
		}
		f := accountsFixtureOn(t, r.Id)
		if _, err := f.svc.Create(f.inboundSvc, &ClientCreatePayload{
			Client: model.Client{Email: "house", Enable: true}, InboundIds: []int{f.vl.Id},
		}); err != nil {
			t.Fatal(err)
		}
		ca := ClientAccess{Actor: &access.Actor{UserId: r.Id, Tier: access.TierReseller, ReadScope: access.ScopeOwn, WriteScope: access.ScopeOwn}}
		if _, _, err := f.svc.SetAccounts(ca, f.inboundSvc, "svc", ClientAccountsRequest{Count: 1, Accounts: []string{"house"}}); err == nil {
			t.Fatal("a reseller removed a user it does not own")
		}
		if _, err := f.svc.GetRecordByEmail(nil, "house"); err != nil {
			t.Fatalf("the panel's own user is gone: %v", err)
		}
	})
}

// accountsFixtureOn is the same service, without OpenVPN, on a database the test already opened.
func accountsFixtureOn(t *testing.T, owner int) accountsFixture {
	t.Helper()
	f := accountsFixture{svc: &ClientService{}, inboundSvc: &InboundService{}}
	f.de = mkInbound(t, 52340, model.WireGuard, `{"secretKey":"`+wgTestSecretKey()+`","subnetIp":"10.68.0.0","subnetCidr":24,"clients":[]}`)
	f.nl = mkInbound(t, 52341, model.WireGuard, `{"secretKey":"`+wgTestSecretKey()+`","subnetIp":"10.69.0.0","subnetCidr":24,"clients":[]}`)
	f.vl = mkInbound(t, 52342, model.VLESS, `{"clients":[],"decryption":"none"}`)
	if _, err := f.svc.CreateOwned(f.inboundSvc, &ClientCreatePayload{
		Client:     model.Client{Email: "svc", Enable: true, UserLimit: 1, TotalGB: 10 << 30},
		InboundIds: []int{f.de.Id, f.nl.Id, f.vl.Id},
	}, owner); err != nil {
		t.Fatalf("create the sold service: %v", err)
	}
	return f
}
