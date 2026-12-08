package server

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/websocket"
)

func TestServerWebSocketRouteDoesNotRenderJSON(t *testing.T) {
	srv := New("test")
	srv.WebSocket("/ws", func(conn *websocket.Conn) {})
	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()
	address := strings.TrimPrefix(httpServer.URL, "http://")
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("GET /ws HTTP/1.1\r\nHost: " + address + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	request, _ := http.NewRequest(http.MethodGet, httpServer.URL+"/ws", nil)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status=%d", response.StatusCode)
	}
	if got := response.Header.Get("Content-Type"); strings.Contains(got, "json") {
		t.Fatalf("JSON response on upgraded connection: %q", got)
	}
}
