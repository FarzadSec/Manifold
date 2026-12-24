package service

import (
	"net/netip"
	"reflect"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/speedlimit"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func TestDesiredAccountsCarryEveryTunnelTheHostRunsForTheUser(t *testing.T) {
	setupConflictDB(t)
	seedInboundConflict(t, "wg-speed", "", 48011, model.WireGuard, "", wgTestSettings("",
		wgTestClient("alice", wgTestAliceKey, "10.0.0.2/32", true),
		wgTestClient("bob", wgTestBobKey, "10.0.0.3/32", true)))
	served := loadInboundByTag(t, "wg-speed")
	seedClientTraffic(t, served.Id, "alice", true)
	seedClientTraffic(t, served.Id, "bob", true)
	records := []model.ClientRecord{
		{Email: "alice", SpeedLimit: 20, Enable: true},
		{Email: "bob", Enable: true},
		{Email: "carol", SpeedLimit: 5, Enable: true},
		{Email: "dave", SpeedLimit: 5, Enable: false},
	}
	for i := range records {
		if err := database.GetDB().Create(&records[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Enable's default turns a created false into true.
	if err := database.GetDB().Model(&model.ClientRecord{}).Where("email = ?", "dave").Update("enable", false).Error; err != nil {
		t.Fatal(err)
	}
	prev := speedSessions
	t.Cleanup(func() { speedSessions = prev })
	speedSessions.openvpn = func() map[string][]netip.Prefix {
		return map[string][]netip.Prefix{"Alice": {netip.MustParsePrefix("10.8.0.6/32")}, "bob": {netip.MustParsePrefix("10.8.0.7/32")}}
	}
	speedSessions.l2tp = func() map[string][]string { return map[string][]string{"carol": {"ppp2"}} }

	got, err := (&SpeedService{}).DesiredAccounts()
	if err != nil {
		t.Fatal(err)
	}
	want := []speedlimit.Account{
		{ID: records[0].Id, Mbps: 20, Addrs: []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32"), netip.MustParsePrefix("10.8.0.6/32")}},
		{ID: records[2].Id, Mbps: 5, Ifaces: []string{"ppp2"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("accounts = %+v\nwant %+v", got, want)
	}
}

// The limit reaches a V2Ray user through routes in the core's config, and nothing rebuilt that
// config when a limit was set: the user ran unlimited until something else did.
func TestSyncRoutesUsersWhoseLimitTheCoreDoesNotKnow(t *testing.T) {
	setupConflictDB(t)
	previousRoutes, previousKnown := applySpeedRoutes, coreLimitedUsers
	t.Cleanup(func() { applySpeedRoutes, coreLimitedUsers = previousRoutes, previousKnown })
	coreLimitedUsers = nil
	applied := 0
	applySpeedRoutes = func() { applied++ }

	db := database.GetDB()
	seedInboundConflict(t, "vless-speed", "", 48012, model.VLESS, "", `{"clients":[]}`)
	seedInboundConflict(t, "vless-second", "", 48013, model.VLESS, "", `{"clients":[]}`)
	seedInboundConflict(t, "wg-speed", "", 48014, model.WireGuard, "", `{"clients":[]}`)
	first, second, wg := loadInboundByTag(t, "vless-speed"), loadInboundByTag(t, "vless-second"), loadInboundByTag(t, "wg-speed")
	alice, wgUser := model.ClientRecord{Email: "alice", Enable: true}, model.ClientRecord{Email: "wg-user", Enable: true, SpeedLimit: 20}
	for _, c := range []*model.ClientRecord{&alice, &wgUser} {
		if err := db.Create(c).Error; err != nil {
			t.Fatal(err)
		}
	}
	seedClientTraffic(t, first.Id, "alice", true)
	attach := func(clientID, inboundID int) {
		t.Helper()
		if err := db.Create(&model.ClientInbound{ClientId: clientID, InboundId: inboundID}).Error; err != nil {
			t.Fatal(err)
		}
	}
	attach(alice.Id, first.Id)
	attach(wgUser.Id, wg.Id)
	set := func(table any, column string, value any) func() {
		return func() {
			t.Helper()
			if err := db.Model(table).Where("email LIKE ?", "alice%").Update(column, value).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, step := range []struct {
		name   string
		change func()
		routes bool
	}{
		{"nobody on the core is limited", func() {}, false},
		{"a limit is set", set(&model.ClientRecord{}, "speed_limit", 10), true},
		{"nothing changed", func() {}, false},
		{"another rate, which the kernel alone enforces", set(&model.ClientRecord{}, "speed_limit", 30), false},
		{"a second inbound, whose rules name it", func() { attach(alice.Id, second.Id) }, true},
		{"the quota is spent", set(&xray.ClientTraffic{}, "enable", false), false},
		{"the plan is renewed", set(&xray.ClientTraffic{}, "enable", true), true},
		{"another name, which the rules go by", func() {
			set(&xray.ClientTraffic{}, "email", "alice2")()
			set(&model.ClientRecord{}, "email", "alice2")()
		}, true},
		{"the limit is taken off", set(&model.ClientRecord{}, "speed_limit", 0), false},
	} {
		step.change()
		before := applied
		(&SpeedService{}).routeLimitedUsers()
		if got := applied - before; got != map[bool]int{true: 1}[step.routes] {
			t.Errorf("%s: the core's routes were rebuilt %d times", step.name, got)
		}
	}
}
