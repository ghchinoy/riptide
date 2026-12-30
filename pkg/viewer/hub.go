package viewer

import (
	"fmt"
	"sync"

	"github.com/gorilla/websocket"
)

// sessionsListStreamID is the reserved Hub channel for clients subscribed to
// global session list updates (/api/v1/sessions/stream).
const sessionsListStreamID = "__sessions__"

type Client struct {
	hub       *Hub
	sessionID string
	conn      *websocket.Conn
	send      chan []byte
}

type Hub struct {
	// Registered clients mapped by session ID (or sessionsListStreamID).
	clients    map[string]map[*Client]bool
	clientsMu  sync.RWMutex
	Broadcast  chan BroadcastMessage
	register   chan *Client
	unregister chan *Client
}

type BroadcastMessage struct {
	SessionID string
	Payload   []byte
}

func NewHub() *Hub {
	return &Hub{
		Broadcast:  make(chan BroadcastMessage, 64),
		register:   make(chan *Client),
		unregister: make(chan *Client),
		clients:    make(map[string]map[*Client]bool),
	}
}

// ActiveSessionIDs returns a snapshot of channel IDs that currently have at
// least one connected WebSocket client.
func (h *Hub) ActiveSessionIDs() []string {
	h.clientsMu.RLock()
	defer h.clientsMu.RUnlock()
	if len(h.clients) == 0 {
		return nil
	}
	ids := make([]string, 0, len(h.clients))
	for id, set := range h.clients {
		if len(set) > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.clientsMu.Lock()
			if h.clients[client.sessionID] == nil {
				h.clients[client.sessionID] = make(map[*Client]bool)
			}
			h.clients[client.sessionID][client] = true
			h.clientsMu.Unlock()
			fmt.Printf("WebSocket client connected to session %s\n", client.sessionID)

		case client := <-h.unregister:
			h.clientsMu.Lock()
			if clients, ok := h.clients[client.sessionID]; ok {
				if _, ok := clients[client]; ok {
					delete(clients, client)
					close(client.send)
					if len(clients) == 0 {
						delete(h.clients, client.sessionID)
					}
				}
			}
			h.clientsMu.Unlock()
			fmt.Printf("WebSocket client disconnected from session %s\n", client.sessionID)

		case message := <-h.Broadcast:
			var dead []*Client
			h.clientsMu.RLock()
			if clients, ok := h.clients[message.SessionID]; ok {
				for client := range clients {
					select {
					case client.send <- message.Payload:
					default:
						dead = append(dead, client)
					}
				}
			}
			h.clientsMu.RUnlock()

			if len(dead) > 0 {
				h.clientsMu.Lock()
				if clients, ok := h.clients[message.SessionID]; ok {
					for _, client := range dead {
						if _, exists := clients[client]; exists {
							close(client.send)
							delete(clients, client)
						}
					}
					if len(clients) == 0 {
						delete(h.clients, message.SessionID)
					}
				}
				h.clientsMu.Unlock()
			}
		}
	}
}

// writePump pumps messages from the hub to the websocket connection.
func (c *Client) writePump() {
	defer func() {
		c.hub.unregister <- c
		_ = c.conn.Close()
	}()
	for {
		message, ok := <-c.send
		if !ok {
			// The hub closed the channel.
			_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
			return
		}

		w, err := c.conn.NextWriter(websocket.TextMessage)
		if err != nil {
			return
		}
		_, _ = w.Write(message)

		if err := w.Close(); err != nil {
			return
		}
	}
}
