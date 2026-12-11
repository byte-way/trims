package ws

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	// The /ws route checks Origin against the CORS allowlist before it calls
	// ServeWS (internal/app), because the allowlist lives in internal/app. This
	// stays permissive so that check is the single source of truth; ServeWS must
	// not be mounted on a route that skips it.
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = (pongWait * 9) / 10
	maxMessageSize = 512
)

// RealtimeEvent is the JSON pushed to dashboard sockets. A click event carries
// type:"click", shortCode, alias, timestamp (RFC3339), country, city, device
// and referrer. "referer" is kept for older clients.
type RealtimeEvent struct {
	Type        string `json:"type"`
	ShortCode   string `json:"shortCode,omitempty"`
	Alias       string `json:"alias,omitempty"`
	Country     string `json:"country"`
	City        string `json:"city"`
	Device      string `json:"device"`
	Referrer    string `json:"referrer"`
	Referer     string `json:"referer,omitempty"`
	ActiveCount int    `json:"activeCount,omitempty"`
	Timestamp   string `json:"timestamp"`
}

// ServeWS handles the WebSocket upgrade and client lifecycle
// Route: GET /ws?workspace=:id
// Auth: reads auth_token cookie (same as RequireAuth middleware)
func ServeWS(hub *Hub, w http.ResponseWriter, r *http.Request, userID string, workspaceID string) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	client := &Client{
		conn:        conn,
		send:        make(chan []byte, 256),
		workspaceID: workspaceID,
		userID:      userID,
	}
	hub.register <- client

	go client.writePump()
	go client.readPump(hub)
}

func (c *Client) readPump(hub *Hub) {
	defer func() {
		hub.unregister <- c
		c.conn.Close()
	}()
	c.conn.SetReadLimit(maxMessageSize)
	c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		c.conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})
	for {
		_, _, err := c.conn.ReadMessage()
		if err != nil {
			break
		}
	}
}

func (c *Client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.conn.Close()
	}()
	for {
		select {
		case message, ok := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, message); err != nil {
				return
			}
		case <-ticker.C:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

// BroadcastClick is called by the analytics ingestion pipeline after a click is processed
func BroadcastClick(hub *Hub, workspaceID string, event RealtimeEvent) {
	if event.Timestamp == "" {
		event.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if event.Referrer == "" {
		event.Referrer = event.Referer
	}
	if event.Referer == "" {
		event.Referer = event.Referrer
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return
	}
	hub.Broadcast(workspaceID, payload)
}
