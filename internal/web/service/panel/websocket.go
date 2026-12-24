// Package service: WebSocketService owns the per-connection pump goroutines
// and bridges the HTTP-layer controller to the broadcast hub. The controller
// handles the upgrade handshake and authentication, then hands the raw
// connection to this service which takes ownership of its lifecycle.
package panel

import (
	"encoding/json"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"

	"github.com/google/uuid"
	ws "github.com/gorilla/websocket"
)

const (
	wsWriteWait  = 10 * time.Second
	wsPongWait   = 60 * time.Second
	wsPingPeriod = (wsPongWait * 9) / 10
	// A page names the users it shows, up to a few hundred email addresses.
	wsClientReadLimit = 64 << 10
)

// WebSocketService manages WebSocket client connections. It owns the
// read/write pumps for each accepted connection and registers/unregisters
// clients with the hub.
type WebSocketService struct {
	hub *websocket.Hub
	// watchLive starts the live speeds for a page that asks for them, or for others than before.
	watchLive func(*websocket.Client)
	pingEvery time.Duration
}

// NewWebSocketService creates a service backed by the given hub.
func NewWebSocketService(hub *websocket.Hub, watchLive func(*websocket.Client)) *WebSocketService {
	return &WebSocketService{hub: hub, watchLive: watchLive, pingEvery: wsPingPeriod}
}

// AudienceCheck tells what the account behind a connection may be sent now, and false once it is
// signed out or refused.
type AudienceCheck func() (websocket.Audience, bool)

// HandleConnection takes ownership of an upgraded WebSocket connection:
// registers a new client, starts the read/write pumps, and returns
// immediately. The connection is closed when both pumps exit.
func (s *WebSocketService) HandleConnection(conn *ws.Conn, remoteIP string, audience websocket.Audience, recheck AudienceCheck) {
	if s == nil || s.hub == nil || conn == nil {
		if conn != nil {
			conn.Close()
		}
		return
	}

	client := websocket.NewClient(uuid.New().String(), audience)
	s.hub.Register(client)
	logger.Debugf("WebSocket client %s registered from %s", client.ID, remoteIP)

	go s.writePump(client, conn, recheck)
	go s.readPump(client, conn)
}

// clientMessage is what a page may send: which live speeds it shows, or null for none.
type clientMessage struct {
	Type    string               `json:"type"`
	Payload *websocket.LiveWatch `json:"payload"`
}

func (s *WebSocketService) receive(client *websocket.Client, data []byte) {
	var msg clientMessage
	if err := json.Unmarshal(data, &msg); err != nil || msg.Type != string(websocket.MessageTypeLive) {
		return
	}
	client.SetWatch(msg.Payload)
	if client.Watch() != nil && s.watchLive != nil {
		s.watchLive(client)
	}
}

// readPump takes the page's requests and keeps the gorilla deadline/pong machinery running.
func (s *WebSocketService) readPump(client *websocket.Client, conn *ws.Conn) {
	defer func() {
		if r := common.Recover("WebSocket readPump panic"); r != nil {
			logger.Error("WebSocket readPump panic recovered:", r)
		}
		s.hub.Unregister(client)
		conn.Close()
	}()

	conn.SetReadLimit(wsClientReadLimit)
	_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(wsPongWait))
	})

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			if ws.IsUnexpectedCloseError(err, ws.CloseGoingAway, ws.CloseAbnormalClosure) {
				logger.Debugf("WebSocket read error for client %s: %v", client.ID, err)
			}
			return
		}
		s.receive(client, data)
	}
}

// writePump pushes hub messages to the connection and emits keepalive pings. With each ping the
// account is looked at again: a stream must not outlive a sign-out or a narrowed role.
func (s *WebSocketService) writePump(client *websocket.Client, conn *ws.Conn, recheck AudienceCheck) {
	ticker := time.NewTicker(s.pingEvery)
	defer func() {
		if r := common.Recover("WebSocket writePump panic"); r != nil {
			logger.Error("WebSocket writePump panic recovered:", r)
		}
		ticker.Stop()
		conn.Close()
	}()

	for {
		select {
		case msg, ok := <-client.Send:
			_ = conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			if !ok {
				_ = conn.WriteMessage(ws.CloseMessage, []byte{})
				return
			}
			if err := conn.WriteMessage(ws.TextMessage, msg); err != nil {
				logger.Debugf("WebSocket write error for client %s: %v", client.ID, err)
				return
			}

		case <-ticker.C:
			_ = conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			if recheck != nil {
				audience, ok := recheck()
				if !ok {
					_ = conn.WriteMessage(ws.CloseMessage, []byte{})
					return
				}
				client.SetAudience(audience)
			}
			if err := conn.WriteMessage(ws.PingMessage, nil); err != nil {
				logger.Debugf("WebSocket ping error for client %s: %v", client.ID, err)
				return
			}
		}
	}
}
