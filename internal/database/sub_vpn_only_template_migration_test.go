package database

import (
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// A settings save stores every value, the untouched default too: such an install must get the new
// notice, while an admin's own text stays as written.
func TestTheOldVpnOnlyNoticeGivesWayToTheNewDefaultButAnAdminsTextStays(t *testing.T) {
	for _, tc := range []struct {
		name, stored string
		kept         bool
	}{
		{"untouched default", "🌐 لینک اشتراک را در مرورگر باز کنید | Open the subscription link in a browser", false},
		{"admin's own text", "🌐 open the link in Chrome", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XUI_DB_FOLDER", t.TempDir())
			if err := InitDB(config.GetDBPath()); err != nil {
				t.Fatalf("init db: %v", err)
			}
			t.Cleanup(func() { _ = CloseDB() })
			if err := db.Create(&model.Setting{Key: "subVpnOnlyTemplate", Value: tc.stored}).Error; err != nil {
				t.Fatal(err)
			}
			if err := runSeeders(false); err != nil {
				t.Fatalf("runSeeders: %v", err)
			}
			var count int64
			if err := db.Model(&model.Setting{}).Where("key = ? AND value = ?", "subVpnOnlyTemplate", tc.stored).Count(&count).Error; err != nil {
				t.Fatal(err)
			}
			if (count == 1) != tc.kept {
				t.Fatalf("stored notice kept = %v, want %v", count == 1, tc.kept)
			}
		})
	}
}
