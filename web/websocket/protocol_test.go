package websocket

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebsocketAcceptRFC6455Vector(t *testing.T) {
	if got, want := websocketAccept("dGhlIHNhbXBsZSBub25jZQ=="), "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="; got != want {
		t.Fatalf("accept=%q want %q", got, want)
	}
}

func TestUpgradeEchoAndPingPong(t *testing.T) {
	serverDone := make(chan error, 1)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := Upgrade(w, req, Options{CheckOrigin: func(*http.Request) bool { return true }, Subprotocols: []string{"nilang", "json"}})
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()
		messageType, payload, err := conn.ReadMessage()
		if err != nil {
			serverDone <- err
			return
		}
		if messageType != MessageText || string(payload) != "hello" {
			serverDone <- &testError{message: "unexpected message"}
			return
		}
		if err := conn.WriteText("hello"); err != nil {
			serverDone <- err
			return
		}
		serverDone <- nil
	}))
	defer httpServer.Close()

	address := strings.TrimPrefix(httpServer.URL, "http://")
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(conn)
	request, _ := http.NewRequest(http.MethodGet, httpServer.URL, nil)
	request.Host = address
	if _, err := conn.Write([]byte("GET /ws HTTP/1.1\r\nHost: " + address + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: nilang, json\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status=%d", response.StatusCode)
	}
	if got := response.Header.Get("Sec-WebSocket-Accept"); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("accept=%q", got)
	}
	if got := response.Header.Get("Sec-WebSocket-Protocol"); got != "nilang" {
		t.Fatalf("protocol=%q", got)
	}

	// A valid ping can interleave with application data; the server answers it
	// before returning the next complete data message.
	if _, err := conn.Write(maskedFrame(opcodePing, []byte("x"), true)); err != nil {
		t.Fatal(err)
	}
	pong, err := readServerFrame(reader)
	if err != nil {
		t.Fatal(err)
	}
	if pong.opcode != opcodePong || string(pong.payload) != "x" {
		t.Fatalf("pong=%+v", pong)
	}
	if _, err := conn.Write(maskedFrame(opcodeText, []byte("hello"), true)); err != nil {
		t.Fatal(err)
	}
	echo, err := readServerFrame(reader)
	if err != nil {
		t.Fatal(err)
	}
	if echo.opcode != opcodeText || string(echo.payload) != "hello" {
		t.Fatalf("echo=%+v", echo)
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
}

func TestFragmentedTextAndBinary(t *testing.T) {
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := Upgrade(w, req, Options{CheckOrigin: func(*http.Request) bool { return true }})
		if err != nil {
			return
		}
		defer conn.Close()
		messageType, payload, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if messageType == MessageText {
			_ = conn.WriteText(string(payload))
		} else {
			_ = conn.WriteBinary(payload)
		}
	}))
	defer httpServer.Close()
	address := strings.TrimPrefix(httpServer.URL, "http://")
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: " + address + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n"))
	request, _ := http.NewRequest(http.MethodGet, httpServer.URL, nil)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status=%d", response.StatusCode)
	}
	if _, err := conn.Write(maskedFrame(opcodeText, []byte("hel"), false)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(maskedFrame(opcodeContinuation, []byte("lo"), true)); err != nil {
		t.Fatal(err)
	}
	echo, err := readServerFrame(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(echo.payload) != "hello" || echo.opcode != opcodeText {
		t.Fatalf("echo=%+v", echo)
	}
}

type testError struct{ message string }

func (e *testError) Error() string { return e.message }

func maskedFrame(opcode byte, payload []byte, fin bool) []byte {
	mask := []byte{1, 2, 3, 4}
	first := byte(0)
	if fin {
		first = 0x80
	}
	first |= opcode
	var output []byte
	if len(payload) < 126 {
		output = make([]byte, 2+4+len(payload))
		output[1] = 0x80 | byte(len(payload))
		copy(output[2:], mask)
		for i := range payload {
			output[6+i] = payload[i] ^ mask[i%4]
		}
	} else {
		output = make([]byte, 4+4+len(payload))
		output[1] = 0x80 | 126
		binary.BigEndian.PutUint16(output[2:4], uint16(len(payload)))
		copy(output[4:], mask)
		for i := range payload {
			output[8+i] = payload[i] ^ mask[i%4]
		}
	}
	output[0] = first
	return output
}

func readServerFrame(reader *bufio.Reader) (wireFrame, error) {
	var header [2]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return wireFrame{}, err
	}
	// This test reads only short frames emitted by the server.
	fin := header[0]&0x80 != 0
	opcode := header[0] & 0x0f
	length := int(header[1] & 0x7f)
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(reader, payload); err != nil {
			return wireFrame{}, err
		}
	}
	return wireFrame{fin: fin, opcode: opcode, payload: payload}, nil
}
