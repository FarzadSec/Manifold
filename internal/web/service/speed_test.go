package service

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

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
		{Email: "Carol", Enable: true},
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
		return map[string][]netip.Prefix{"Alice": {netip.MustParsePrefix("10.8.0.6/32")}, "bob": {netip.MustParsePrefix("10.8.0.7/32")}, "Carol": {netip.MustParsePrefix("10.8.0.8/32")}}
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

// The panel's own config in a real core: the marked route is there within one sync, and the
// process that serves everybody else is the same one.
func TestRealCoreTakesANewSpeedLimitWithoutARestart(t *testing.T) {
	bin := os.Getenv("XRAY_E2E_BINARY")
	if bin == "" {
		t.Skip("set XRAY_E2E_BINARY to an xray core, its geo files beside it")
	}
	setupConflictDB(t)
	binDir := t.TempDir()
	for _, file := range []string{filepath.Base(bin), "geoip.dat", "geosite.dat"} {
		if err := os.Symlink(filepath.Join(filepath.Dir(bin), file), filepath.Join(binDir, file)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XUI_BIN_FOLDER", binDir)
	port := freeLoopbackPort(t)
	settings := `{"clients":[{"email":"alice","password":"pw-alice","enable":true}],"fallbacks":[]}`
	seedInboundConflict(t, "trojan-speed", "127.0.0.1", port, model.Trojan, `{"network":"tcp","security":"none"}`, settings)
	ib := loadInboundByTag(t, "trojan-speed")
	clients, err := (&InboundService{}).GetClients(ib)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&ClientService{}).SyncInbound(nil, ib.Id, clients); err != nil {
		t.Fatal(err)
	}
	seedClientTraffic(t, ib.Id, "alice", true)

	previous := coreLimitedUsers
	coreLimitedUsers = nil
	t.Cleanup(func() { coreLimitedUsers = previous })
	t.Cleanup(SetXrayProcessForTest(nil))
	if err := (&XrayService{}).RestartXray(true); err != nil {
		t.Fatal(err)
	}
	process := currentXrayProcess()
	t.Cleanup(func() { _ = process.Stop() })
	for deadline := time.Now().Add(10 * time.Second); process.GetAPIPort() == 0 || process.GetUptime() < 1; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the core did not come up")
		}
	}

	if err := database.GetDB().Model(&model.ClientRecord{}).Where("email = ?", "alice").Update("speed_limit", 10).Error; err != nil {
		t.Fatal(err)
	}
	(&SpeedService{}).routeLimitedUsers()
	if currentXrayProcess() != process || !process.IsRunning() {
		t.Fatal("the core was restarted for one user's speed limit")
	}
	api := xray.XrayAPI{}
	if err := api.Init(process.GetAPIPort()); err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	record, err := (&ClientService{}).GetRecordByEmail(nil, "alice")
	if err != nil {
		t.Fatal(err)
	}
	// The core refuses a second outbound of a name, and only one it has.
	tag := speedCopyTag(record.Id, "direct")
	if err := api.AddOutbound([]byte(`{"tag":"` + tag + `","protocol":"freedom"}`)); err == nil {
		t.Fatalf("the running core has no outbound %s", tag)
	}
}
