package discord

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

type discordPost struct {
	payload MessagePayload
	files   map[string][]byte
}

// discordRecorder answers like Discord and keeps every message; tooLarge
// rejects any upload the way Discord does above the channel's cap.
func discordRecorder(t *testing.T, tooLarge bool) (*DiscordService, func() []discordPost) {
	t.Helper()
	settingService := setupTestDB(t)
	_ = settingService.SetDiscordBotToken("test-token")
	_ = settingService.SetDiscordChannelId("998877")
	_ = settingService.SetDiscordBotBackup(true)
	var mu sync.Mutex
	var posts []discordPost
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		post := discordPost{files: map[string][]byte{}}
		mediaType, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if strings.HasPrefix(mediaType, "multipart/") {
			if tooLarge {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				_, _ = w.Write([]byte(`{"message": "Request entity too large", "code": 40005}`))
				return
			}
			mr := multipart.NewReader(r.Body, params["boundary"])
			for {
				part, err := mr.NextPart()
				if err != nil {
					break
				}
				data, _ := io.ReadAll(part)
				if part.FormName() == "payload_json" {
					_ = json.Unmarshal(data, &post.payload)
				} else {
					post.files[part.FileName()] = data
				}
			}
		} else {
			_ = json.NewDecoder(r.Body).Decode(&post.payload)
		}
		mu.Lock()
		posts = append(posts, post)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id": "msg"}`))
	}))
	t.Cleanup(server.Close)
	svc := NewDiscordService(settingService)
	svc.SetBaseURL(server.URL)
	svc.SetHTTPClient(server.Client())
	return svc, func() []discordPost {
		mu.Lock()
		defer mu.Unlock()
		return append([]discordPost(nil), posts...)
	}
}

func backupServer() *mockServerProvider {
	return &mockServerProvider{
		status:   &service.Status{Uptime: 86400},
		backup:   []byte("full-backup-archive"),
		manifest: service.BackupManifest{ProductVersion: "9.8.7", Inbounds: map[string]int{"openvpn": 6, "wireguard": 6, "vless": 2}, Clients: 340},
	}
}

func embedText(p MessagePayload) string {
	var b strings.Builder
	b.WriteString(p.Content)
	for _, e := range p.Embeds {
		b.WriteString(e.Title + "\n" + e.Description + "\n")
		for _, f := range e.Fields {
			b.WriteString(f.Name + ": " + f.Value + "\n")
		}
	}
	return b.String()
}

// The report and the backup command sent the database and Xray's config.json,
// which lists no OpenVPN or WireGuard inbound; they now send the full backup.
func TestDiscordSendsTheFullBackupAndSaysWhatItHolds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		deliver func(svc *DiscordService, server *mockServerProvider)
	}{
		{"report", func(svc *DiscordService, server *mockServerProvider) {
			if err := svc.SendReport(context.Background(), server, nil); err != nil {
				t.Fatalf("SendReport: %v", err)
			}
		}},
		{"backup command", func(svc *DiscordService, server *mockServerProvider) {
			gw := NewGatewayClient(svc, svc.settingService, server, &mockInboundProvider{}, &mockXrayRestart{})
			gw.sendBackup(context.Background())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, posts := discordRecorder(t, false)
			tc.deliver(svc, backupServer())

			var upload *discordPost
			for _, p := range posts() {
				if len(p.files) > 0 {
					if upload != nil {
						t.Fatal("more than one upload")
					}
					upload = &p
				}
			}
			if upload == nil {
				t.Fatalf("no upload among %d messages", len(posts()))
			}
			if len(upload.files) != 1 || string(upload.files["manifold-backup-panel-20261202-101500.tar.gz"]) != "full-backup-archive" {
				t.Fatalf("uploaded %d files %v, want the full backup alone", len(upload.files), keysOf(upload.files))
			}
			text := embedText(upload.payload)
			for _, want := range []string{"9.8.7", "openvpn 6", "wireguard 6", "vless 2", "340"} {
				if !strings.Contains(text, want) {
					t.Errorf("the backup's message %q does not say %q", text, want)
				}
			}
		})
	}
}

// Discord refuses an upload over the channel's cap with a 413: the backup must
// then be explained, not lost in a log.
func TestDiscordExplainsABackupOverTheUploadCap(t *testing.T) {
	for _, tc := range []struct {
		name    string
		deliver func(svc *DiscordService, server *mockServerProvider) error
	}{
		{"report", func(svc *DiscordService, server *mockServerProvider) error {
			return svc.SendReport(context.Background(), server, nil)
		}},
		{"backup command", func(svc *DiscordService, server *mockServerProvider) error {
			gw := NewGatewayClient(svc, svc.settingService, server, &mockInboundProvider{}, &mockXrayRestart{})
			gw.sendBackup(context.Background())
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, posts := discordRecorder(t, true)
			if err := tc.deliver(svc, backupServer()); err != nil {
				t.Fatalf("delivery error = %v, want the refusal handled", err)
			}
			for _, p := range posts() {
				if text := embedText(p.payload); strings.Contains(text, "19.00B") && strings.Contains(text, "Discord") {
					return
				}
			}
			t.Fatalf("messages = %+v, want one saying the 19.00B backup is too large for Discord", posts())
		})
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// With backups switched off the report goes alone.
func TestDiscordReportWithoutBackupUploadsNothing(t *testing.T) {
	svc, posts := discordRecorder(t, false)
	_ = svc.settingService.SetDiscordBotBackup(false)
	if err := svc.SendReport(context.Background(), backupServer(), nil); err != nil {
		t.Fatal(err)
	}
	got := posts()
	if len(got) != 1 || len(got[0].files) != 0 {
		t.Fatalf("messages = %+v, want the report alone", got)
	}
}
