package websocket

import (
	"encoding/json"
	"sync"
	"sync/atomic"
)

const defaultClientSendBuffer = 16

// Client is one managed connection. Send is intentionally exported for
// compatibility with application read/write loops; Manager serializes sends and
// closes against it so a broadcast cannot race with Unregister.
type Client struct {
	ID   string
	Send chan []byte

	// sendMu guards use of Send: senders hold the read lock, while Register and
	// closeSend hold the write lock when replacing or closing the channel.
	sendMu sync.RWMutex
	// stateMu guards the done channel and doneClosed. Closing done releases
	// blocking senders before sendMu is acquired to close Send, which prevents
	// both send-on-closed-channel panics and a slow client deadlocking Unregister.
	stateMu    sync.Mutex
	closed     atomic.Bool
	done       chan struct{}
	doneClosed bool
}

type Manager struct {
	clients map[string]*Client
	rooms   map[string]map[string]*Client
	mu      sync.RWMutex
}

func NewManager() *Manager {
	return &Manager{clients: make(map[string]*Client), rooms: make(map[string]map[string]*Client)}
}

// Register adds c to the manager. A client that was previously unregistered has
// its Send channel replaced, because Unregister closes the old channel.
func (m *Manager) Register(c *Client) {
	if c == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c.ensureOpen()
	if m.clients == nil {
		m.clients = make(map[string]*Client)
	}
	m.clients[c.ID] = c
}

func (m *Manager) Unregister(c *Client) {
	if c == nil {
		return
	}
	m.mu.Lock()
	if current, ok := m.clients[c.ID]; ok && current == c {
		delete(m.clients, c.ID)
	}
	for room, clients := range m.rooms {
		if current, ok := clients[c.ID]; ok && current == c {
			delete(clients, c.ID)
			if len(clients) == 0 {
				delete(m.rooms, room)
			}
		}
	}
	m.mu.Unlock()

	// Do this outside the manager lock. Closing done releases a BroadcastBlocking
	// sender so it can finish; then sendMu protects close(Send).
	c.closeSend()
}

func (m *Manager) Broadcast(payload interface{}) {
	m.deliver(m.snapshotClients(), payload, false)
}
func (m *Manager) BroadcastRoom(room string, payload interface{}) {
	m.deliver(m.snapshotRoom(room), payload, false)
}
func (m *Manager) RoomBroadcast(room string, payload interface{}) { m.BroadcastRoom(room, payload) }

// BroadcastBlocking preserves delivery by allowing full client buffers to apply
// backpressure. Broadcast and BroadcastRoom intentionally drop slow clients.
// Unregister interrupts a blocked broadcast, so a slow client can be removed
// without waiting for its consumer.
func (m *Manager) BroadcastBlocking(payload interface{}) {
	m.deliver(m.snapshotClients(), payload, true)
}
func (m *Manager) BroadcastRoomBlocking(room string, payload interface{}) {
	m.deliver(m.snapshotRoom(room), payload, true)
}

func (m *Manager) snapshotClients() []*Client {
	m.mu.RLock()
	defer m.mu.RUnlock()
	clients := make([]*Client, 0, len(m.clients))
	for _, client := range m.clients {
		clients = append(clients, client)
	}
	return clients
}

func (m *Manager) snapshotRoom(room string) []*Client {
	m.mu.RLock()
	defer m.mu.RUnlock()
	clients := make([]*Client, 0, len(m.rooms[room]))
	for _, client := range m.rooms[room] {
		clients = append(clients, client)
	}
	return clients
}

// deliver marshals once and then sends without holding the manager lock. The
// client lifecycle lock protects Send and permits Unregister to interrupt a
// blocking delivery.
func (m *Manager) deliver(recipients []*Client, payload interface{}, blocking bool) {
	if len(recipients) == 0 {
		return
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	for _, client := range recipients {
		if client == nil {
			continue
		}
		client.deliver(encoded, blocking)
	}
}

func (c *Client) ensureOpen() {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.Send != nil && !c.closed.Load() {
		// A caller-provided Send channel is preserved, but the cancellation
		// channel must exist so closeSend can interrupt a blocking delivery.
		c.stateMu.Lock()
		if c.done == nil || c.doneClosed {
			c.done = make(chan struct{})
			c.doneClosed = false
		}
		c.stateMu.Unlock()
		return
	}
	c.stateMu.Lock()
	c.Send = make(chan []byte, defaultClientSendBuffer)
	c.done = make(chan struct{})
	c.doneClosed = false
	c.stateMu.Unlock()
	c.closed.Store(false)
}

func (c *Client) deliver(encoded []byte, blocking bool) {
	c.sendMu.RLock()
	defer c.sendMu.RUnlock()
	if c.closed.Load() || c.Send == nil {
		return
	}
	if !blocking {
		select {
		case c.Send <- encoded:
		default: /* slow clients are not allowed to block the room */
		}
		return
	}
	c.stateMu.Lock()
	done := c.done
	c.stateMu.Unlock()
	select {
	case c.Send <- encoded:
	case <-done:
	}
}

func (c *Client) closeSend() {
	if !c.closed.CompareAndSwap(false, true) {
		// Another Unregister already closed this generation. Never close Send
		// twice, even if the client was registered again in between.
		c.signalDone()
		return
	}
	// Capture this generation's channel before waiting for senders. A concurrent
	// Register may install a fresh channel while closeSend is blocked; closing
	// the captured (old) channel leaves the new registration usable.
	c.stateMu.Lock()
	send := c.Send
	if c.done != nil && !c.doneClosed {
		close(c.done)
		c.doneClosed = true
	}
	c.stateMu.Unlock()
	c.sendMu.Lock()
	if send != nil {
		close(send)
	}
	c.sendMu.Unlock()
}

func (c *Client) signalDone() {
	c.stateMu.Lock()
	if c.done != nil && !c.doneClosed {
		close(c.done)
		c.doneClosed = true
	}
	c.stateMu.Unlock()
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
