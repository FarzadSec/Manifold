package database

import (
	"path/filepath"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// P6-05: names read out of an uploaded database were wrapped in " without doubling the " inside,
// so an index named with one broke the migration, and one more caller could have run its tail.
func TestAnImportedDatabasesNamesStayNames(t *testing.T) {
	t.Run("a unique port index", func(t *testing.T) {
		if err := InitDB(filepath.Join(t.TempDir(), "x-ui.db")); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = CloseDB() })
		for _, stmt := range []string{
			`CREATE TABLE "keep" (a)`,
			`CREATE UNIQUE INDEX "by""port"") ; DROP TABLE keep; --" ON inbounds (port)`,
		} {
			if err := GetDB().Exec(stmt).Error; err != nil {
				t.Fatal(err)
			}
		}
		if err := dropLegacyInboundPortUnique(); err != nil {
			t.Fatalf("dropping a unique port index whose name holds a quote: %v", err)
		}
		var left []string
		GetDB().Raw(`SELECT name FROM sqlite_master WHERE type = 'index' AND name LIKE 'by%'`).Scan(&left)
		if len(left) != 0 || !GetDB().Migrator().HasTable("keep") {
			t.Fatalf("indexes left %v, table keep there: %v", left, GetDB().Migrator().HasTable("keep"))
		}
	})
	t.Run("a table in a dump", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src.db")
		db, err := gorm.Open(sqlite.Open(src), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`CREATE TABLE "odd""name" (a); INSERT INTO "odd""name" VALUES ('row')`).Error; err != nil {
			t.Fatal(err)
		}
		closeGorm(db)
		dump := filepath.Join(dir, "out.dump")
		if err := DumpSQLite(src, dump); err != nil {
			t.Fatalf("dump of a table whose name holds a quote: %v", err)
		}
		rebuilt := filepath.Join(dir, "rebuilt.db")
		if err := RestoreSQLite(dump, rebuilt); err != nil {
			t.Fatal(err)
		}
		back, err := gorm.Open(sqlite.Open(rebuilt), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatal(err)
		}
		defer closeGorm(back)
		var got string
		if err := back.Raw(`SELECT a FROM "odd""name"`).Scan(&got).Error; err != nil || got != "row" {
			t.Fatalf("restored row = %q, %v", got, err)
		}
	})
}
