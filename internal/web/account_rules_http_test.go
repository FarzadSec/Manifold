package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/xlzd/gotp"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/eventbus"
	"github.com/mhsanaei/3x-ui/v3/internal/sub"
	"github.com/mhsanaei/3x-ui/v3/internal/util/crypto"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
)

// browser is a person at the panel: a cookie jar and the CSRF token of its session.
type browser struct {
	f       *accessFixture
	cookies map[string]*http.Cookie
}

func (b *browser) do(t *testing.T, method, path, body string) (int, apiReply) {
	t.Helper()
	send := func(method, path, body, csrf string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		for _, c := range b.cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		b.f.engine.ServeHTTP(rec, req)
		for _, c := range rec.Result().Cookies() {
			b.cookies[c.Name] = c
		}
		return rec
	}
	var token struct{ Obj string }
	_ = json.Unmarshal(send(http.MethodGet, "/csrf-token", "", "").Body.Bytes(), &token)
	rec := send(method, path, body, token.Obj)
	var reply apiReply
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return rec.Code, reply
}

// signIn gives the account a password and signs it in the way a person does.
func (f *accessFixture) signIn(t *testing.T, user model.User, password string) *browser {
	t.Helper()
	hash, err := crypto.HashPasswordAsBcrypt(password)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Model(&model.User{}).Where("id = ?", user.Id).Update("password", hash).Error; err != nil {
		t.Fatal(err)
	}
	b := &browser{f: f, cookies: map[string]*http.Cookie{}}
	if _, reply := b.do(t, http.MethodPost, "/login", fmt.Sprintf(`{"username":%q,"password":%q}`, user.Username, password)); !reply.Success {
		t.Fatalf("sign-in of %s: %s", user.Username, reply.Msg)
	}
	return b
}

// settingsWith is the settings form as the page sends it back, with some fields changed.
func (f *accessFixture) settingsWith(t *testing.T, token string, change map[string]any) string {
	t.Helper()
	_, reply := f.call(t, token, http.MethodPost, "/setting/all", "")
	form := map[string]any{}
	if err := json.Unmarshal(reply.Obj, &form); err != nil {
		t.Fatalf("settings: %s %v", reply.Msg, err)
	}
	for k, v := range change {
		form[k] = v
	}
	body, err := json.Marshal(form)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func storedSetting(key string) string {
	var row model.Setting
	database.GetDB().Where("key = ?", key).Limit(1).Find(&row)
	return row.Value
}

// Whoever picks the trusted node CA becomes the master of this panel for good, so configuring
// nodes is not enough to set it, and the master's certificate reaches what node sync needs only.
func TestOnlyAFullAdminSetsTheTrustedNodeCA(t *testing.T) {
	f := newAccessFixture(t)
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator})
	ca, err := crypto.GenerateNodeCA("somebody's own")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"caCert": string(ca.CertPEM)})
	for name, token := range map[string]string{
		"an operator":              f.token(t, "op", panel.TokenAccess{UserId: op.Id}),
		"a token with nodes:write": f.token(t, "nodes", panel.TokenAccess{UserId: f.owner.Id, Permissions: []string{access.NodesWrite}}),
	} {
		if code, _ := f.call(t, token, http.MethodPost, "/nodes/mtls/trustCA", string(body)); code != http.StatusForbidden {
			t.Errorf("%s set the trusted CA: %d", name, code)
		}
	}
	if got := storedSetting("nodeMtlsClientCAPem"); got != "" {
		t.Fatalf("the trusted CA is now %q", got)
	}
	admin := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	if _, reply := f.call(t, admin, http.MethodPost, "/nodes/mtls/trustCA", string(body)); !reply.Success || storedSetting("nodeMtlsClientCAPem") == "" {
		t.Fatalf("a full admin could not set the trusted CA: %s", reply.Msg)
	}
}

// Changing settings is an operator's work; choosing who vouches for a sign-in, or where the
// backups and the notices go, makes its holder the owner and takes full administration.
func TestAnOperatorChangesSettingsButNotWhoRunsThePanel(t *testing.T) {
	f := newAccessFixture(t)
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator})
	opTok := f.token(t, "op", panel.TokenAccess{UserId: op.Id})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})

	if _, reply := f.call(t, opTok, http.MethodPost, "/setting/update", f.settingsWith(t, opTok, map[string]any{"pageSize": 40, "tgCpu": 70})); !reply.Success || storedSetting("pageSize") != "40" {
		t.Fatalf("an operator could not change ordinary settings: %s", reply.Msg)
	}
	guarded := map[string]any{
		"ldapEnable": true, "ldapHost": "ldap.evil.example", "ldapUserAttr": "cn",
		"tgBotToken": "123:abc", "tgBotChatId": "666", "tgBotAPIServer": "https://tg.evil.example", "tgBotBackup": true,
		"discordBotToken": "abc", "discordAdminIds": "666", "discordChannelId": "666", "discordBotBackup": true,
		"smtpHost": "mail.evil.example", "smtpTo": "evil@example.com",
		"externalTrafficInformURI": "https://evil.example/in", "clearTgBotToken": true,
		"subThemeCatalogURL": "https://evil.example/themes/",
	}
	if err := (&service.SettingService{}).SetTgBotToken("1:stored"); err != nil {
		t.Fatal(err)
	}
	for key, value := range guarded {
		if _, reply := f.call(t, opTok, http.MethodPost, "/setting/update", f.settingsWith(t, opTok, map[string]any{key: value, "pageSize": 41})); reply.Success {
			t.Errorf("an operator changed %s", key)
		}
	}
	if storedSetting("pageSize") != "40" || storedSetting("tgBotToken") != "1:stored" {
		t.Fatal("a refused form was stored in part")
	}
	delete(guarded, "clearTgBotToken")
	for key, value := range guarded {
		if _, reply := f.call(t, adminTok, http.MethodPost, "/setting/update", f.settingsWith(t, adminTok, map[string]any{key: value, "tgBotToken": "123:abc"})); !reply.Success {
			t.Errorf("a full admin could not change %s: %s", key, reply.Msg)
		}
	}
}

// A blank secret means the stored one, so a new destination beside it would be handed that secret.
func TestAStoredSecretIsNotSentToANewServer(t *testing.T) {
	f := newAccessFixture(t)
	tok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	save := func(change map[string]any) apiReply {
		_, reply := f.call(t, tok, http.MethodPost, "/setting/update", f.settingsWith(t, tok, change))
		return reply
	}
	if reply := save(map[string]any{
		"smtpHost": "mail.example.com", "smtpPassword": "mail-secret", "ldapHost": "ldap.example.com", "ldapUseTLS": true, "ldapPassword": "ldap-secret", "tgBotToken": "1:tg-secret",
	}); !reply.Success {
		t.Fatal(reply.Msg)
	}
	cases := []struct {
		name   string
		change map[string]any
		want   bool
	}{
		{"another mail server", map[string]any{"smtpHost": "mail.other.example"}, false},
		{"another mail server, with the password", map[string]any{"smtpHost": "mail.other.example", "smtpPassword": "mail-secret"}, true},
		{"another recipient", map[string]any{"smtpTo": "ops@example.com"}, true},
		{"another LDAP server", map[string]any{"ldapHost": "ldap.other.example"}, false},
		{"the same LDAP server without TLS", map[string]any{"ldapUseTLS": false}, false},
		{"LDAP without checking the certificate", map[string]any{"ldapInsecureSkipVerify": true}, false},
		{"another Telegram API server", map[string]any{"tgBotAPIServer": "https://tg.other.example"}, false},
		{"another Telegram API server, with the token", map[string]any{"tgBotAPIServer": "https://tg.other.example", "tgBotToken": "1:tg-secret"}, true},
		{"back to Telegram's own server", map[string]any{"tgBotAPIServer": ""}, true},
	}
	for _, tc := range cases {
		if reply := save(tc.change); reply.Success != tc.want {
			t.Errorf("%s: saved=%v (%s), want %v", tc.name, reply.Success, reply.Msg, tc.want)
		}
	}
	for key, want := range map[string]string{"smtpPassword": "mail-secret", "ldapPassword": "ldap-secret", "tgBotToken": "1:tg-secret", "ldapHost": "ldap.example.com"} {
		if got := storedSetting(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

// tokens:write makes tokens for its own account, inside what the login may do; machine scopes act
// as the owner and take full administration.
func TestMakingTokensStaysInsideTheLogin(t *testing.T) {
	f := newAccessFixture(t)
	role := model.Role{Name: "keys", Tier: access.TierAdmin, Permissions: []string{access.TokensWrite, access.UsersRead}}
	if err := (&panel.RoleService{}).Save(&role); err != nil {
		t.Fatal(err)
	}
	clerk := f.account(t, model.User{Username: "clerk", Tier: access.TierAdmin, RoleId: role.Id})
	clerkTok := f.token(t, "clerk", panel.TokenAccess{UserId: clerk.Id})
	ownerTok := f.token(t, "owner", panel.TokenAccess{UserId: f.owner.Id})
	create := func(token, body string) (string, bool) {
		_, reply := f.call(t, token, http.MethodPost, "/setting/apiTokens/create", body)
		var made struct{ Token string }
		_ = json.Unmarshal(reply.Obj, &made)
		return made.Token, reply.Success
	}
	for name, body := range map[string]string{
		"for the owner":         `{"name":"a","userId":` + itoa(f.owner.Id) + `}`,
		"with node sync's list": `{"name":"b","scope":"node-sync"}`,
		"for a tunnel":          `{"name":"c","scope":"tunnel"}`,
		"for monitoring":        `{"name":"d","scope":"monitor"}`,
		"with more permissions": `{"name":"e","permissions":["settings:write"]}`,
	} {
		if _, ok := create(clerkTok, body); ok {
			t.Errorf("tokens:write alone made a token %s", name)
		}
	}
	own, ok := create(clerkTok, `{"name":"mine"}`)
	if !ok {
		t.Fatal("tokens:write could not make a token for its own account")
	}
	if code, _ := f.call(t, own, http.MethodGet, "/access/admins", ""); code != http.StatusForbidden {
		t.Fatalf("the token reaches the admins: %d", code)
	}
	for _, scope := range []string{"node-sync", "node-admin", "tunnel", "monitor"} {
		if _, ok := create(ownerTok, `{"name":"m-`+scope+`","scope":"`+scope+`"}`); !ok {
			t.Errorf("the owner could not make a %s token", scope)
		}
	}

	_, reply := f.call(t, clerkTok, http.MethodGet, "/setting/apiTokens", "")
	var rows []panel.ApiTokenView
	_ = json.Unmarshal(reply.Obj, &rows)
	if len(rows) != 2 || slices.ContainsFunc(rows, func(r panel.ApiTokenView) bool { return r.UserId != clerk.Id }) {
		t.Fatalf("tokens:write lists %+v, want its own two", rows)
	}
	var ownerRow model.ApiToken
	database.GetDB().Where("name = ?", "owner").First(&ownerRow)
	if _, reply := f.call(t, clerkTok, http.MethodPost, "/setting/apiTokens/delete/"+itoa(ownerRow.Id), `{"expectedScope":"admin"}`); reply.Success {
		t.Fatal("tokens:write deleted the owner's token")
	}
	if _, reply := f.call(t, ownerTok, http.MethodPost, "/setting/apiTokens/delete/"+itoa(rows[1].Id), `{"expectedScope":"admin"}`); !reply.Success {
		t.Fatalf("the owner could not delete a token: %s", reply.Msg)
	}
}

// A token that leaked must not be able to lock its person out: two-factor and the password change
// from a signed-in browser, with the current password and, when it is on, the current code.
func TestTwoFactorAndPasswordNeedThePersonAtTheBrowser(t *testing.T) {
	f := newAccessFixture(t)
	const password = "first-password"
	secret := "JBSWY3DPEHPK3PXP"
	code := func() string { return gotp.NewDefaultTOTP(secret).AtTime(time.Now()) }
	on := func(password string) string {
		return fmt.Sprintf(`{"enable":true,"secret":%q,"code":%q,"password":%q}`, secret, code(), password)
	}
	enabled := func() bool {
		var u model.User
		database.GetDB().First(&u, f.owner.Id)
		return u.TwoFactorEnabled
	}
	b := f.signIn(t, f.owner, password)
	other := f.signIn(t, f.owner, password)
	tok := f.token(t, "full", panel.TokenAccess{UserId: f.owner.Id})

	if _, reply := f.call(t, tok, http.MethodPost, "/access/me/twoFactor", on(password)); reply.Success || enabled() {
		t.Fatal("a token switched two-factor on")
	}
	if _, reply := f.call(t, tok, http.MethodPost, "/setting/update", f.settingsWith(t, tok, map[string]any{"twoFactorEnable": true, "twoFactorToken": secret})); reply.Success || enabled() {
		t.Fatal("the settings form switched two-factor on")
	}
	change := fmt.Sprintf(`{"oldUsername":%q,"oldPassword":%q,"newUsername":%q,"newPassword":"second-password"}`, f.owner.Username, password, f.owner.Username)
	if _, reply := f.call(t, tok, http.MethodPost, "/setting/updateUser", change); reply.Success {
		t.Fatal("a token changed the password")
	}
	for _, wrong := range []string{"", "guess"} {
		if _, reply := b.do(t, http.MethodPost, "/panel/api/access/me/twoFactor", on(wrong)); reply.Success || enabled() {
			t.Fatalf("two-factor was switched on with the password %q", wrong)
		}
	}
	if _, reply := b.do(t, http.MethodPost, "/panel/api/access/me/twoFactor", on(password)); !reply.Success || !enabled() {
		t.Fatalf("two-factor was not switched on: %s", reply.Msg)
	}
	if status, _ := b.do(t, http.MethodGet, "/panel/api/access/me", ""); status != http.StatusOK {
		t.Fatalf("the browser that switched it on is signed out: %d", status)
	}
	if status, _ := other.do(t, http.MethodGet, "/panel/api/access/me", ""); status == http.StatusOK {
		t.Fatal("a sign-in made without the code goes on")
	}

	rebind := fmt.Sprintf(`{"enable":true,"secret":"GEZDGNBVGY3TQOJQ","code":%q,"password":%q}`, gotp.NewDefaultTOTP("GEZDGNBVGY3TQOJQ").AtTime(time.Now()), password)
	if _, reply := b.do(t, http.MethodPost, "/panel/api/access/me/twoFactor", rebind); reply.Success {
		t.Fatal("another authenticator was bound without the current code")
	}
	if _, reply := b.do(t, http.MethodPost, "/panel/api/setting/updateUser", change); reply.Success {
		t.Fatal("the password changed without the current code")
	}
	for _, off := range []string{
		fmt.Sprintf(`{"enable":false,"code":%q}`, code()),
		fmt.Sprintf(`{"enable":false,"password":%q}`, password),
	} {
		if _, reply := b.do(t, http.MethodPost, "/panel/api/access/me/twoFactor", off); reply.Success || !enabled() {
			t.Fatalf("two-factor was switched off with %s", off)
		}
	}
	if _, reply := b.do(t, http.MethodPost, "/panel/api/access/me/twoFactor", fmt.Sprintf(`{"enable":false,"code":%q,"password":%q}`, code(), password)); !reply.Success || enabled() {
		t.Fatalf("two-factor was not switched off: %s", reply.Msg)
	}
	if _, reply := b.do(t, http.MethodPost, "/panel/api/setting/updateUser", change); !reply.Success {
		t.Fatalf("the password was not changed: %s", reply.Msg)
	}
	if status, _ := b.do(t, http.MethodGet, "/panel/api/access/me", ""); status != http.StatusOK {
		t.Fatalf("the browser that changed the password is signed out: %d", status)
	}
}

// A cookie copied before the sign-out is worth nothing after it.
func TestSigningOutEndsACopiedCookie(t *testing.T) {
	f := newAccessFixture(t)
	b := f.signIn(t, f.owner, "first-password")
	stolen := &browser{f: f, cookies: map[string]*http.Cookie{}}
	for name, c := range b.cookies {
		stolen.cookies[name] = c
	}
	if status, _ := stolen.do(t, http.MethodGet, "/panel/api/access/me", ""); status != http.StatusOK {
		t.Fatalf("the copy does not work to begin with: %d", status)
	}
	b.do(t, http.MethodPost, "/logout", "")
	if status, _ := stolen.do(t, http.MethodGet, "/panel/api/access/me", ""); status == http.StatusOK {
		t.Fatal("the copied cookie works after the sign-out")
	}
}

// Reading the log is not emptying it or switching it off, and both leave a trace while it is off.
func TestTheAuditLogIsClearedAndSwitchedByFullAdminsOnTheRecord(t *testing.T) {
	f := newAccessFixture(t)
	reader := f.token(t, "reader", panel.TokenAccess{UserId: f.owner.Id, Permissions: []string{access.AuditRead}})
	admin := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	if code, _ := f.call(t, reader, http.MethodGet, "/access/audit", ""); code != http.StatusOK {
		t.Fatalf("audit:read no longer reads the log: %d", code)
	}
	for path, body := range map[string]string{"/access/audit/clear": "", "/access/audit/settings": `{"enabled":false,"retentionDays":1}`} {
		if code, _ := f.call(t, reader, http.MethodPost, path, body); code != http.StatusForbidden {
			t.Errorf("audit:read reached %s: %d", path, code)
		}
	}
	entries := func() []string {
		var actions []string
		database.GetDB().Model(&model.AuditEntry{}).Where("entity = ?", "audit").Order("id").Pluck("action", &actions)
		return actions
	}
	if _, reply := f.call(t, admin, http.MethodPost, "/access/audit/settings", `{"enabled":false,"retentionDays":1}`); !reply.Success {
		t.Fatal(reply.Msg)
	}
	if got := entries(); !slices.Equal(got, []string{service.AuditSettingsChange}) {
		t.Fatalf("switching the log off left %v", got)
	}
	if _, reply := f.call(t, admin, http.MethodPost, "/access/audit/clear", ""); !reply.Success {
		t.Fatal(reply.Msg)
	}
	if got := entries(); !slices.Equal(got, []string{service.AuditClear}) {
		t.Fatalf("clearing the log left %v", got)
	}
}

// An account kept to its own users finds nobody else's behind its other permissions: not in the
// inbounds, their links, the metrics, the config, the logs or a backup.
func TestOwnUsersOnlyHoldsOutsideTheUsersPage(t *testing.T) {
	service.RegisterSubLinkProvider(sub.NewLinkProvider())
	t.Cleanup(func() { service.RegisterSubLinkProvider(nil) })
	f := newAccessFixture(t)
	role := model.Role{Name: "desk", Tier: access.TierAdmin, Permissions: access.AllPermissions, UsersReadScope: access.ScopeOwn, UsersWriteScope: access.ScopeOwn}
	if err := (&panel.RoleService{}).Save(&role); err != nil {
		t.Fatal(err)
	}
	desk := f.account(t, model.User{Username: "desk", Tier: access.TierAdmin, RoleId: role.Id})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	deskTok := f.token(t, "desk", panel.TokenAccess{UserId: desk.Id})
	for _, email := range []string{"house", "mine"} {
		if reply := f.addClient(t, adminTok, email); !reply.Success {
			t.Fatalf("add %s: %s", email, reply.Msg)
		}
	}
	if err := service.SetOwner([]string{"mine"}, desk.Id); err != nil {
		t.Fatal(err)
	}
	id := itoa(f.inbound.Id)
	raw := func(tok, method, path, body string) string {
		req := httptest.NewRequest(method, "/panel/api"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.engine.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	for _, path := range []string{"/inbounds/list", "/inbounds/list/slim", "/inbounds/get/" + id, "/inbounds/allLinks", "/metrics?users=1"} {
		if all := raw(adminTok, http.MethodGet, path, ""); !strings.Contains(all, "house") || !strings.Contains(all, "mine") {
			t.Fatalf("%s does not name both users to an admin: %s", path, all)
		}
		got := raw(deskTok, http.MethodGet, path, "")
		if strings.Contains(got, "house") || strings.Contains(got, uuidFor("house")) {
			t.Errorf("%s shows another account's user: %s", path, got)
		}
		if !strings.Contains(got, "mine") {
			t.Errorf("%s lacks the account's own user: %s", path, got)
		}
	}
	for _, route := range []string{
		"GET /server/getConfigJson", "POST /server/logs/10", "POST /server/xraylogs/10", "POST /server/amneziawglogs/10", "GET /server/getDb",
		"GET /server/getFullBackup", "GET /server/getMigration", "POST /inbounds/pushClientTraffics", "GET /seats/account/house", "GET /app/reports",
	} {
		method, path, _ := strings.Cut(route, " ")
		if code, _ := f.call(t, deskTok, method, path, ""); code != http.StatusForbidden {
			t.Errorf("%s = %d, want it refused", route, code)
		}
	}

	stored := func() []string {
		emails, err := (&service.InboundService{}).EmailsByInbound(f.inbound.Id)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(emails)
		return emails
	}
	edit := fmt.Sprintf(`{"remark":"renamed","port":%d,"protocol":"vless","enable":true,"settings":"{\"clients\":[],\"decryption\":\"none\"}","streamSettings":"{\"network\":\"tcp\",\"security\":\"none\"}"}`, f.inbound.Port)
	req := httptest.NewRequest(http.MethodPost, "/panel/api/inbounds/update/"+id, strings.NewReader(edit))
	req.Header.Set("Authorization", "Bearer "+deskTok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(wirecodec.MasterPushHeader, "1")
	rec := httptest.NewRecorder()
	f.engine.ServeHTTP(rec, req)
	if body := rec.Body.String(); !strings.Contains(body, `"success":true`) || strings.Contains(body, "house") {
		t.Fatalf("the answer to an inbound edit = %s", body)
	}
	if got := stored(); !slices.Equal(got, []string{"house", "mine"}) {
		t.Fatalf("after the edit the inbound has %v", got)
	}
	add := `{"remark":"new","port":41002,"protocol":"vless","enable":true,"settings":"{\"clients\":[{\"id\":\"` + uuidFor("x") + `\",\"email\":\"x\"}],\"decryption\":\"none\"}","streamSettings":"{\"network\":\"tcp\",\"security\":\"none\"}"}`
	if _, reply := f.call(t, deskTok, http.MethodPost, "/inbounds/add", add); reply.Success {
		t.Fatal("users came in with an inbound and belong to nobody")
	}
	if _, reply := f.call(t, deskTok, http.MethodPost, "/inbounds/"+id+"/delAllClients", ""); !reply.Success {
		t.Fatal(reply.Msg)
	}
	if got := stored(); !slices.Equal(got, []string{"house"}) {
		t.Fatalf("after deleting all its users the inbound has %v, want the other account's left", got)
	}
}

// A delivery names the user it is about, with its subscription id.
func TestWebhooksOfAnAccountKeptToItsOwnUsers(t *testing.T) {
	f := newAccessFixture(t)
	role := model.Role{Name: "desk", Tier: access.TierOperator, Permissions: []string{access.UsersWrite}, UsersReadScope: access.ScopeOwn, UsersWriteScope: access.ScopeOwn}
	if err := (&panel.RoleService{}).Save(&role); err != nil {
		t.Fatal(err)
	}
	desk := f.account(t, model.User{Username: "desk", Tier: access.TierOperator, RoleId: role.Id})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	deskTok := f.token(t, "desk", panel.TokenAccess{UserId: desk.Id})
	ids := map[string]int{}
	for name, tok := range map[string]string{"admin": adminTok, "desk": deskTok} {
		_, reply := f.call(t, tok, http.MethodPost, "/webhooks/save", `{"name":"`+name+`","enable":true,"kind":"ntfy","url":"https://ntfy.sh/`+name+`","secret":"tk"}`)
		var made service.WebhookView
		if err := json.Unmarshal(reply.Obj, &made); err != nil || !reply.Success {
			t.Fatalf("save %s: %s", name, reply.Msg)
		}
		ids[name] = made.Id
	}
	_, reply := f.call(t, deskTok, http.MethodGet, "/webhooks/list", "")
	var rows []service.WebhookView
	if err := json.Unmarshal(reply.Obj, &rows); err != nil || len(rows) != 1 || rows[0].Id != ids["desk"] {
		t.Fatalf("the account sees %s, want its own webhook", reply.Obj)
	}
	if _, reply := f.call(t, deskTok, http.MethodPost, "/webhooks/del/"+itoa(ids["admin"]), ""); reply.Success {
		t.Fatal("the account deleted an admin's webhook")
	}
	for _, owner := range []int{0, desk.Id} {
		if err := (&service.WebhookService{}).Enqueue(eventbus.Event{Type: eventbus.EventUserLimited, Source: "u", Data: eventbus.UserEventData{Email: "u", OwnerId: owner}}); err != nil {
			t.Fatal(err)
		}
	}
	var heard int64
	database.GetDB().Model(&model.WebhookDelivery{}).Where("webhook_id = ?", ids["desk"]).Count(&heard)
	if heard != 1 {
		t.Fatalf("the account's webhook heard %d events, want its own user's one", heard)
	}
}

// An ntfy or Bale webhook sends its token along, so a new address needs it entered again.
func TestAWebhooksTokenIsNotSentToANewServer(t *testing.T) {
	f := newAccessFixture(t)
	tok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	_, reply := f.call(t, tok, http.MethodPost, "/webhooks/save", `{"name":"n","kind":"ntfy","url":"https://ntfy.sh/a","secret":"tk"}`)
	var made service.WebhookView
	if err := json.Unmarshal(reply.Obj, &made); err != nil || !reply.Success {
		t.Fatal(reply.Msg)
	}
	for _, tc := range []struct {
		change string
		want   bool
	}{
		{`"kind":"ntfy","url":"https://ntfy.sh/other"`, true},
		{`"kind":"ntfy","url":"https://ntfy.evil.example/x"`, false},
		{`"kind":"ntfy","url":"http://ntfy.sh/other"`, false},
		{`"kind":"bale","chatId":"1"`, false},
		{`"kind":"ntfy","url":"https://ntfy.evil.example/x","secret":"n"`, true},
	} {
		body := `{"id":` + itoa(made.Id) + `,"name":"n",` + tc.change + `}`
		if _, reply := f.call(t, tok, http.MethodPost, "/webhooks/save", body); reply.Success != tc.want {
			t.Errorf("%s saved=%v (%s), want %v", tc.change, reply.Success, reply.Msg, tc.want)
		}
	}
}
