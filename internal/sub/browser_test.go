package sub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// seedBrowserInbound gives the account a browser inbound that serves a location.
func seedBrowserInbound(t *testing.T, email, subID string) (location int) {
	t.Helper()
	db := database.GetDB()
	var record model.ClientRecord
	if err := db.Where("email = ?", email).First(&record).Error; err != nil {
		t.Fatal(err)
	}
	inbound := &model.Inbound{
		UserId: 1, Tag: "web", Remark: "browser-de", Enable: true, Port: 9443, Protocol: model.Browser, StreamSettings: "",
		Settings: `{"server":{"domain":"de.example.com","certificateFile":"/c","keyFile":"/k"},"clients":[{"email":"` + email + `","subId":"` + subID + `","enable":true,"password":"dana-pass-1"}]}`,
	}
	place := &model.AppLocation{Name: "Germany", CountryCode: "DE", City: "Frankfurt", Timezone: "Europe/Berlin"}
	for _, row := range []any{inbound, place} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []any{&model.ClientInbound{ClientId: record.Id, InboundId: inbound.Id}, &model.AppLocationInbound{InboundID: inbound.Id, LocationID: place.Id}} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	return place.Id
}

func TestAppProfileNamesTheBrowserProxiesApartFromTheConfigs(t *testing.T) {
	seedAppAccount(t, true)
	location := seedBrowserInbound(t, appUser, appSubID)
	router := newAppTestRouter()
	profileOf := func(device string) (AppProfile, string) {
		t.Helper()
		base := "/sub/" + appSubID + "/app/v1"
		status, out := callApp(t, router, appCall{method: http.MethodPost, path: base + "/login", body: map[string]string{"username": appUser, "deviceId": device}})
		token, _ := out["token"].(string)
		if status != http.StatusOK || token == "" {
			t.Fatalf("login: %d %v", status, out)
		}
		status, out = callApp(t, router, appCall{method: http.MethodGet, path: base + "/profile", token: token, hwid: device})
		if status != http.StatusOK {
			t.Fatalf("profile: %d %v", status, out)
		}
		raw, _ := json.Marshal(out)
		var profile AppProfile
		if err := json.Unmarshal(raw, &profile); err != nil {
			t.Fatal(err)
		}
		return profile, string(raw)
	}
	profile, _ := profileOf(appDevice)
	if len(profile.Browser) != 1 {
		t.Fatalf("browser proxies %+v", profile.Browser)
	}
	proxy := profile.Browser[0]
	if proxy.Host != "de.example.com" || proxy.Port != 9443 || proxy.LocationID == nil || *proxy.LocationID != location {
		t.Errorf("proxy %+v", proxy)
	}
	if proxy.Password == "dana-pass-1" || !strings.Contains(proxy.Username, ".") {
		t.Errorf("the account's own login was handed out: %+v", proxy)
	}
	if len(profile.Locations) != 1 || profile.Locations[0].ID != location {
		t.Errorf("its location is missing: %+v", profile.Locations)
	}
	for _, cfg := range profile.Configs {
		if strings.HasPrefix(cfg.Link, browserLinkScheme) || cfg.Protocol == "browser" {
			t.Errorf("an app without a use for it would be given %+v", cfg)
		}
	}
	if len(profile.Configs) != 3 {
		t.Errorf("%d configs, want the three others", len(profile.Configs))
	}
	other, _ := profileOf("another-device-01")
	if other.Browser[0].Username == proxy.Username || other.Browser[0].Password == proxy.Password {
		t.Error("two devices were given one login")
	}
}

func TestNoSubscriptionBodyCarriesTheBrowserProxy(t *testing.T) {
	seedFilesAccount(t)
	seedBrowserInbound(t, filesUser, filesSubID)
	router := newBodyRouter()
	for _, path := range []string{"/sub/", "/json/", "/clash/", "/singbox/"} {
		for _, agent := range []string{"v2rayNG/1.10.32", "SFA/1.12.12", "clash-verge/v2.4.2", chromeAgent} {
			rec := fetchBody(t, router, path+filesSubID, agent)
			body := strings.ToLower(rec.Body.String())
			if rec.Code != http.StatusOK || !strings.Contains(body, "vless") {
				t.Fatalf("%s for %q: %d\n%s", path, agent, rec.Code, body)
			}
			if strings.Contains(body, "browser") || strings.Contains(body, "9443") {
				t.Errorf("%s for %q carries the browser proxy:\n%s", path, agent, body)
			}
		}
	}
}
