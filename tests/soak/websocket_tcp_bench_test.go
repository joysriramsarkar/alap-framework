package soak

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/server"
	"github.com/joysriramsarkar/alap-framework/web/websocket"
)

const (
	wsOpText  byte = 0x1
	wsOpClose byte = 0x8
	wsOpPing  byte = 0x9
	wsOpPong  byte = 0xA
)

// wsClient is a minimal RFC 6455 client used only by these benchmarks. It
// performs a real upgrade handshake over TCP and then writes masked frames and
// reads unmasked server frames. The repository does not ship a client package,
// so this keeps the soak suite self-contained.
type wsClient struct {
	conn   net.Conn
	reader *bufio.Reader
}

var wsTestKey = base64.StdEncoding.EncodeToString([]byte("soak-test-key16!"))

func dialWS(serverURL string) (*wsClient, error) {
	parsed, err := url.Parse(serverURL)
	if err != nil {
		return nil, err
	}
	address := parsed.Host
	path := parsed.RequestURI()
	if path == "" {
		path = "/"
	}
	conn, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	request := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + address + "\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: websocket\r\n" +
		"Sec-WebSocket-Key: " + wsTestKey + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		_ = conn.Close()
		return nil, err
	}

	reader := bufio.NewReader(conn)
	headersRequest, _ := http.NewRequest(http.MethodGet, serverURL, nil)
	response, err := http.ReadResponse(reader, headersRequest)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("handshake status = %d, want 101", response.StatusCode)
	}
	if !strings.EqualFold(response.Header.Get("Upgrade"), "websocket") {
		_ = conn.Close()
		return nil, fmt.Errorf("handshake Upgrade = %q", response.Header.Get("Upgrade"))
	}
	return &wsClient{conn: conn, reader: reader}, nil
}

func (c *wsClient) close() {
	_ = c.conn.SetDeadline(time.Now().Add(time.Second))
	_ = writeClientFrame(c.conn, wsOpClose, []byte{0x03, 0xe8}) // 1000 normal closure
	_ = c.conn.Close()
}

func writeAllConn(conn net.Conn, payload []byte) error {
	for len(payload) > 0 {
		written, err := conn.Write(payload)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		payload = payload[written:]
	}
	return nil
}

func writeClientFrame(conn net.Conn, opcode byte, payload []byte) error {
	mask := [4]byte{0x12, 0x34, 0x56, 0x78}
	length := len(payload)
	var header [14]byte
	header[0] = 0x80 | opcode
	headerLen := 2
	switch {
	case length < 126:
		header[1] = 0x80 | byte(length)
	case length <= 65535:
		header[1] = 0x80 | 126
		binary.BigEndian.PutUint16(header[2:4], uint16(length))
		headerLen = 4
	default:
		header[1] = 0x80 | 127
		binary.BigEndian.PutUint64(header[2:10], uint64(length))
		headerLen = 10
	}
	copy(header[headerLen:headerLen+4], mask[:])
	headerLen += 4

	frame := make([]byte, headerLen+length)
	copy(frame, header[:headerLen])
	for i := range payload {
		frame[headerLen+i] = payload[i] ^ mask[i%4]
	}
	return writeAllConn(conn, frame)
}

func (c *wsClient) readFrame() (byte, []byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(c.reader, header[:]); err != nil {
		return 0, nil, err
	}
	opcode := header[0] & 0x0f
	masked := header[1]&0x80 != 0
	length := uint64(header[1] & 0x7f)
	switch length {
	case 126:
		var extended [2]byte
		if _, err := io.ReadFull(c.reader, extended[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(extended[:]))
	case 127:
		var extended [8]byte
		if _, err := io.ReadFull(c.reader, extended[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(extended[:])
	}
	if length > 1<<20 {
		return 0, nil, fmt.Errorf("server frame too large: %d", length)
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.reader, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(c.reader, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return opcode, payload, nil
}

func (c *wsClient) echo(payload []byte) error {
	if err := c.conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if err := writeClientFrame(c.conn, wsOpText, payload); err != nil {
		return err
	}
	opcode, echoed, err := c.readFrame()
	if err != nil {
		return err
	}
	if opcode != wsOpText {
		return fmt.Errorf("echo opcode = %#x, want text", opcode)
	}
	if !bytes.Equal(echoed, payload) {
		return fmt.Errorf("echo mismatch: got %q want %q", echoed, payload)
	}
	return nil
}

func newSoakWSServer(tb testing.TB) (*httptest.Server, string) {
	tb.Helper()
	srv := server.New("soak-ws")
	srv.WebSocket("/ws", func(conn *websocket.Conn) {
		for {
			messageType, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(messageType, payload); err != nil {
				return
			}
		}
	})
	ts := httptest.NewServer(srv)
	tb.Cleanup(ts.Close)
	return ts, ts.URL + "/ws"
}

func dialSoakWS(tb testing.TB, wsURL string) *wsClient {
	tb.Helper()
	client, err := dialWS(wsURL)
	if err != nil {
		tb.Fatalf("dial websocket: %v", err)
	}
	tb.Cleanup(func() { client.close() })
	return client
}

// BenchmarkWebSocketEcho1Client measures one echo round trip over a real TCP
// connection created by httptest.NewServer and upgraded by websocket.Upgrade.
func BenchmarkWebSocketEcho1Client(b *testing.B) {
	_, wsURL := newSoakWSServer(b)
	client := dialSoakWS(b, wsURL)
	payload := []byte(`{"kind":"echo","seq":1}`)
	if err := client.echo(payload); err != nil {
		b.Fatal(err)
	}

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := client.echo(payload); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "msg/s")
}

// BenchmarkWebSocketEcho8Clients drives eight pre-dialed clients concurrently.
// b.N is the total message count, split across clients, so ns/op still describes
// one echo round trip and msg/s describes aggregate loopback throughput.
func BenchmarkWebSocketEcho8Clients(b *testing.B) {
	const clients = 8
	_, wsURL := newSoakWSServer(b)
	pool := make([]*wsClient, clients)
	for i := range pool {
		pool[i] = dialSoakWS(b, wsURL)
	}
	payload := []byte(`{"kind":"echo","seq":1}`)
	for _, client := range pool {
		if err := client.echo(payload); err != nil {
			b.Fatal(err)
		}
	}

	perClient := b.N / clients
	remainder := b.N % clients
	errCh := make(chan error, clients)
	b.ReportAllocs()
	b.ResetTimer()
	var wg sync.WaitGroup
	for i, client := range pool {
		count := perClient
		if i < remainder {
			count++
		}
		wg.Add(1)
		go func(c *wsClient, messages int) {
			defer wg.Done()
			for j := 0; j < messages; j++ {
				if err := c.echo(payload); err != nil {
					errCh <- err
					return
				}
			}
			errCh <- nil
		}(client, count)
	}
	wg.Wait()
	b.StopTimer()
	close(errCh)
	for err := range errCh {
		if err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "msg/s")
}

// BenchmarkWebSocketHandshake measures a full TCP connect plus RFC 6455
// upgrade on every iteration, with a server handler that closes immediately.
func BenchmarkWebSocketHandshake(b *testing.B) {
	_, wsURL := newSoakWSServer(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		client, err := dialWS(wsURL)
		if err != nil {
			b.Fatal(err)
		}
		_ = client.conn.Close()
	}
	b.StopTimer()
}

// BenchmarkWebSocketPingPong measures a control-frame round trip. The server's
// ReadMessage answers ping frames automatically while waiting for data.
func BenchmarkWebSocketPingPong(b *testing.B) {
	_, wsURL := newSoakWSServer(b)
	client := dialSoakWS(b, wsURL)
	payload := []byte("soak-ping")
	sendPing := func() error {
		if err := client.conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		if err := writeClientFrame(client.conn, wsOpPing, payload); err != nil {
			return err
		}
		opcode, pong, err := client.readFrame()
		if err != nil {
			return err
		}
		if opcode != wsOpPong {
			return fmt.Errorf("opcode = %#x, want pong", opcode)
		}
		if !bytes.Equal(pong, payload) {
			return errors.New("pong payload mismatch")
		}
		return nil
	}
	if err := sendPing(); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := sendPing(); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "msg/s")
}

// TestSoakWebSocket100ConcurrentEchoClients opens 100 real websocket
// connections at once, exchanges a few messages per client and requires every
// echo to match. The client count is fixed and each connection has a deadline,
// so the test cannot grow an unbounded number of goroutines or hang forever.
func TestSoakWebSocket100ConcurrentEchoClients(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 100-client websocket echo soak under -short")
	}

	const clients = 100
	const messagesPerClient = 3

	_, wsURL := newSoakWSServer(t)
	var wg sync.WaitGroup
	errCh := make(chan error, clients)
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(clientID int) {
			defer wg.Done()
			client, err := dialWS(wsURL)
			if err != nil {
				errCh <- fmt.Errorf("client %d dial: %w", clientID, err)
				return
			}
			defer client.close()
			for seq := 0; seq < messagesPerClient; seq++ {
				payload := []byte(fmt.Sprintf(`{"client":%d,"seq":%d}`, clientID, seq))
				if err := client.echo(payload); err != nil {
					errCh <- fmt.Errorf("client %d message %d: %w", clientID, seq, err)
					return
				}
			}
			errCh <- nil
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Error(err)
		}
	}
}
