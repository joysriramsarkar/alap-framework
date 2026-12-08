package soak

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/websocket"
)

func registerBufferedClients(tb testing.TB, manager *websocket.Manager, count, buffer int) []*websocket.Client {
	tb.Helper()
	clients := make([]*websocket.Client, count)
	for i := range clients {
		clients[i] = &websocket.Client{
			ID:   fmt.Sprintf("client-%03d", i),
			Send: make(chan []byte, buffer),
		}
		manager.Register(clients[i])
	}
	return clients
}

// drainClients starts one consumer per client and returns a function that
// waits for all consumers to exit. Consumers exit when Unregister closes the
// Send channel, so the wait is bounded by channel closure, not by a sleep.
func drainClients(tb testing.TB, clients []*websocket.Client) (wait func()) {
	tb.Helper()
	var wg sync.WaitGroup
	wg.Add(len(clients))
	for _, client := range clients {
		go func(c *websocket.Client) {
			defer wg.Done()
			for range c.Send {
			}
		}(client)
	}
	return func() {
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			tb.Fatalf("websocket consumers did not exit after Unregister")
		}
	}
}

func cleanupClients(tb testing.TB, manager *websocket.Manager, clients []*websocket.Client, wait func()) {
	tb.Helper()
	for _, client := range clients {
		manager.Unregister(client)
	}
	if wait != nil {
		wait()
	}
}

func TestSoakWebSocketBroadcast100Clients(t *testing.T) {
	manager := websocket.NewManager()
	clients := registerBufferedClients(t, manager, 100, 1)
	defer cleanupClients(t, manager, clients, nil)

	manager.Broadcast(map[string]string{"kind": "soak"})

	for _, client := range clients {
		select {
		case message, ok := <-client.Send:
			if !ok {
				t.Fatalf("client %s Send channel closed during broadcast", client.ID)
			}
			if len(message) == 0 {
				t.Fatalf("client %s received an empty payload", client.ID)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("client %s did not receive the broadcast", client.ID)
		}
	}
}

func TestSoakWebSocketBroadcastBlockingWithConsumers(t *testing.T) {
	const clientCount = 16
	const messages = 50

	manager := websocket.NewManager()
	clients := registerBufferedClients(t, manager, clientCount, 4)

	received := make([]int, clientCount)
	var wg sync.WaitGroup
	wg.Add(clientCount)
	for i, client := range clients {
		go func(index int, c *websocket.Client) {
			defer wg.Done()
			for range c.Send {
				received[index]++
			}
		}(i, client)
	}

	for i := 0; i < messages; i++ {
		manager.BroadcastBlocking(map[string]int{"seq": i})
	}

	cleanupClients(t, manager, clients, nil)
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("blocking consumers did not exit")
	}

	for i, got := range received {
		if got != messages {
			t.Fatalf("client %d received %d messages, want %d", i, got, messages)
		}
	}
}

func TestSoakWebSocketJoinLeaveChurnInvariant(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping websocket room churn loop under -short")
	}

	const clientCount = 32
	const rounds = 50

	manager := websocket.NewManager()
	clients := registerBufferedClients(t, manager, clientCount, 1)
	defer cleanupClients(t, manager, clients, nil)

	for round := 0; round < rounds; round++ {
		room := fmt.Sprintf("room-%d", round%4)
		for _, client := range clients {
			manager.JoinRoom(room, client.ID)
		}
		if got := manager.RoomCount(room); got != clientCount {
			t.Fatalf("round %d room count = %d, want %d", round, got, clientCount)
		}
		for _, client := range clients {
			manager.LeaveRoom(room, client.ID)
		}
		if got := manager.RoomCount(room); got != 0 {
			t.Fatalf("round %d room count after leave = %d, want 0", round, got)
		}
	}
	if got := manager.ClientCount(); got != clientCount {
		t.Fatalf("client count = %d, want %d", got, clientCount)
	}
}

// BenchmarkManagerBroadcast100Clients measures fan-out with active consumers,
// so most sends land in a buffer instead of being dropped. It includes the
// one-time JSON marshal and the client snapshot, but not real socket I/O.
func BenchmarkManagerBroadcast100Clients(b *testing.B) {
	manager := websocket.NewManager()
	clients := registerBufferedClients(b, manager, 100, 64)
	wait := drainClients(b, clients)
	b.Cleanup(func() { cleanupClients(b, manager, clients, wait) })

	payload := map[string]string{"kind": "tick", "value": "benchmark"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		manager.Broadcast(payload)
	}
	b.StopTimer()
}

// BenchmarkManagerBroadcast100ClientsSlow primes one-slot buffers so every
// measured Broadcast takes the documented slow-client drop path. This keeps the
// benchmark deterministic and CPU-bound: no consumer goroutines are involved.
func BenchmarkManagerBroadcast100ClientsSlow(b *testing.B) {
	manager := websocket.NewManager()
	clients := registerBufferedClients(b, manager, 100, 1)
	b.Cleanup(func() { cleanupClients(b, manager, clients, nil) })

	payload := map[string]string{"kind": "tick", "value": "benchmark"}
	manager.Broadcast(payload) // fill the single slot on every client

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		manager.Broadcast(payload)
	}
	b.StopTimer()
}

// BenchmarkManagerBroadcastBlocking100Clients measures delivery with
// backpressure: active consumers keep enough room that the blocking send
// completes, but a full buffer hands control to the consumer.
func BenchmarkManagerBroadcastBlocking100Clients(b *testing.B) {
	manager := websocket.NewManager()
	clients := registerBufferedClients(b, manager, 100, 64)
	wait := drainClients(b, clients)
	b.Cleanup(func() { cleanupClients(b, manager, clients, wait) })

	payload := map[string]string{"kind": "tick", "value": "benchmark"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		manager.BroadcastBlocking(payload)
	}
	b.StopTimer()
}

// BenchmarkManagerRoomJoinLeaveChurn measures the per-operation cost of
// repeatedly moving 100 registered clients into and out of a room.
func BenchmarkManagerRoomJoinLeaveChurn(b *testing.B) {
	manager := websocket.NewManager()
	clients := registerBufferedClients(b, manager, 100, 1)
	b.Cleanup(func() { cleanupClients(b, manager, clients, nil) })

	rooms := [4]string{"room-0", "room-1", "room-2", "room-3"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		room := rooms[i%len(rooms)]
		for _, client := range clients {
			manager.JoinRoom(room, client.ID)
		}
		for _, client := range clients {
			manager.LeaveRoom(room, client.ID)
		}
	}
	b.StopTimer()
}
