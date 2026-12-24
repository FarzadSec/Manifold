package job

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/global"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// An idle account Xray lists with zeros is not online by it.
func TestOnlyAccountsThatMovedBytesAreActive(t *testing.T) {
	emails, active := activeClients([]*xray.ClientTraffic{
		{Email: "idle@x"}, {Email: "up@x", Up: 1024}, {Email: "down@x", Down: 2048}, nil,
	})
	if want := []string{"up@x", "down@x"}; !slices.Equal(emails, want) || len(active) != 2 || !active["up@x"] || !active["down@x"] {
		t.Fatalf("active = %v %v, want %v", emails, active, want)
	}
}

type hubServer struct {
	global.WebServer
	hub *websocket.Hub
}

func (s hubServer) GetWSHub() any { return s.hub }

// With Xray stopped the job returned before it told the pages anything, so the usage of OpenVPN,
// WireGuard and L2TP users stood still until a reload.
func TestUsageReachesThePagesWhileXrayIsStopped(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dir)
	dbtest.InitDB(t, filepath.Join(dir, "x-ui.db"))
	inbound := &model.Inbound{UserId: 1, Tag: "ovpn", Port: 1194, Protocol: model.OpenVPN, Enable: true, Up: 5, Down: 700, Settings: "{}"}
	if err := database.GetDB().Create(inbound).Error; err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Create(&xray.ClientTraffic{InboundId: inbound.Id, Email: "vpn@x", Enable: true, Up: 5, Down: 700}).Error; err != nil {
		t.Fatal(err)
	}
	hub := websocket.NewHub()
	go hub.Run()
	t.Cleanup(hub.Stop)
	previous := global.GetWebServer()
	global.SetWebServer(hubServer{hub: hub})
	t.Cleanup(func() { global.SetWebServer(previous) })
	page := websocket.NewClient("page", websocket.FullAudience)
	hub.Register(page)
	for !websocket.HasClients() {
		time.Sleep(time.Millisecond)
	}

	NewXrayTrafficJob().Run()

	got := map[string]json.RawMessage{}
	for len(got) < 2 {
		select {
		case raw := <-page.Send:
			var msg struct {
				Type    string
				Payload json.RawMessage
			}
			if err := json.Unmarshal(raw, &msg); err != nil {
				t.Fatal(err)
			}
			got[msg.Type] = msg.Payload
		case <-time.After(3 * time.Second):
			t.Fatalf("the page got only %v", got)
		}
	}
	var stats struct {
		Clients  []struct{ Down int64 }
		Inbounds []struct{ Down int64 }
	}
	if err := json.Unmarshal(got["client_stats"], &stats); err != nil {
		t.Fatal(err)
	}
	if len(stats.Clients) != 1 || stats.Clients[0].Down != 700 || len(stats.Inbounds) != 1 || stats.Inbounds[0].Down != 700 {
		t.Fatalf("client_stats = %s", got["client_stats"])
	}
	if _, sent := got["traffic"]; !sent {
		t.Fatalf("no online state was sent: %v", got)
	}
}
