package panel

import (
	"bytes"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/crypto"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// startDirectory is an LDAP server that finds every name and accepts one password for all of them.
func startDirectory(t *testing.T, password string) *net.TCPAddr {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	message := func(id byte, op byte, body ...byte) []byte {
		inner := append([]byte{0x02, 0x01, id, op, byte(len(body))}, body...)
		return append([]byte{0x30, byte(len(inner))}, inner...)
	}
	serve := func(c net.Conn) {
		defer c.Close()
		head := make([]byte, 2)
		for {
			if _, err := io.ReadFull(c, head); err != nil {
				return
			}
			size := int(head[1])
			if size > 0x80 {
				long := make([]byte, size-0x80)
				_, _ = io.ReadFull(c, long)
				size = 0
				for _, b := range long {
					size = size<<8 | int(b)
				}
			}
			packet := make([]byte, size)
			if _, err := io.ReadFull(c, packet); err != nil {
				return
			}
			id, op := packet[2], packet[3]
			switch op {
			case 0x60:
				code := byte(49)
				if bytes.HasSuffix(packet, []byte(password)) {
					code = 0
				}
				_, _ = c.Write(message(id, 0x61, 0x0a, 1, code, 0x04, 0, 0x04, 0))
			case 0x63:
				_, _ = c.Write(message(id, 0x64, append([]byte{0x04, 3}, 'c', 'n', '=', 0x30, 0)...))
				_, _ = c.Write(message(id, 0x65, 0x0a, 1, 0, 0x04, 0, 0x04, 0))
			}
		}
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return l.Addr().(*net.TCPAddr)
}

func setSettings(t *testing.T, values map[string]string) {
	t.Helper()
	for key, value := range values {
		if err := database.GetDB().Create(&model.Setting{Key: key, Value: value}).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func hashed(t *testing.T, password string) string {
	t.Helper()
	hash, err := crypto.HashPasswordAsBcrypt(password)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// Whoever picks the LDAP server picks every password it accepts, so it opens the owner's account
// only after the owner said so; the other accounts keep signing in through it.
func TestLDAPOpensTheOwnerOnlyWhenTheOwnerLinkedIt(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	addr := startDirectory(t, "directory-password")
	setSettings(t, map[string]string{"ldapEnable": "true", "ldapHost": "127.0.0.1", "ldapPort": itoa(addr.Port), "ldapBaseDN": "dc=x"})
	owner := model.User{Username: "boss", Password: hashed(t, "own-password"), Tier: access.TierAdmin, IsOwner: true}
	helper := model.User{Username: "helper", Password: hashed(t, "own-password"), Tier: access.TierAdmin}
	for _, u := range []*model.User{&owner, &helper} {
		if err := database.GetDB().Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &UserService{}
	opens := func(name, password string) bool {
		user, err := s.CheckUser(name, password, "")
		return err == nil && user.Username == name
	}
	if !opens("helper", "directory-password") {
		t.Fatal("LDAP no longer signs an admin in")
	}
	if opens("boss", "directory-password") {
		t.Fatal("LDAP opened the owner's account without the owner linking it")
	}
	if opens("nobody", "directory-password") {
		t.Fatal("LDAP opened an account the panel does not have")
	}
	if !opens("boss", "own-password") {
		t.Fatal("the owner's own password no longer signs in")
	}
	in := AdminInput{Username: "boss", Tier: access.TierAdmin, LdapLogin: true}
	if err := (&AdminService{}).Update(owner.Id, in); err != nil {
		t.Fatal(err)
	}
	if !opens("boss", "directory-password") {
		t.Fatal("LDAP does not open the owner's account after the owner linked it")
	}
}

// Without a password comparison for an unknown name, the answer's speed tells which names exist.
func TestAnUnknownUsernameTakesAsLongAsAWrongPassword(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	s := &UserService{}
	if err := s.UpdateFirstUser("admin", "s3cret-Pass"); err != nil {
		t.Fatal(err)
	}
	fastest := func(name string) time.Duration {
		best := time.Hour
		for range 4 {
			start := time.Now()
			if _, err := s.CheckUser(name, "wrong", ""); err == nil {
				t.Fatalf("%s signed in with a wrong password", name)
			}
			best = min(best, time.Since(start))
		}
		return best
	}
	wrong, unknown := fastest("admin"), fastest("nobody")
	if unknown < wrong/2 {
		t.Fatalf("an unknown name is refused in %s, a wrong password in %s", unknown, wrong)
	}
}

// Sign-in takes the first account with a name, so a second one under it, or one that only looks
// different, shuts its owner out. The check holds for every way to set a name and in the database.
func TestAUsernameBelongsToOneAccount(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	db := database.GetDB()
	users, admins := &UserService{}, &AdminService{}
	if err := users.UpdateFirstUser("Boss", "s3cret-Pass"); err != nil {
		t.Fatal(err)
	}
	seller, err := admins.Add(AdminInput{Username: "seller", Password: "long-password", Tier: access.TierReseller})
	if err != nil {
		t.Fatal(err)
	}
	for _, taken := range []string{"Boss", "boss", " BOSS "} {
		if err := users.UpdateUser(seller.Id, taken, "long-password"); err == nil {
			t.Errorf("an account renamed itself to %q", taken)
		}
		if _, err := admins.Add(AdminInput{Username: taken, Password: "long-password", Tier: access.TierReseller}); err == nil {
			t.Errorf("an account was made as %q", taken)
		}
	}
	if err := users.UpdateFirstUser("SELLER", "s3cret-Pass"); err == nil {
		t.Error("the owner took a reseller's name")
	}
	if err := db.Create(&model.User{Username: "BOSS", Password: "x"}).Error; err == nil {
		t.Error("the database stores a second account of that name")
	}
	if err := users.UpdateUser(seller.Id, "Seller", "long-password"); err != nil {
		t.Errorf("an account may not change the letter case of its own name: %v", err)
	}
}

// Accounts that already share a name go on working and can still be edited until one is renamed.
func TestAccountsThatSharedANameStayEditable(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	db := database.GetDB()
	if err := db.Exec("DROP INDEX IF EXISTS idx_users_username_lower").Error; err != nil {
		t.Fatal(err)
	}
	upper, lower := model.User{Username: "Ali", Password: "x", Tier: access.TierOperator}, model.User{Username: "ali", Password: "x", Tier: access.TierOperator}
	for _, u := range []*model.User{&upper, &lower} {
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	admins := &AdminService{}
	if err := admins.Update(lower.Id, AdminInput{Username: "ali", Tier: access.TierOperator, Remark: "desk"}); err != nil {
		t.Fatalf("an account that shares its name cannot be edited: %v", err)
	}
	if err := admins.Update(lower.Id, AdminInput{Username: "ALI", Tier: access.TierOperator}); err == nil {
		t.Fatal("a rename to another spelling of the shared name was taken")
	}
}

// The owner's account is the owner's: managing the admins does not reach its password, its role
// or the role it holds, and a token acting as the owner is not the owner.
func TestOnlyTheOwnerChangesTheOwnersAccount(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	db := database.GetDB()
	role := model.Role{Name: "head", Tier: access.TierAdmin, Permissions: access.AllPermissions}
	if err := (&RoleService{}).Save(&role); err != nil {
		t.Fatal(err)
	}
	owner := model.User{Username: "boss", Password: "x", Tier: access.TierAdmin, IsOwner: true, RoleId: role.Id}
	admin := model.User{Username: "helper", Password: "x", Tier: access.TierAdmin}
	for _, u := range []*model.User{&owner, &admin} {
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	as := func(u model.User, viaToken bool) *access.Actor {
		actor, err := access.Resolve(&u)
		if err != nil {
			t.Fatal(err)
		}
		actor.ViaToken = viaToken
		return actor
	}
	keep := AdminInput{Username: "boss", Tier: access.TierAdmin}
	cases := []struct {
		name string
		by   *access.Actor
		id   int
		in   AdminInput
		want bool
	}{
		{"an admin sets the owner's password", as(admin, false), owner.Id, AdminInput{Username: "boss", Tier: access.TierAdmin, Password: "new-password"}, false},
		{"an admin edits the owner", as(admin, false), owner.Id, keep, false},
		{"a token acting as the owner", as(owner, true), owner.Id, keep, false},
		{"the owner", as(owner, false), owner.Id, keep, true},
		{"the owner sets its password without the current one", as(owner, false), owner.Id, AdminInput{Username: "boss", Tier: access.TierAdmin, Password: "new-password"}, false},
		{"an admin sets its own password without the current one", as(admin, false), admin.Id, AdminInput{Username: "helper", Tier: access.TierAdmin, Password: "new-password"}, false},
		{"the owner sets another's password", as(owner, false), admin.Id, AdminInput{Username: "helper", Tier: access.TierAdmin, Password: "new-password"}, true},
	}
	for _, tc := range cases {
		if err := (&AdminService{}).CheckChange(tc.by, tc.id, tc.in); (err == nil) != tc.want {
			t.Errorf("%s: %v, want allowed=%v", tc.name, err, tc.want)
		}
	}
	if err := (&RoleService{}).CheckChange(as(admin, false), role.Id); err == nil {
		t.Error("an admin may change the role the owner holds")
	}
	if err := (&RoleService{}).CheckChange(as(owner, false), role.Id); err != nil {
		t.Errorf("the owner may not change its own role: %v", err)
	}
}

// A webhook kept to one account's users must not start hearing about everybody's when that
// account is deleted; a staff account's webhook stays, as the panel's.
func TestWebhooksOfADeletedAccount(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	db := database.GetDB()
	seller := model.User{Username: "seller", Password: "x", Tier: access.TierReseller}
	staff := model.User{Username: "staff", Password: "x", Tier: access.TierOperator}
	for _, u := range []*model.User{&seller, &staff} {
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
		hook := service.WebhookInput{Name: u.Username, Enable: true, Kind: "ntfy", URL: "https://ntfy.sh/" + u.Username}
		if _, err := (&service.WebhookService{}).Save(hook, &access.Actor{UserId: u.Id, Tier: u.Tier}); err != nil {
			t.Fatal(err)
		}
		if err := (&AdminService{}).Delete(0, u.Id); err != nil {
			t.Fatal(err)
		}
	}
	var left []string
	db.Model(&model.Webhook{}).Where("user_id = 0").Pluck("name", &left)
	var all int64
	db.Model(&model.Webhook{}).Count(&all)
	if strings.Join(left, ",") != "staff" || all != 1 {
		t.Fatalf("left as the panel's: %v of %d webhooks, want staff alone", left, all)
	}
}
