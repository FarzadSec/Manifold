package panel

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"

	ws "github.com/gorilla/websocket"
)

// connect opens a socket to a service that asks recheck every few milliseconds.
func connect(t *testing.T, audience websocket.Audience, recheck AudienceCheck) (*ws.Conn, *websocket.Hub, chan *websocket.Client) {
	t.Helper()
	hub := websocket.NewHub()
	go hub.Run()
	watches := make(chan *websocket.Client, 4)
	svc := NewWebSocketService(hub, func(c *websocket.Client) { watches <- c })
	svc.pingEvery = 20 * time.Millisecond
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&ws.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		svc.HandleConnection(conn, "test", audience, recheck)
	}))
	conn, reply, err := ws.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = reply.Body.Close()
	t.Cleanup(func() { conn.Close(); hub.Stop(); server.Close() })
	return conn, hub, watches
}

// A stream that nobody looked at again went on after a sign-out, a disabled account or a new password.
func TestASocketEndsWithItsSession(t *testing.T) {
	conn, _, _ := connect(t, websocket.FullAudience, func() (websocket.Audience, bool) { return websocket.Audience{}, false })
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := conn.ReadMessage(); !ws.IsCloseError(err, ws.CloseNoStatusReceived, ws.CloseAbnormalClosure) {
		t.Fatalf("the socket of a session that ended answered %v, want it closed", err)
	}
}

func TestASocketFollowsANarrowedRole(t *testing.T) {
	looked := make(chan struct{}, 100)
	conn, hub, _ := connect(t, websocket.FullAudience, func() (websocket.Audience, bool) {
		looked <- struct{}{}
		return websocket.Audience{Users: true, OwnUsers: true}, true
	})
	// A second look comes only after the first one's answer was applied.
	<-looked
	<-looked
	hub.Broadcast(websocket.MessageTypeClientStats, map[string]string{"email": "somebody-elses"})
	_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, data, err := conn.ReadMessage(); err == nil {
		t.Fatalf("an account that lost its rights was still sent %s", data)
	}
}

func TestAPageAsksForItsSpeedsOverTheSocket(t *testing.T) {
	conn, _, watches := connect(t, websocket.FullAudience, func() (websocket.Audience, bool) { return websocket.FullAudience, true })
	for _, text := range []string{"not json", `{"type":"other","payload":{"inbounds":true}}`, `{"type":"live","payload":{"emails":["ali"],"top":3}}`} {
		if err := conn.WriteMessage(ws.TextMessage, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case c := <-watches:
		if w := c.Watch(); w == nil || w.Inbounds || w.Top != 3 || len(w.Emails) != 1 || w.Emails[0] != "ali" {
			t.Fatalf("watch = %+v", w)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the page's request never arrived")
	}
}
