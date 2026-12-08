package websocket

import (
	"encoding/json"
	"sync"
)

type Client struct {
	ID   string
	Send chan []byte

	closed bool
}

type Manager struct {
	clients map[string]*Client
	rooms   map[string]map[string]*Client
	mu      sync.RWMutex
}

func NewManager() *Manager {
	return &Manager{clients: make(map[string]*Client), rooms: make(map[string]map[string]*Client)}
}

func (m *Manager) Register(c *Client) {
	if c == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.Send == nil {
		c.Send = make(chan []byte, 16)
	}
	if m.clients == nil {
		m.clients = make(map[string]*Client)
	}
	c.closed = false
	m.clients[c.ID] = c
}

func (m *Manager) Unregister(c *Client) {
	if c == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, ok := m.clients[c.ID]; ok && current == c {
		delete(m.clients, c.ID)
	}
	for room, clients := range m.rooms {
		delete(clients, c.ID)
		if len(clients) == 0 {
			delete(m.rooms, room)
		}
	}
	if !c.closed && c.Send != nil {
		close(c.Send)
		c.closed = true
	}
}

func (m *Manager) Broadcast(payload interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deliverLocked(m.clients, payload)
}
func (m *Manager) BroadcastRoom(room string, payload interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deliverLocked(m.rooms[room], payload)
}
func (m *Manager) RoomBroadcast(room string, payload interface{}) { m.BroadcastRoom(room, payload) }

// BroadcastBlocking preserves delivery by allowing full client buffers to apply
// backpressure. Broadcast and BroadcastRoom intentionally drop slow clients.
func (m *Manager) BroadcastBlocking(payload interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deliverBlockingLocked(m.clients, payload)
}
func (m *Manager) BroadcastRoomBlocking(room string, payload interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deliverBlockingLocked(m.rooms[room], payload)
}

func (m *Manager) deliverLocked(recipients map[string]*Client, payload interface{}) {
	if len(recipients) == 0 {
		return
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	for _, client := range recipients {
		if client == nil || client.closed {
			continue
		}
		select {
		case client.Send <- encoded:
		default: /* slow clients are not allowed to block the room */
		}
	}
}

func (m *Manager) deliverBlockingLocked(recipients map[string]*Client, payload interface{}) {
	if len(recipients) == 0 {
		return
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	for _, client := range recipients {
		if client == nil || client.closed {
			continue
		}
		client.Send <- encoded
	}
}

func (m *Manager) JoinRoom(room, clientID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rooms == nil {
		m.rooms = make(map[string]map[string]*Client)
	}
	client, ok := m.clients[clientID]
	if !ok {
		return
	}
	if m.rooms[room] == nil {
		m.rooms[room] = make(map[string]*Client)
	}
	m.rooms[room][clientID] = client
}
func (m *Manager) LeaveRoom(room, clientID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if clients := m.rooms[room]; clients != nil {
		delete(clients, clientID)
		if len(clients) == 0 {
			delete(m.rooms, room)
		}
	}
}
func (m *Manager) RoomCount(room string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.rooms[room])
}
func (m *Manager) ClientCount() int { m.mu.RLock(); defer m.mu.RUnlock(); return len(m.clients) }
