package tgbot

import (
	"bytes"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/mymmrac/telego"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// backupFixture is a panel with an OpenVPN and a WireGuard inbound and one
// client, its database and backups in a throwaway folder.
func backupFixture(t *testing.T) (*Tgbot, func() []apiCall) {
	t.Helper()
	_, calls := newScreenTgbot(t, false)
	localizeWithRealBundle(t)
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	tb := initReportDB(t)
	db := database.GetDB()
	for _, ib := range []model.Inbound{
		{Tag: "ovpn", Port: 1194, Enable: true, Protocol: model.OpenVPN, Settings: `{"clients":[]}`},
		{Tag: "wg", Port: 51820, Enable: true, Protocol: model.WireGuard, Settings: `{"clients":[]}`},
	} {
		if err := db.Create(&ib).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&model.ClientRecord{Email: "alice", Enable: true}).Error; err != nil {
		t.Fatal(err)
	}
	setTestAdmins(t, 1)
	tb.resolveScreenArt()
	return tb, calls
}

func documentsOf(calls []apiCall) []apiCall {
	var documents []apiCall
	for _, call := range calls {
		if call.Method == "sendDocument" {
			documents = append(documents, call)
		}
	}
	return documents
}

// A Hide button on a backup deleted the admin's only copy of the database with
// one tap, so neither delivery path may offer a way to delete the files.
func TestBackupFilesCarryNoHideButton(t *testing.T) {
	for _, tc := range []struct {
		name    string
		deliver func(tb *Tgbot)
	}{
		{"backup button", func(tb *Tgbot) {
			tb.answerCallback(&telego.CallbackQuery{
				ID: "q1", From: telego.User{ID: 1}, Data: cbBackup,
				Message: &telego.Message{MessageID: 50, Chat: telego.Chat{ID: 1, Type: "private"}},
			}, true)
		}},
		{"scheduled backup", func(tb *Tgbot) { tb.SendBackupToAdmins() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tb, calls := backupFixture(t)
			tc.deliver(tb)

			documents := documentsOf(calls())
			if len(documents) != 1 {
				t.Fatalf("documents = %d, want the full backup alone (calls: %v)", len(documents), methods(calls()))
			}
			for _, document := range documents {
				if markup, ok := document.Payload["reply_markup"]; ok {
					t.Errorf("%v carries a keyboard that can delete it: %v", document.Payload["filename"], markup)
				}
			}
		})
	}
}

// The files used to land under the menu and bury it, so the bot looked dead to
// an admin who stayed at the bottom of the chat.
func TestBackupButtonMovesTheMenuBelowTheFiles(t *testing.T) {
	tb, calls := backupFixture(t)
	const chatID int64 = 1
	tb.screenCategory(chatID, "maintenance")
	menu, ok := tb.screens().get(chatID)
	if !ok {
		t.Fatal("menu not tracked")
	}
	before := len(calls())

	tb.answerCallback(&telego.CallbackQuery{
		ID: "q1", From: telego.User{ID: 1}, Data: cbBackup,
		Message: &telego.Message{MessageID: menu.msgID, Chat: telego.Chat{ID: chatID, Type: "private"}},
	}, true)

	got := calls()[before:]
	want := []string{"answerCallbackQuery", "sendDocument", "sendPhoto", "deleteMessage"}
	if !reflect.DeepEqual(methods(got), want) {
		t.Fatalf("calls = %v, want %v", methods(got), want)
	}
	if deleted := got[3].Payload["message_id"]; deleted != float64(menu.msgID) {
		t.Errorf("deleted message %v, want the old menu %d", deleted, menu.msgID)
	}
	current, ok := tb.screens().get(chatID)
	if !ok || current.msgID == menu.msgID || !hasButton(current.rows, cbBackup) {
		t.Errorf("tracked screen = %+v, want a new maintenance menu", current)
	}
}

// A scheduled backup arrives unprompted: it must not move a menu the admin may
// be using at that moment.
func TestScheduledBackupLeavesTheMenuInPlace(t *testing.T) {
	tb, calls := backupFixture(t)
	tb.screenCategory(1, "maintenance")
	menu, _ := tb.screens().get(1)
	before := len(calls())

	tb.SendBackupToAdmins()

	if got := methods(calls()[before:]); !reflect.DeepEqual(got, []string{"sendDocument"}) {
		t.Errorf("calls = %v, want only the backup", got)
	}
	if current, _ := tb.screens().get(1); current.msgID != menu.msgID {
		t.Errorf("tracked menu moved from %d to %d", menu.msgID, current.msgID)
	}
}

func hasButton(rows [][]telego.InlineKeyboardButton, data string) bool {
	for _, row := range rows {
		for _, button := range row {
			if button.CallbackData == data {
				return true
			}
		}
	}
	return false
}

// The bot sent the database and Xray's config.json, which lists no OpenVPN or
// WireGuard inbound, and on PostgreSQL a dump a SQLite panel cannot import.
func TestBotBackupIsTheFullBackupAndSaysWhatItHolds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		deliver func(tb *Tgbot)
	}{
		{"backup button", func(tb *Tgbot) {
			tb.answerCallback(&telego.CallbackQuery{
				ID: "q1", From: telego.User{ID: 1}, Data: cbBackup,
				Message: &telego.Message{MessageID: 50, Chat: telego.Chat{ID: 1, Type: "private"}},
			}, true)
		}},
		{"scheduled backup", func(tb *Tgbot) { tb.SendBackupToAdmins() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tb, calls := backupFixture(t)
			tc.deliver(tb)

			documents := documentsOf(calls())
			if len(documents) != 1 {
				t.Fatalf("documents = %d, want one (calls: %v)", len(documents), methods(calls()))
			}
			name, _ := documents[0].Payload["filename"].(string)
			if !regexp.MustCompile(`^manifold-backup-.+-\d{8}-\d{6}\.tar\.gz$`).MatchString(name) {
				t.Errorf("file name %q, want the full backup's manifold-backup-<host>-<time>.tar.gz", name)
			}
			archive, _ := documents[0].Payload["document"].([]byte)
			report, err := (&service.ServerService{}).InspectBackup(bytes.NewReader(archive))
			if err != nil {
				t.Fatalf("the panel's restore cannot read what the bot sent: %v", err)
			}
			if report.Inbounds != 2 || report.Clients != 1 {
				t.Errorf("the backup holds %d inbounds and %d clients, want 2 and 1", report.Inbounds, report.Clients)
			}
			caption := documents[0].text()
			for _, want := range []string{config.GetProductVersion(), "openvpn 1", "wireguard 1", tb.I18nBot("tgbot.messages.backupClients", "Clients==1")} {
				if !strings.Contains(caption, want) {
					t.Errorf("caption %q does not say %q", caption, want)
				}
			}
		})
	}
}

// A bot may upload at most 50 MB: a larger backup must be explained, not lost.
func TestBotBackupTooLargeForTelegramIsExplained(t *testing.T) {
	tb, calls := backupFixture(t)
	prev := telegramDocumentLimit
	telegramDocumentLimit = 100
	t.Cleanup(func() { telegramDocumentLimit = prev })

	tb.SendBackupToAdmins()

	got := calls()
	if documents := documentsOf(got); len(documents) != 0 {
		t.Fatalf("sent %d documents over the limit", len(documents))
	}
	explained := false
	for _, call := range got {
		if call.Method == "sendMessage" && strings.Contains(call.text(), "100.00B") && strings.Contains(call.text(), "Telegram") {
			explained = true
		}
	}
	if !explained {
		t.Fatalf("calls = %v, want a message saying the backup is too large for Telegram", methods(got))
	}
}
