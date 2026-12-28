package panel

import (
	"strconv"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
)

func itoa(n int) string { return strconv.Itoa(n) }

// A token is never worth more than the login that made it: no other account, permission, reach or
// lifetime, whatever route it is made by.
func TestATokenCannotHoldMoreThanItsMaker(t *testing.T) {
	setupAPITokenTestDB(t)
	db := database.GetDB()
	var owner model.User
	if err := db.Where("is_owner = ?", true).First(&owner).Error; err != nil {
		t.Fatal(err)
	}
	keys := model.Role{Name: "keys", Tier: access.TierAdmin, Permissions: []string{access.TokensWrite, access.UsersRead}}
	desk := model.Role{Name: "desk", Tier: access.TierAdmin, Permissions: []string{access.TokensWrite, access.AdminsWrite, access.UsersWrite}, UsersReadScope: access.ScopeOwn, UsersWriteScope: access.ScopeOwn}
	for _, r := range []*model.Role{&keys, &desk} {
		if err := (&RoleService{}).Save(r); err != nil {
			t.Fatal(err)
		}
	}
	accounts := map[string]model.User{"owner": owner}
	for name, u := range map[string]model.User{
		"admin": {Tier: access.TierAdmin}, "keys": {Tier: access.TierAdmin, RoleId: keys.Id},
		"desk": {Tier: access.TierAdmin, RoleId: desk.Id}, "op": {Tier: access.TierOperator},
	} {
		u.Username, u.Password = name, "x"
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		accounts[name] = u
	}
	login := func(name string) *access.Actor {
		u := accounts[name]
		actor, err := access.Resolve(&u)
		if err != nil {
			t.Fatal(err)
		}
		return actor
	}
	token := func(row model.ApiToken) *access.Actor {
		actor, err := access.ResolveToken(&row)
		if err != nil {
			t.Fatal(err)
		}
		return actor
	}
	soon := time.Now().Add(time.Hour).UnixMilli()
	narrow := model.ApiToken{Permissions: []string{access.TokensWrite, access.UsersRead}}
	cases := []struct {
		name    string
		by      *access.Actor
		as      string
		perms   []string
		expires int64
		want    bool
	}{
		{"its own account", login("keys"), "keys", nil, 0, true},
		{"tokens:write alone for the owner", login("keys"), "owner", nil, 0, false},
		{"tokens:write alone for an operator", login("keys"), "op", []string{access.UsersRead}, 0, false},
		{"a permission its role lacks", login("keys"), "keys", []string{access.NodesRead}, 0, false},
		{"an admin for an operator", login("admin"), "op", nil, 0, true},
		{"an admin for the owner", login("admin"), "owner", []string{access.UsersRead}, 0, false},
		{"the owner for an admin", login("owner"), "admin", nil, 0, true},
		{"own users only, for an account that sees all", login("desk"), "op", []string{access.UsersRead}, 0, false},
		{"a narrowed token, wider", token(narrow), "owner", []string{access.NodesRead}, 0, false},
		{"a narrowed token, without a list", token(narrow), "owner", nil, 0, false},
		{"a narrowed token, as narrow", token(narrow), "owner", []string{access.UsersRead}, 0, true},
		{"a full token of the version before", token(model.ApiToken{}), "owner", nil, 0, true},
		{"a token that expires, for good", token(model.ApiToken{ExpiresAt: soon}), "owner", nil, 0, false},
		{"a token that expires, for less", token(model.ApiToken{ExpiresAt: soon}), "owner", nil, soon - 1000, true},
		{"a capped token", token(model.ApiToken{MaxRequests: 5}), "owner", nil, 0, false},
	}
	for _, tc := range cases {
		err := (&ApiTokenService{}).CheckGrant(tc.by, TokenAccess{UserId: accounts[tc.as].Id, Permissions: tc.perms}, tc.expires)
		if (err == nil) != tc.want {
			t.Errorf("%s: %v, want allowed=%v", tc.name, err, tc.want)
		}
	}

	// An addon's token is one too: installing or updating it is no way around.
	manifest := []byte(`{"id":"x-bot","permissions":["nodes:read"]}`)
	if _, err := (&AddonService{}).Install(manifest, token(narrow)); err == nil {
		t.Error("a narrowed token of the owner installed an addon with more than it has")
	}
	if _, err := (&AddonService{}).Install(manifest, login("owner")); err != nil {
		t.Fatal(err)
	}
	if _, err := (&AddonService{}).Install([]byte(`{"id":"x-bot","permissions":["users:write"]}`), login("op")); err == nil {
		t.Error("an operator changed what the owner's addon may do")
	}
}
