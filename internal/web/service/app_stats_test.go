package service

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func statsSession(t *testing.T, stats bool) (*AppService, model.AppSession) {
	t.Helper()
	svc := initAppTestDB(t, true)
	if err := (&SettingService{}).setBool("appStats", stats); err != nil {
		t.Fatalf("set appStats: %v", err)
	}
	statsLimiter = &appStatsLimiter{batches: map[string]int{}}
	return svc, signedInSession(t, svc, seedReportingClient(t, 0), "device-one")
}

func locationRef(n int) *int { return &n }

func TestConnResultsAreRefusedWhileTheSettingIsOff(t *testing.T) {
	svc, session := statsSession(t, false)
	if _, err := svc.RecordConnEvents(session, []AppConnEventInput{{Protocol: "vless", OK: true}}); !errors.Is(err, ErrAppStatsOff) {
		t.Fatalf("RecordConnEvents with appStats off = %v, want ErrAppStatsOff", err)
	}
}

func TestConnResultsAreStoredWithoutTheAccountAndCleaned(t *testing.T) {
	svc, session := statsSession(t, true)
	now := time.Now().UnixMilli()
	n, err := svc.RecordConnEvents(session, []AppConnEventInput{
		{At: now, Protocol: "VLESS", LocationID: locationRef(2), OK: true, Ms: 999_999, Error: "ignored", Network: "wifi", OS: "windows", AppVersion: "2.0.0"},
		{At: 1, Protocol: "openvpn", LocationID: locationRef(-3), Error: "auth_failed", Network: "satellite", Carrier: "MCI", OS: "plan9"},
		{Protocol: "bad protocol!", OK: true},
		{Protocol: "wireguard", Error: "DROP TABLE"},
	})
	if err != nil || n != 3 {
		t.Fatalf("RecordConnEvents = %d, %v; want 3 stored", n, err)
	}
	var rows []model.AppConnEvent
	if err := database.GetDB().Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		rows[i].Id = 0
	}
	if rows[1].At < now-time.Minute.Milliseconds() {
		t.Fatalf("an attempt dated 1970 kept its date %d instead of now", rows[1].At)
	}
	want := []model.AppConnEvent{
		{At: now, LocationID: 2, Protocol: "vless", OK: true, Ms: 120_000, Network: "wifi", OS: "windows", AppVersion: "2.0.0"},
		{At: rows[1].At, Protocol: "openvpn", Error: "auth_failed", Carrier: "MCI"},
		{At: rows[2].At, Protocol: "wireguard"},
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("stored = %+v\nwant     %+v", rows, want)
	}
}

func TestConnResultsAreLimitedPerSubscriptionAnHour(t *testing.T) {
	svc, session := statsSession(t, true)
	for i := range appStatsBatchesPerHour {
		if _, err := svc.RecordConnEvents(session, []AppConnEventInput{{Protocol: "vless", OK: true}}); err != nil {
			t.Fatalf("batch %d: %v", i+1, err)
		}
	}
	if _, err := svc.RecordConnEvents(session, []AppConnEventInput{{Protocol: "vless", OK: true}}); !errors.Is(err, ErrAppTooManyStats) {
		t.Fatalf("batch %d in an hour = %v, want ErrAppTooManyStats", appStatsBatchesPerHour+1, err)
	}
}

func TestConnStatsSumPerLocationProtocolAndNetworkWorstFirst(t *testing.T) {
	svc, session := statsSession(t, true)
	loc, err := svc.SaveLocation(model.AppLocation{Name: "Germany", CountryCode: "DE"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	in := []AppConnEventInput{
		{At: now, Protocol: "vless", LocationID: &loc.Id, OK: true, Ms: 1000, Network: "cellular", Carrier: "MCI"},
		{At: now, Protocol: "vless", LocationID: &loc.Id, OK: true, Ms: 3000, Network: "cellular", Carrier: "MCI"},
		{At: now, Protocol: "vless", LocationID: &loc.Id, Error: "no_traffic", Network: "cellular", Carrier: "MCI"},
		{At: now, Protocol: "wireguard", LocationID: &loc.Id, Error: "timeout", Network: "wifi"},
		{At: now, Protocol: "wireguard", LocationID: &loc.Id, Error: "no_traffic", Network: "wifi"},
		{At: now, Protocol: "wireguard", LocationID: &loc.Id, Error: "timeout", Network: "wifi"},
		{At: now - 30*time.Hour.Milliseconds(), Protocol: "openvpn", OK: true, Network: "wifi"},
	}
	if _, err := svc.RecordConnEvents(session, in); err != nil {
		t.Fatal(err)
	}
	stats, err := svc.ConnStats(24)
	if err != nil {
		t.Fatal(err)
	}
	for i := range stats {
		stats[i].LastAt = 0
	}
	want := []AppConnStat{
		{LocationID: loc.Id, Location: "Germany", CountryCode: "DE", Protocol: "wireguard", Network: "wifi", Attempts: 3, TopError: "timeout"},
		{LocationID: loc.Id, Location: "Germany", CountryCode: "DE", Protocol: "vless", Network: "cellular", Carrier: "MCI", Attempts: 3, Successes: 2, SuccessRate: 66.6, AvgMs: 2000, TopError: "no_traffic"},
	}
	if !slices.Equal(stats, want) {
		t.Fatalf("ConnStats(24) = %+v\nwant          %+v", stats, want)
	}
}

func TestAppMirrorsAreHTTPPrefixesEndingInASlash(t *testing.T) {
	got, err := SanitizeAppMirrors(" https://b.example.com:2096/sub \n\nhttps://b.example.com:2096/sub/\nhttp://c.example.com/s/")
	if err != nil || got != "https://b.example.com:2096/sub/\nhttp://c.example.com/s/" {
		t.Fatalf("SanitizeAppMirrors = %q, %v", got, err)
	}
	if _, err := SanitizeAppMirrors("ftp://b.example.com/sub/"); err == nil {
		t.Fatal("an ftp:// backup address was accepted")
	}
	many := "https://a1.example/\nhttps://a2.example/\nhttps://a3.example/\nhttps://a4.example/\nhttps://a5.example/\nhttps://a6.example/"
	if n := len(ParseAppMirrors(many)); n != maxAppMirrors {
		t.Fatalf("ParseAppMirrors kept %d prefixes, want %d", n, maxAppMirrors)
	}
}
