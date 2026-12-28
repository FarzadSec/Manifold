package database

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// L3: 0.29.0 took a key broken over lines, as base64 skips line breaks, and its peer worked; this
// version reads one line and left such a peer out. Stored client keys are rewritten once.
func TestStoredWireGuardKeysAreRewrittenOnOneLine(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	if err := InitDB(config.GetDBPath()); err != nil {
		t.Fatalf("init db: %v", err)
	}
	t.Cleanup(func() { _ = CloseDB() })
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	broken := key[:20] + "\n" + key[20:] + "\n"
	settings, _ := json.Marshal(map[string]any{"clients": []any{
		map[string]any{"email": "dana", "publicKey": broken, "privateKey": key, "preSharedKey": "no key at all"},
	}})
	inbound := model.Inbound{Tag: "wg-keys", Port: 51999, Protocol: model.WireGuard, Enable: true, Settings: string(settings)}
	if err := db.Create(&inbound).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ClientRecord{Email: "dana", SubID: "dana-sub", PublicKey: broken, PrivateKey: key}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("seeder_name = ?", "WireguardKeysOnOneLine").Delete(&model.HistoryOfSeeders{}).Error; err != nil {
		t.Fatal(err)
	}

	if err := runSeeders(false); err != nil {
		t.Fatalf("runSeeders: %v", err)
	}
	var stored model.Inbound
	if err := db.First(&stored, inbound.Id).Error; err != nil {
		t.Fatal(err)
	}
	var got struct {
		Clients []map[string]string `json:"clients"`
	}
	if err := json.Unmarshal([]byte(stored.Settings), &got); err != nil || len(got.Clients) != 1 {
		t.Fatalf("settings %s: %v", stored.Settings, err)
	}
	if c := got.Clients[0]; c["publicKey"] != key || c["privateKey"] != key || c["preSharedKey"] != "no key at all" {
		t.Fatalf("inbound client keys %q", c)
	}
	var record model.ClientRecord
	if err := db.Where("email = ?", "dana").First(&record).Error; err != nil || record.PublicKey != key || record.PrivateKey != key {
		t.Fatalf("client record keys %q %q, %v", record.PublicKey, record.PrivateKey, err)
	}
	var done int64
	db.Model(&model.HistoryOfSeeders{}).Where("seeder_name = ?", "WireguardKeysOnOneLine").Count(&done)
	if done != 1 {
		t.Fatalf("the rewrite is recorded %d times, want once", done)
	}
}
