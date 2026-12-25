package web

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

const gib = int64(1) << 30

func (f *accessFixture) reseller(t *testing.T, name string, u model.User) (model.User, string) {
	t.Helper()
	u.Username, u.Tier, u.MayEditUsers = name, access.TierReseller, true
	acc := f.account(t, u)
	return acc, f.token(t, name, panel.TokenAccess{UserId: acc.Id})
}

func (f *accessFixture) post(t *testing.T, token, path, body string) apiReply {
	t.Helper()
	_, reply := f.call(t, token, http.MethodPost, path, body)
	return reply
}

func (f *accessFixture) must(t *testing.T, token, path, body string) apiReply {
	t.Helper()
	reply := f.post(t, token, path, body)
	if !reply.Success {
		t.Fatalf("%s %s: %s", path, body, reply.Msg)
	}
	return reply
}

func storedUser(t *testing.T, email string) model.ClientRecord {
	t.Helper()
	var rec model.ClientRecord
	if err := database.GetDB().Where("email = ?", email).First(&rec).Error; err != nil {
		t.Fatalf("load %q: %v", email, err)
	}
	return rec
}

func planFor(t *testing.T, p model.Plan) model.Plan {
	t.Helper()
	p.AllInbounds = true
	if err := (&service.PlanService{}).Save(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

// A database of an older version may hold two names that differ in letter case only. Each
// account keeps its own user through every route, and nobody makes another such pair.
func TestNamesThatDifferInLetterCaseAreTwoUsers(t *testing.T) {
	f := newAccessFixture(t)
	db := database.GetDB()
	seller, sellerTok := f.reseller(t, "seller", model.User{})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	second := model.Inbound{
		UserId: f.owner.Id, Tag: "in-second", Remark: "second", Enable: true, Port: 41002, Protocol: model.VLESS,
		Settings: `{"clients":[],"decryption":"none"}`, StreamSettings: `{"network":"tcp","security":"none"}`,
	}
	if err := db.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	f.must(t, adminTok, "/clients/add", `{"client":{"email":"house","comment":"panel"},"inboundIds":[`+itoa(f.inbound.Id)+`]}`)
	f.must(t, sellerTok, "/clients/add", `{"client":{"email":"bought"},"inboundIds":[`+itoa(second.Id)+`]}`)

	for _, body := range []string{`{"email":"HOUSE"}`, `{"Email":"House"}`} {
		for _, query := range []string{"", "?inboundIds=999999"} {
			if f.post(t, sellerTok, "/clients/update/bought"+query, body).Success {
				t.Fatalf("a reseller renamed its user to another's name in other letters: %s%s", query, body)
			}
		}
	}
	if f.addClient(t, sellerTok, "HOUSE").Success {
		t.Fatal("a reseller created a user under another's name in other letters")
	}

	// The pair as an older version could leave it.
	for _, table := range []any{&model.ClientRecord{}, &xray.ClientTraffic{}} {
		if err := db.Model(table).Where("email = ?", "bought").Update("email", "House").Error; err != nil {
			t.Fatal(err)
		}
	}
	var ib model.Inbound
	if err := db.First(&ib, second.Id).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&ib).Update("settings", strings.ReplaceAll(ib.Settings, `"bought"`, `"House"`)).Error; err != nil {
		t.Fatal(err)
	}
	house, own := storedUser(t, "house"), storedUser(t, "House")
	if house.OwnerId != 0 || own.OwnerId != seller.Id {
		t.Fatalf("owners %d and %d, want the panel and %d", house.OwnerId, own.OwnerId, seller.Id)
	}

	for _, path := range []string{"/clients/get/", "/clients/get?email=", "/clients/traffic/", "/clients/usage/", "/clients/links/", "/clients/limits/"} {
		if _, reply := f.call(t, sellerTok, http.MethodGet, path+"house", ""); reply.Success {
			t.Errorf("GET %shouse answered another account's user: %s", path, reply.Obj)
		}
	}
	for _, path := range []string{"get/subId/", "subLinks/", "subEntries/"} {
		if _, reply := f.call(t, sellerTok, http.MethodGet, "/clients/"+path+house.SubID, ""); reply.Success {
			t.Errorf("GET %s answered another account's subscription", path)
		}
	}
	for path, body := range map[string]string{
		"/clients/ips/house": "", "/clients/hwids/house": "", "/clients/happLink/" + itoa(house.Id): "",
		"/clients/update/house": `{"comment":"taken"}`, "/clients/update?email=house": `{"comment":"taken"}`,
		"/clients/house/attach": `{"inboundIds":[` + itoa(second.Id) + `]}`, "/clients/house/detach": `{"inboundIds":[` + itoa(f.inbound.Id) + `]}`,
		"/clients/house/externalLinks": `{"externalLinks":[]}`, "/clients/resetTraffic/house": "", "/clients/clearIps/house": "",
		"/clients/bulkAdjust": `{"emails":["House","house"],"addDays":1,"limitHwid":3}`, "/clients/bulkDisable": `{"emails":["house"]}`,
		"/clients/bulkResetTraffic": `{"emails":[" house "]}`, "/clients/bulkDetach": `{"emails":["house"],"inboundIds":[` + itoa(f.inbound.Id) + `]}`,
		"/clients/bulkAttach": `{"emails":["house"],"inboundIds":[` + itoa(second.Id) + `]}`, "/clients/bulkDel": `{"emails":["house"]}`,
		"/clients/exportCsv": `{"emails":["house"]}`, "/clients/configPack": `{"emails":["house"]}`,
		"/clients/del/house": "", "/clients/del?email=house": "",
	} {
		if reply := f.post(t, sellerTok, path, body); reply.Success {
			t.Errorf("POST %s %s reached another account's user", path, body)
		}
	}
	if got := storedUser(t, "house"); got.Comment != "panel" || !got.Enable || got.OwnerId != 0 || got.LimitHwid != 0 {
		t.Fatalf("the panel's user was changed: %+v", got)
	}
	_, reply := f.call(t, sellerTok, http.MethodGet, "/clients/list", "")
	var rows []struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(reply.Obj, &rows); err != nil || len(rows) != 1 || rows[0].Email != "House" {
		t.Fatalf("the reseller lists %s, want its own user alone", reply.Obj)
	}

	// Both go on working, each for its owner.
	f.must(t, sellerTok, "/clients/update/House", `{"comment":"mine"}`)
	f.must(t, sellerTok, "/clients/bulkDisable", `{"emails":["House"]}`)
	f.must(t, adminTok, "/clients/update/house", `{"comment":"ours"}`)
	if a, b := storedUser(t, "house"), storedUser(t, "House"); a.Comment != "ours" || !a.Enable || b.Comment != "mine" || b.Enable {
		t.Fatalf("house %q %v, House %q %v: a change reached the other one", a.Comment, a.Enable, b.Comment, b.Enable)
	}
	other, _ := f.reseller(t, "other", model.User{})
	f.must(t, adminTok, "/clients/changeOwner", `{"emails":["House"],"ownerId":`+itoa(other.Id)+`}`)
	if ownerOf(t, "house") != 0 || ownerOf(t, "House") != other.Id {
		t.Fatalf("handing House over left owners %d and %d", ownerOf(t, "house"), ownerOf(t, "House"))
	}
	f.must(t, adminTok, "/clients/del/House", "")
	if storedUser(t, "house").Id != house.Id {
		t.Fatal("deleting House touched house")
	}
}

// Limits hold on what a request sets, whatever letters it spells the key in.
func TestAPlansOnlyResellerCannotRespellALimit(t *testing.T) {
	f := newAccessFixture(t)
	plan := planFor(t, model.Plan{Name: "30d", TotalBytes: 5 * gib, Days: 30, LimitIp: 2, TrafficReset: "days", TrafficResetEvery: 30})
	seller, tok := f.reseller(t, "seller", model.User{PlansOnly: true, AllowedPlanIds: []int{plan.Id}})
	// Fields the plan has no word on are not the reseller's either, on creation as later.
	f.must(t, tok, "/clients/add", `{"planId":`+itoa(plan.Id)+`,"client":{"email":"cust","comment":"new","resetDay":1,"resetMax":9,"created_at":1000,"limitHwid":7},"inboundIds":[]}`)
	sold := storedUser(t, "cust")
	if sold.ResetDay != 0 || sold.ResetMax != 0 || sold.CreatedAt == 1000 || sold.LimitHwid != 0 || sold.Comment != "new" {
		t.Errorf("created %+v, want the plan's limits alone", sold)
	}
	for _, body := range []string{
		`{"totalGB":0}`, `{"TotalGB":0}`, `{"EXPIRYTIME":0}`, `{"expirytime":0,"comment":"x"}`, `{"LimitIp":0}`, `{"limithwid":5}`,
		`{"resetDay":1}`, `{"ResetWeekday":1}`, `{"reset":30}`, `{"resetMax":3}`, `{"trafficResetEvery":1}`, `{"TrafficResetEvery":1}`,
		`{"trafficResetMonth":3}`, `{"trafficResetCalendar":"persian"}`, `{"trafficReset":"hourly"}`, `{"totalGB":5368709120,"totalgb":0}`,
		`{"reverse":{"tag":"r"}}`, `{"speedLimit":1}`, `{"userLimit":4}`,
	} {
		if f.post(t, tok, "/clients/update/cust", body).Success {
			t.Errorf("a plans-only reseller changed its user with %s", body)
		}
	}
	got := storedUser(t, "cust")
	if got.TotalGB != 5*gib || got.ExpiryTime != sold.ExpiryTime || got.TrafficResetEvery != 30 || got.LimitIP != 2 || got.Comment != "new" {
		t.Fatalf("limits moved to %+v", got)
	}
	// The panel's form sends every field back, defaults spelled out.
	full := `{"email":"cust","comment":"vip","password":"p","group":"g","totalGB":5368709120,"expiryTime":` + strconv.FormatInt(sold.ExpiryTime, 10) +
		`,"limitIp":2,"userLimit":0,"speedLimit":0,"limitHwid":0,"reset":0,"resetDay":0,"resetWeekday":0,"resetMax":0,"trafficReset":"days",` +
		`"trafficResetDay":1,"trafficResetMonth":0,"trafficResetEvery":30,"trafficResetCalendar":"gregorian","reverse":null,"enable":true,"uuid":"ignored"}`
	f.must(t, tok, "/clients/update/cust", full)
	if got := storedUser(t, "cust"); got.Comment != "vip" || got.Group != "g" || got.Password != "p" || got.OwnerId != seller.Id {
		t.Fatalf("an edit of the fields the reseller owns stored %+v", got)
	}
}

func enforce(t *testing.T) {
	t.Helper()
	if err := (&service.ResellerService{}).Enforce(&service.InboundService{}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// Out of allowance, a reseller has no way to switch a user on: not by hand under any spelling,
// nor by a renewal or a reset, which bring back a user its own quota had stopped.
func TestAResellerOutOfAllowanceCannotSwitchUsersOn(t *testing.T) {
	f := newAccessFixture(t)
	db := database.GetDB()
	seller, tok := f.reseller(t, "seller", model.User{VolumeBytes: 100})
	expiry := strconv.FormatInt(time.Now().Add(240*time.Hour).UnixMilli(), 10)
	for _, email := range []string{"active", "spent"} {
		f.must(t, tok, "/clients/add", `{"client":{"email":"`+email+`","totalGB":1000,"expiryTime":`+expiry+`},"inboundIds":[`+itoa(f.inbound.Id)+`]}`)
	}
	// Its own quota stops one user, and what both drew uses the allowance up.
	if _, _, err := (&service.InboundService{}).AddTraffic(nil, []*xray.ClientTraffic{{Email: "spent", Up: 1000}, {Email: "active", Up: 10}}); err != nil {
		t.Fatal(err)
	}
	on := func(email string) bool { return storedUser(t, email).Enable }
	if on("spent") || !on("active") {
		t.Fatal("the quota did not stop the one user that spent it")
	}
	enforce(t)
	if on("active") {
		t.Fatal("the used-up allowance left its user on")
	}
	for path, body := range map[string]string{
		"/clients/update/active": `{"Enable":true}`, "/clients/update?email=active": `{"enable":true}`, "/clients/bulkEnable": `{"emails":["active"]}`,
		"/clients/update/spent": `{"totalGB":5000}`, "/clients/bulkAdjust": `{"emails":["spent"],"addBytes":5000}`,
		"/clients/resetTraffic/spent": "", "/clients/bulkResetTraffic": `{"emails":["spent"]}`,
	} {
		if reply := f.post(t, tok, path, body); reply.Success || on("active") || on("spent") {
			t.Fatalf("POST %s %s: success %v, active on %v, spent on %v", path, body, reply.Success, on("active"), on("spent"))
		}
	}
	f.must(t, tok, "/clients/update/active", `{"comment":"still mine to note"}`)

	// Whatever else switches one on, such as its own renewal, holds until the next check only.
	if _, _, err := (&service.ClientService{}).BulkSetEnable(&service.InboundService{}, []string{"active"}, true); err != nil {
		t.Fatal(err)
	}
	enforce(t)
	if on("active") {
		t.Fatal("a user of a used-up allowance stayed on after the next check")
	}
	if err := db.Model(&model.User{}).Where("id = ?", seller.Id).Update("volume_bytes", 5000).Error; err != nil {
		t.Fatal(err)
	}
	enforce(t)
	if !on("active") || on("spent") {
		t.Fatalf("after the renewal active on %v, spent on %v; want what the check switched off back on", on("active"), on("spent"))
	}
}

// A reset refills a plan's quota for nothing, so a plans-only reseller has none; one with a
// volume keeps it, since what its users draw is charged to the volume whatever their counters say.
func TestOnlyAResellerThatPaysForTrafficResetsIt(t *testing.T) {
	f := newAccessFixture(t)
	plan := planFor(t, model.Plan{Name: "30d", TotalBytes: 5 * gib, Days: 30})
	_, shop := f.reseller(t, "shop", model.User{PlansOnly: true, AllowedPlanIds: []int{plan.Id}, VolumeBytes: 1 << 40})
	meteredAcc, metered := f.reseller(t, "metered", model.User{VolumeBytes: 1 << 40})
	f.must(t, shop, "/clients/add", `{"planId":`+itoa(plan.Id)+`,"client":{"email":"sold"},"inboundIds":[]}`)
	f.must(t, metered, "/clients/add", `{"client":{"email":"paid","totalGB":5000},"inboundIds":[`+itoa(f.inbound.Id)+`]}`)
	used := func(email string) int64 {
		var row xray.ClientTraffic
		if err := database.GetDB().Where("email = ?", email).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row.Up + row.Down
	}
	draw := func() {
		t.Helper()
		if _, _, err := (&service.InboundService{}).AddTraffic(nil, []*xray.ClientTraffic{{Email: "sold", Up: 1000}, {Email: "paid", Up: 1000}}); err != nil {
			t.Fatal(err)
		}
	}
	draw()
	for path, body := range map[string]string{"/clients/resetTraffic/sold": "", "/clients/bulkResetTraffic": `{"emails":["sold"]}`} {
		if f.post(t, shop, path, body).Success || used("sold") != 1000 {
			t.Fatalf("a plans-only reseller refilled a sold quota with %s", path)
		}
	}
	f.must(t, metered, "/clients/resetTraffic/paid", "")
	if used("paid") != 0 {
		t.Fatalf("used %d after the reset, want 0", used("paid"))
	}
	draw()
	var acc model.User
	if err := database.GetDB().First(&acc, meteredAcc.Id).Error; err != nil || acc.CycleUsed != 2000 {
		t.Fatalf("the reseller is charged %d (%v), want the 2000 its user drew", acc.CycleUsed, err)
	}
}

// Naming somebody else's user in a bulk create is no way to own it, while every user the
// request did make is the caller's, also one that only some of its inbounds took.
func TestBulkCreateOwnsOnlyWhatItMade(t *testing.T) {
	f := newAccessFixture(t)
	role := model.Role{
		Name: "desk", Tier: access.TierOperator, Permissions: []string{access.UsersRead, access.UsersWrite},
		UsersReadScope: access.ScopeOwn, UsersWriteScope: access.ScopeOwn,
	}
	if err := database.GetDB().Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	desk := f.account(t, model.User{Username: "desk", Tier: access.TierOperator, RoleId: role.Id})
	tok := f.token(t, "desk", panel.TokenAccess{UserId: desk.Id})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	f.must(t, adminTok, "/clients/add", `{"client":{"email":"house","subId":"house-sub"},"inboundIds":[`+itoa(f.inbound.Id)+`]}`)
	item := func(email, ids string) string {
		return `{"client":{"email":"` + email + `"},"inboundIds":[` + ids + `]}`
	}

	for _, name := range []string{"house", "HOUSE"} {
		if f.post(t, tok, "/clients/bulkCreate", `[`+item(name, itoa(f.inbound.Id))+`]`).Success {
			t.Errorf("a bulk create took the name %s of another account's user", name)
		}
	}
	if f.post(t, tok, "/clients/add", `{"client":{"email":"house","subId":"house-sub"},"inboundIds":[`+itoa(f.inbound.Id)+`]}`).Success || ownerOf(t, "house") != 0 {
		t.Error("creating a user again took it over")
	}
	// An admin that names an owner hands over what it makes, not the users skipped beside it.
	f.must(t, adminTok, "/clients/bulkCreate", `[{"ownerId":`+itoa(desk.Id)+`,"client":{"email":"fresh"},"inboundIds":[`+itoa(f.inbound.Id)+`]},`+item("house", itoa(f.inbound.Id))+`]`)
	if ownerOf(t, "house") != 0 || ownerOf(t, "fresh") != desk.Id {
		t.Errorf("owners after the admin's bulk create: house %d, fresh %d", ownerOf(t, "house"), ownerOf(t, "fresh"))
	}

	// An inbound whose stored settings do not parse takes nobody; the other one does.
	picky := model.Inbound{
		UserId: f.owner.Id, Tag: "in-picky", Remark: "picky", Enable: true, Port: 41009, Protocol: model.VLESS,
		Settings: `{broken`, StreamSettings: `{"network":"tcp","security":"none"}`,
	}
	if err := database.GetDB().Create(&picky).Error; err != nil {
		t.Fatal(err)
	}
	f.post(t, tok, "/clients/bulkCreate", `[`+item("half", itoa(f.inbound.Id)+","+itoa(picky.Id))+`]`)
	f.post(t, tok, "/clients/add", item("half-too", itoa(f.inbound.Id)+","+itoa(picky.Id)))
	for _, email := range []string{"half", "half-too"} {
		if got := ownerOf(t, email); got != desk.Id {
			t.Errorf("%s, made on one of its two inbounds, belongs to %d, want its creator %d", email, got, desk.Id)
		}
	}
}

// The role's ceiling holds on a bulk change for every spelling of a name and for a plan that
// starts on first use, and one user past it stops the whole change.
func TestRoleCeilingsHoldOnEveryBulkAdjust(t *testing.T) {
	f := newAccessFixture(t)
	role := model.Role{Name: "small", Tier: access.TierReseller, Permissions: []string{access.UsersRead, access.UsersWrite}, MaxUserBytes: 10 * gib, MaxPlanDays: 30, MaxDevicesPerUser: 3}
	if err := database.GetDB().Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	_, tok := f.reseller(t, "s", model.User{RoleId: role.Id})
	const day = int64(86400000)
	add := func(email string, total, expiry int64) {
		f.must(t, tok, "/clients/add", `{"client":{"email":"`+email+`","limitHwid":1,"totalGB":`+strconv.FormatInt(total, 10)+`,"expiryTime":`+strconv.FormatInt(expiry, 10)+`},"inboundIds":[`+itoa(f.inbound.Id)+`]}`)
	}
	add("small", gib, -10*day)
	add("large", 9*gib, -10*day)
	for _, body := range []string{
		`{"emails":["small"],"addDays":3650}`, `{"emails":[" small "],"addDays":3650}`, `{"emails":["small "],"addBytes":1099511627776}`,
		`{"Emails":["small"],"AddBytes":1099511627776}`, `{"emails":["small","large"],"addBytes":` + strconv.FormatInt(2*gib, 10) + `}`,
		`{"emails":["small\t"],"limitHwid":9}`, `{"emails":["small"],"limitHwid":0}`,
	} {
		if f.post(t, tok, "/clients/bulkAdjust", body).Success {
			t.Errorf("a bulk change past the role's ceiling was accepted: %s", body)
		}
	}
	if got := storedUser(t, "small"); got.TotalGB != gib || got.ExpiryTime != -10*day || got.LimitHwid != 1 {
		t.Fatalf("a refused change moved small to %+v", got)
	}
	f.must(t, tok, "/clients/bulkAdjust", `{"emails":["small "],"addDays":20,"addBytes":`+strconv.FormatInt(gib, 10)+`,"limitHwid":3}`)
	if got := storedUser(t, "small"); got.TotalGB != 2*gib || got.ExpiryTime != -30*day || got.LimitHwid != 3 {
		t.Fatalf("a change inside the role stored %+v", got)
	}

	// The same ceilings hold for an operator that imports users.
	desk := model.Role{Name: "desk", Tier: access.TierOperator, Permissions: []string{access.UsersRead, access.UsersWrite}, MaxUserBytes: 10 * gib}
	if err := database.GetDB().Create(&desk).Error; err != nil {
		t.Fatal(err)
	}
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator, RoleId: desk.Id})
	opTok := f.token(t, "op", panel.TokenAccess{UserId: op.Id})
	importing := func(client string) string {
		data, _ := json.Marshal(`[{"client":` + client + `,"inboundIds":[` + itoa(f.inbound.Id) + `]}]`)
		return `{"data":` + string(data) + `}`
	}
	if f.post(t, opTok, "/clients/import", importing(`{"email":"huge","TotalGB":0}`)).Success {
		t.Error("an import went past the role's quota ceiling")
	}
	f.must(t, opTok, "/clients/import", importing(`{"email":"fits","TotalGB":1073741824}`))
}

// A token lowered to the reseller tier keeps to its account's own users, none for a main admin
// that owns none.
func TestATokenLoweredToResellerReachesOwnUsersOnly(t *testing.T) {
	f := newAccessFixture(t)
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	bot := f.token(t, "bot", panel.TokenAccess{UserId: f.owner.Id, Tier: access.TierReseller})
	if reply := f.addClient(t, adminTok, "house"); !reply.Success {
		t.Fatal(reply.Msg)
	}
	listed := func() []string {
		_, reply := f.call(t, bot, http.MethodGet, "/clients/list", "")
		var rows []struct {
			Email string `json:"email"`
		}
		if err := json.Unmarshal(reply.Obj, &rows); err != nil {
			t.Fatalf("list: %v %s", err, reply.Msg)
		}
		out := []string{}
		for _, r := range rows {
			out = append(out, r.Email)
		}
		return out
	}
	if got := listed(); len(got) != 0 {
		t.Fatalf("the lowered token lists %v, want nobody", got)
	}
	if _, reply := f.call(t, bot, http.MethodGet, "/clients/get/house", ""); reply.Success {
		t.Error("the lowered token read a user its account does not own")
	}
	if f.post(t, bot, "/clients/del/house", "").Success {
		t.Error("the lowered token deleted a user its account does not own")
	}
	if reply := f.addClient(t, bot, "sold"); !reply.Success {
		t.Fatalf("create: %s", reply.Msg)
	}
	f.must(t, bot, "/clients/update/sold", `{"comment":"mine"}`)
	if got := listed(); !slices.Equal(got, []string{"sold"}) || ownerOf(t, "sold") != f.owner.Id {
		t.Fatalf("the lowered token lists %v, owner %d; want the user it made for its account %d", got, ownerOf(t, "sold"), f.owner.Id)
	}
}

// A forwarded port is a listener on the server's own address: no reseller opens one, an operator
// none below 1024, and what an admin gave a user survives the reseller's edits.
func TestForwardedPortsAreNotAResellersToOpen(t *testing.T) {
	f := newAccessFixture(t)
	db := database.GetDB()
	// Switched off, so the test opens no listener of its own.
	awg := func(tag, subnet string, port int) int {
		ib := model.Inbound{
			UserId: f.owner.Id, Tag: tag, Remark: tag, Port: port, Protocol: model.AmneziaWG,
			Settings: `{"server":{"subnetIp":"` + subnet + `","subnetCidr":24},"clients":[]}`,
		}
		if err := db.Create(&ib).Error; err != nil {
			t.Fatal(err)
		}
		return ib.Id
	}
	first, second := awg("in-awg", "10.66.66.0", 41051), awg("in-awg2", "10.77.77.0", 41052)
	plan := planFor(t, model.Plan{Name: "30d", TotalBytes: 5 * gib, Days: 30})
	_, planTok := f.reseller(t, "planner", model.User{PlansOnly: true, AllowedPlanIds: []int{plan.Id}})
	seller, tok := f.reseller(t, "seller", model.User{})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator, MayEditUsers: true})
	opTok := f.token(t, "op", panel.TokenAccess{UserId: op.Id})
	forwards := func(inbound int, email string) string {
		var ib model.Inbound
		if err := db.First(&ib, inbound).Error; err != nil {
			t.Fatal(err)
		}
		clients, err := (&service.InboundService{}).GetClients(&ib)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range clients {
			if c.Email == email {
				return c.ForwardedPortsSpec()
			}
		}
		t.Fatalf("%s is not on inbound %d", email, inbound)
		return ""
	}
	user := func(email, ports string) string {
		return `{"client":{"email":"` + email + `","forwardedPorts":"` + ports + `"},"inboundIds":[` + itoa(first) + `]}`
	}
	for name, reply := range map[string]apiReply{
		"plans-only": f.post(t, planTok, "/clients/add", `{"planId":`+itoa(plan.Id)+`,"client":{"email":"p1","ForwardedPorts":"80,443"},"inboundIds":[]}`),
		"create":     f.post(t, tok, "/clients/add", user("r1", "8080")),
		"bulk":       f.post(t, tok, "/clients/bulkCreate", `[`+user("r2", "8080")+`]`),
		"operator":   f.post(t, opTok, "/clients/add", user("o1", "2000,1000-1030")),
	} {
		if reply.Success {
			t.Errorf("%s: a forwarded port was opened", name)
		}
	}
	f.must(t, opTok, "/clients/add", user("o2", "2000"))
	f.must(t, tok, "/clients/add", `{"client":{"email":"cust"},"inboundIds":[`+itoa(first)+`]}`)
	f.must(t, adminTok, "/clients/update/cust", `{"forwardedPorts":"80,8080"}`)
	f.must(t, tok, "/clients/cust/attach", `{"inboundIds":[`+itoa(second)+`]}`)

	for _, ports := range []string{"80,8080,8081", "443", "1-65535"} {
		for _, key := range []string{"forwardedPorts", "ForwardedPorts"} {
			if f.post(t, tok, "/clients/update/cust", `{"`+key+`":"`+ports+`"}`).Success {
				t.Errorf("a reseller set forwarded ports %s", ports)
			}
		}
	}
	if f.post(t, opTok, "/clients/update/cust", `{"forwardedPorts":"80,443,8080"}`).Success {
		t.Error("an operator added a port below 1024")
	}
	for _, body := range []string{`{"comment":"vip"}`, `{"comment":"vip2","forwardedPorts":"80,8080"}`} {
		f.must(t, tok, "/clients/update/cust", body)
		if a, b, rec := forwards(first, "cust"), forwards(second, "cust"), storedUser(t, "cust"); a != "80,8080" || b != "" || rec.ForwardedPorts != "80,8080" || rec.OwnerId != seller.Id {
			t.Fatalf("after %s the forwards are %q and %q (record %q), want the admin's where the admin set them", body, a, b, rec.ForwardedPorts)
		}
	}
	f.must(t, tok, "/clients/update/cust", `{"forwardedPorts":""}`)
	if a, rec := forwards(first, "cust"), storedUser(t, "cust"); a != "" || rec.ForwardedPorts != "" {
		t.Fatalf("a withdrawal left %q (record %q)", a, rec.ForwardedPorts)
	}
}
