package ws

import (
	"encoding/json"
	"sync"

	"github.com/gorilla/websocket"
)

// Client represents a connected WebSocket client
type Client struct {
	conn        *websocket.Conn
	send        chan []byte
	workspaceID string
	userID      string
}

// Hub maintains active clients and broadcasts messages
type Hub struct {
	mu         sync.RWMutex
	clients    map[string]map[*Client]bool // workspaceID → set of clients
	broadcast  chan BroadcastMessage
	register   chan *Client
	unregister chan *Client
}

type BroadcastMessage struct {
	WorkspaceID string
	Payload     []byte
}

func NewHub() *Hub {
	return &Hub{
		clients:    make(map[string]map[*Client]bool),
		broadcast:  make(chan BroadcastMessage, 256),
		register:   make(chan *Client),
		unregister: make(chan *Client),
	}
}

func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.mu.Lock()
			if h.clients[client.workspaceID] == nil {
				h.clients[client.workspaceID] = make(map[*Client]bool)
			}
			h.clients[client.workspaceID][client] = true
			h.mu.Unlock()

		case client := <-h.unregister:
			h.mu.Lock()
			if _, ok := h.clients[client.workspaceID][client]; ok {
				delete(h.clients[client.workspaceID], client)
				close(client.send)
			}
			h.mu.Unlock()

		case msg := <-h.broadcast:
			// Write lock: a slow client is closed and removed from the map below, and
			// a map write under RLock is a data race the moment anything else reads
			// h.clients concurrently.
			h.mu.Lock()
			for client := range h.clients[msg.WorkspaceID] {
				select {
				case client.send <- msg.Payload:
				default:
					close(client.send)
					delete(h.clients[msg.WorkspaceID], client)
				}
			}
			h.mu.Unlock()
		}
	}
}

// Broadcast sends a JSON payload to all clients in a workspace
func (h *Hub) Broadcast(workspaceID string, payload []byte) {
	h.broadcast <- BroadcastMessage{WorkspaceID: workspaceID, Payload: payload}
}

// BroadcastToWorkspace sends a JSON-serializable payload to all clients in a workspace
func (h *Hub) BroadcastToWorkspace(workspaceID string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.Broadcast(workspaceID, data)
}
