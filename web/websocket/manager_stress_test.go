package websocket

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestManagerConcurrentLifecycle(t *testing.T) {
	manager := NewManager()
	const clients = 32
	const iterations = 40

	pool := make([]*Client, clients)
	for index := range pool {
		pool[index] = &Client{ID: fmt.Sprintf("client-%d", index)}
	}

	start := make(chan struct{})
	var wait sync.WaitGroup
	for index := range pool {
		wait.Add(1)
		go func(client *Client, index int) {
			defer wait.Done()
			<-start
			for iteration := 0; iteration < iterations; iteration++ {
				manager.Register(client)
				manager.JoinRoom(fmt.Sprintf("room-%d", iteration%4), client.ID)
				manager.Broadcast(map[string]interface{}{"client": client.ID, "iteration": iteration})
				manager.BroadcastRoom(fmt.Sprintf("room-%d", iteration%4), map[string]interface{}{"iteration": iteration})
				_ = manager.ClientCount()
				_ = manager.RoomCount(fmt.Sprintf("room-%d", iteration%4))
				if iteration%2 == 0 {
					manager.LeaveRoom(fmt.Sprintf("room-%d", iteration%4), client.ID)
				}
				manager.Unregister(client)
			}
		}(pool[index], index)
	}
	close(start)
	wait.Wait()

	for _, client := range pool {
		manager.Unregister(client) // idempotent
	}
	if count := manager.ClientCount(); count != 0 {
		t.Fatalf("client count = %d, want 0", count)
	}
}

func TestManagerBroadcastDropsSlowClients(t *testing.T) {
	manager := NewManager()
	slow := &Client{ID: "slow", Send: make(chan []byte, 1)}
	fast := &Client{ID: "fast", Send: make(chan []byte, 4)}
	manager.Register(slow)
	manager.Register(fast)

	manager.Broadcast("first")
	manager.Broadcast("second")

	fastMessages := drainClient(fast)
	if len(fastMessages) != 2 || string(fastMessages[0]) != `"first"` || string(fastMessages[1]) != `"second"` {
		t.Fatalf("fast messages = %q", fastMessages)
	}
	slowMessages := drainClient(slow)
	if len(slowMessages) != 1 || string(slowMessages[0]) != `"first"` {
		t.Fatalf("slow client should have dropped the second message: %q", slowMessages)
	}

	// Removing the slow client must not panic or affect the remaining client.
	manager.Unregister(slow)
	manager.Broadcast("third")
	fastMessages = drainClient(fast)
	if len(fastMessages) != 1 || string(fastMessages[0]) != `"third"` {
		t.Fatalf("after unregister fast messages = %q", fastMessages)
	}
}

func TestManagerBroadcastBlockingWaitsForConsumer(t *testing.T) {
	manager := NewManager()
	client := &Client{ID: "blocking", Send: make(chan []byte)}
	manager.Register(client)

	done := make(chan struct{})
	go func() {
		manager.BroadcastBlocking("payload")
		close(done)
	}()

	select {
	case <-done:
		t.Fatal("BroadcastBlocking returned before a consumer received")
	case <-time.After(50 * time.Millisecond):
	}

	select {
	case message := <-client.Send:
		if string(message) != `"payload"` {
			t.Fatalf("message = %q", message)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked broadcast never delivered")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("BroadcastBlocking did not return after delivery")
	}
}

type gatedPayload struct {
	started chan struct{}
	release chan struct{}
}

func (p *gatedPayload) MarshalJSON() ([]byte, error) {
	close(p.started)
	<-p.release
	return []byte(`{}`), nil
}

func TestManagerUnregisterInterruptsBlockedBroadcast(t *testing.T) {
	manager := NewManager()
	client := &Client{ID: "slow", Send: make(chan []byte)}
	manager.Register(client)

	payload := &gatedPayload{started: make(chan struct{}), release: make(chan struct{})}
	broadcastDone := make(chan struct{})
	go func() {
		manager.BroadcastBlocking(payload)
		close(broadcastDone)
	}()

	select {
	case <-payload.started:
	case <-time.After(2 * time.Second):
		t.Fatal("broadcast never started marshaling")
	}

	unregisterDone := make(chan struct{})
	go func() {
		manager.Unregister(client)
		close(unregisterDone)
	}()

	// The broadcast holds no manager lock while marshaling or delivering. Once
	// release closes, Unregister must be able to close done and interrupt the
	// blocked send instead of deadlocking behind the manager lock.
	close(payload.release)

	select {
	case <-broadcastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("broadcast remained blocked during unregister")
	}
	select {
	case <-unregisterDone:
	case <-time.After(2 * time.Second):
		t.Fatal("unregister blocked behind broadcast")
	}
	if count := manager.ClientCount(); count != 0 {
		t.Fatalf("client count = %d, want 0", count)
	}
}

func TestManagerRegisterAfterUnregisterUsesFreshChannel(t *testing.T) {
	manager := NewManager()
	client := &Client{ID: "reused"}
	manager.Register(client)
	firstChannel := client.Send
	manager.Unregister(client)
	manager.Unregister(client)

	manager.Register(client)
	if client.Send == firstChannel {
		t.Fatal("re-registered client still uses the closed Send channel")
	}
	manager.Broadcast("after-reconnect")
	select {
	case message := <-client.Send:
		if string(message) != `"after-reconnect"` {
			t.Fatalf("message = %q", message)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("re-registered client did not receive broadcast")
	}
}

func drainClient(client *Client) [][]byte {
	messages := make([][]byte, 0)
	for {
		select {
		case message, ok := <-client.Send:
			if !ok {
				return messages
			}
			messages = append(messages, message)
		default:
			return messages
		}
	}
}
