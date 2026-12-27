package database

import (
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// An update must open a panel where two accounts already share a name, and take up the rule once
// one of them is renamed.
func TestUsernamesBecomeUniqueOnceNoTwoAccountsShareOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x-ui.db")
	reopen := func() {
		t.Helper()
		if err := InitDB(path); err != nil {
			t.Fatalf("InitDB: %v", err)
		}
	}
	reopen()
	t.Cleanup(func() { _ = CloseDB() })
	if !db.Migrator().HasIndex(&model.User{}, "idx_users_username_lower") {
		t.Fatal("a new panel has no rule about usernames")
	}
	if err := db.Exec("DROP INDEX idx_users_username_lower").Error; err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Ali", "ali"} {
		if err := db.Create(&model.User{Username: name, Password: "x"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	_ = CloseDB()
	reopen()
	var names []string
	db.Model(&model.User{}).Where("LOWER(username) = ?", "ali").Order("id").Pluck("username", &names)
	if len(names) != 2 || names[0] != "Ali" || names[1] != "ali" {
		t.Fatalf("after the update the accounts are %v", names)
	}
	if err := db.Model(&model.User{}).Where("username = ?", "ali").Update("username", "ali2").Error; err != nil {
		t.Fatal(err)
	}
	_ = CloseDB()
	reopen()
	if err := db.Create(&model.User{Username: "ALI", Password: "x"}).Error; err == nil {
		t.Fatal("a second account of the name was stored after the rename")
	}
}
