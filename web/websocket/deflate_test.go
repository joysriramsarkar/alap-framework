package websocket

import (
	"bufio"
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPerMessageDeflateServerReceivesCompressedMessage(t *testing.T) {
	payload := []byte(strings.Repeat("compress me ", 100))
	received := make(chan string, 1)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := Upgrade(w, req, Options{CheckOrigin: func(*http.Request) bool { return true }, PerMessageDeflate: true})
		if err != nil {
			return
		}
		defer conn.Close()
		messageType, data, err := conn.ReadMessage()
		if err == nil && messageType == MessageText {
			received <- string(data)
		}
	}))
	defer httpServer.Close()
	address := strings.TrimPrefix(httpServer.URL, "http://")
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: " + address + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Extensions: permessage-deflate; client_no_context_takeover\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	request, _ := http.NewRequest(http.MethodGet, httpServer.URL, nil)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		t.Fatal(err)
	}
	if got := response.Header.Get("Sec-WebSocket-Extensions"); !strings.Contains(got, "permessage-deflate") {
		t.Fatalf("extension=%q", got)
	}
	compressed, _ := compressMessage(payload)
	frame := maskedFrame(opcodeText, compressed, true)
	frame[0] |= 0x40
	if _, err := conn.Write(frame); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-received:
		if got != string(payload) {
			t.Fatalf("received len=%d want=%d", len(got), len(payload))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
	}
}

func TestPerMessageDeflateRoundTripAndNegotiationParsing(t *testing.T) {
	payload := []byte(strings.Repeat("NilLang Alap ", 100))
	compressed, err := compressMessage(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(compressed) >= len(payload) {
		t.Fatalf("compressed=%d original=%d", len(compressed), len(payload))
	}
	restored, err := inflateMessage(compressed, int64(len(payload)+1))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(restored, payload) {
		t.Fatalf("round trip mismatch %d %d", len(restored), len(payload))
	}
	if _, err := inflateMessage(compressed, 10); err == nil {
		t.Fatal("inflated size limit not enforced")
	}
	if !clientOffersPerMessageDeflate("foo; bar=1, permessage-deflate; server_max_window_bits=10") {
		t.Fatal("offer not detected")
	}
	if clientOffersPerMessageDeflate("x-permessage-deflate") {
		t.Fatal("wrong extension detected")
	}
}
