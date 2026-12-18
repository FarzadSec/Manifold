package sub

import (
	"net/http"
	"slices"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

func setAppSetting(t *testing.T, key, value string) {
	t.Helper()
	if err := database.GetDB().Create(&model.Setting{Key: key, Value: value}).Error; err != nil {
		t.Fatalf("set %s: %v", key, err)
	}
}

func TestAppProfileCarriesTheBackupLinksRenewLinkStatsAndFragment(t *testing.T) {
	seedAppAccount(t, true)
	setAppSetting(t, "appMirrors", "https://backup.example.com:2096/sub/\nhttps://cdn.example.net/s/")
	setAppSetting(t, "appRenewUrl", "t.me/datacraft_bot?start=renew")
	setAppSetting(t, "appStats", "true")
	var vless model.Inbound
	if err := database.GetDB().Where("tag = ?", "vless-de").First(&vless).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := (&service.AppService{}).SaveLocation(model.AppLocation{Name: "Germany", CountryCode: "DE", Fragment: true, InboundIds: []int{vless.Id}}); err != nil {
		t.Fatal(err)
	}

	profile := appProfile(t)
	mirrors, _ := profile["apiMirrors"].([]any)
	want := []any{"https://backup.example.com:2096/sub/" + appSubID, "https://cdn.example.net/s/" + appSubID}
	if !slices.Equal(mirrors, want) {
		t.Fatalf("apiMirrors = %v, want %v", profile["apiMirrors"], want)
	}
	if profile["renewUrl"] != "https://t.me/datacraft_bot?start=renew" || profile["stats"] != true {
		t.Fatalf("renewUrl = %v, stats = %v", profile["renewUrl"], profile["stats"])
	}
	locations, _ := profile["locations"].([]any)
	if len(locations) != 1 || locations[0].(map[string]any)["fragment"] != true {
		t.Fatalf("locations = %v, want Germany with fragment", locations)
	}
}

func TestAppProfileLeavesTheNewFieldsOutWhenUnset(t *testing.T) {
	seedAppAccount(t, true)
	profile := appProfile(t)
	for _, key := range []string{"apiMirrors", "renewUrl", "stats"} {
		if _, ok := profile[key]; ok {
			t.Fatalf("profile has %s = %v while the setting is unset", key, profile[key])
		}
	}
}

func TestAppStatsStoresTheBatchOnlyWhileTheSettingIsOn(t *testing.T) {
	seedAppAccount(t, true)
	router := newAppTestRouter()
	token := loginApp(t, router, "/sub/")
	batch := map[string]any{"events": []map[string]any{{"protocol": "vless", "locationId": 1, "ok": true, "ms": 900, "network": "wifi"}}}
	call := appCall{method: http.MethodPost, path: "/sub/" + appSubID + "/app/v1/stats", token: token, hwid: appDevice, body: batch}

	if code, out := callApp(t, router, call); code != http.StatusForbidden || out["error"] != "stats_off" {
		t.Fatalf("stats while off = %d %v, want 403 stats_off", code, out)
	}
	setAppSetting(t, "appStats", "true")
	if code, out := callApp(t, router, call); code != http.StatusOK || out["stored"] != float64(1) {
		t.Fatalf("stats while on = %d %v, want 200 stored 1", code, out)
	}
	if code, out := callApp(t, router, appCall{method: http.MethodPost, path: call.path, hwid: appDevice, body: batch}); code != http.StatusUnauthorized {
		t.Fatalf("stats without a session = %d %v, want 401", code, out)
	}
	var stored []model.AppConnEvent
	if err := database.GetDB().Find(&stored).Error; err != nil || len(stored) != 1 || stored[0].Protocol != "vless" || stored[0].Ms != 900 {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}
