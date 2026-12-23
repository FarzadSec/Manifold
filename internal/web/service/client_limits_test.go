package service

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func TestUnservedAccountSaysWhatBecameOfIt(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	db := database.GetDB()
	past, future := time.Now().Add(-time.Hour).UnixMilli(), time.Now().Add(time.Hour).UnixMilli()
	for _, tt := range []struct {
		name    string
		enabled bool
		traffic xray.ClientTraffic
		want    string
	}{
		{name: "Expired", traffic: xray.ClientTraffic{ExpiryTime: past, Total: 10, Up: 20}, want: "expired"},
		{name: "spent", traffic: xray.ClientTraffic{ExpiryTime: future, Total: 10, Up: 4, Down: 6}, want: "quota"},
		{name: "off", traffic: xray.ClientTraffic{ExpiryTime: future, Total: 10, Up: 1}, want: "disabled"},
		{name: "served", enabled: true, traffic: xray.ClientTraffic{Enable: true}, want: ""},
	} {
		record := model.ClientRecord{Email: tt.name, Password: "pw-" + tt.name}
		if err := db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
		// The column's default is true, which GORM writes for a false zero value.
		if err := db.Model(&record).Update("enable", tt.enabled).Error; err != nil {
			t.Fatal(err)
		}
		tt.traffic.Email = tt.name
		if err := db.Create(&tt.traffic).Error; err != nil {
			t.Fatal(err)
		}
		if password, reason := UnservedAccount(tt.name); password != "pw-"+tt.name || reason != tt.want {
			t.Errorf("%s: password %q, reason %q; want %q", tt.name, password, reason, tt.want)
		}
	}
	// L2TP names an account without regard to case.
	if _, reason := UnservedAccount("EXPIRED"); reason != "expired" {
		t.Errorf("in another case: reason %q", reason)
	}
	if password, reason := UnservedAccount("nobody"); password != "" || reason != "" {
		t.Errorf("unknown account: password %q, reason %q", password, reason)
	}
}
