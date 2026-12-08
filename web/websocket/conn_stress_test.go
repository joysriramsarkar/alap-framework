package websocket

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// memoryConn is an in-memory net.Conn. Reads come from a fixed frame script and
// writes are recorded, which makes Conn tests deterministic and non-networked.
type memoryConn struct {
	mu      sync.Mutex
	reader  *bytes.Reader
	written bytes.Buffer
	reads   atomic.Int64
}

func newMemoryConn(input []byte) *memoryConn {
	return &memoryConn{reader: bytes.NewReader(input)}
}

func (c *memoryConn) Read(buffer []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, err := c.reader.Read(buffer)
	c.reads.Add(int64(n))
	return n, err
}

func (c *memoryConn) Write(buffer []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.written.Write(buffer)
}

func (c *memoryConn) Bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.written.Bytes()...)
}

func (c *memoryConn) Close() error                     { return nil }
func (c *memoryConn) LocalAddr() net.Addr              { return memoryAddr("local") }
func (c *memoryConn) RemoteAddr() net.Addr             { return memoryAddr("remote") }
func (c *memoryConn) SetDeadline(time.Time) error      { return nil }
func (c *memoryConn) SetReadDeadline(time.Time) error  { return nil }
func (c *memoryConn) SetWriteDeadline(time.Time) error { return nil }

type memoryAddr string

func (a memoryAddr) Network() string { return "memory" }
func (a memoryAddr) String() string  { return string(a) }

func newServerConn(input []byte, maxMessageSize int64, deflate bool) (*Conn, *memoryConn) {
	underlying := newMemoryConn(input)
	conn := &Conn{
		netConn:           underlying,
		reader:            bufio.NewReader(underlying),
		maxMessageSize:    maxMessageSize,
		perMessageDeflate: deflate,
	}
	return conn, underlying
}

func parseServerFrames(data []byte) ([]wireFrame, error) {
	frames := make([]wireFrame, 0)
	for len(data) > 0 {
		if len(data) < 2 {
			return nil, errors.New("truncated frame header")
		}
		first, second := data[0], data[1]
		if second&0x80 != 0 {
			return nil, errors.New("server frame was masked")
		}
		frame := wireFrame{
			fin:    first&0x80 != 0,
			rsv1:   first&0x40 != 0,
			opcode: first & 0x0f,
		}
		offset := 2
		length := uint64(second & 0x7f)
		switch length {
		case 126:
			if len(data) < 4 {
				return nil, errors.New("truncated 16-bit length")
			}
			length = uint64(binary.BigEndian.Uint16(data[2:4]))
			offset = 4
		case 127:
			if len(data) < 10 {
				return nil, errors.New("truncated 64-bit length")
			}
			length = binary.BigEndian.Uint64(data[2:10])
			offset = 10
		}
		if length > uint64(len(data)-offset) {
			return nil, errors.New("truncated frame payload")
		}
		frame.payload = append([]byte(nil), data[offset:offset+int(length)]...)
		frames = append(frames, frame)
		data = data[offset+int(length):]
	}
	return frames, nil
}

func TestConcurrentWritersProduceIntactFrames(t *testing.T) {
	conn, underlying := newServerConn(nil, 0, false)

	const (
		writers          = 12
		messagesPerWrite = 40
		pingCount        = 25
	)
	var wait sync.WaitGroup
	errs := make(chan error, writers+1)

	for writer := 0; writer < writers; writer++ {
		wait.Add(1)
		go func(writer int) {
			defer wait.Done()
			for message := 0; message < messagesPerWrite; message++ {
				payload := fmt.Sprintf("w%02d-m%03d", writer, message)
				var err error
				if (writer+message)%2 == 0 {
					err = conn.WriteText(payload)
				} else {
					err = conn.WriteMessageWithTimeout(MessageText, []byte(payload), time.Second)
				}
				if err != nil {
					errs <- err
					return
				}
			}
		}(writer)
	}

	wait.Add(1)
	go func() {
		defer wait.Done()
		for index := 0; index < pingCount; index++ {
			if err := conn.Ping([]byte("p")); err != nil {
				errs <- err
				return
			}
		}
	}()

	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent write failed: %v", err)
	}

	frames, err := parseServerFrames(underlying.Bytes())
	if err != nil {
		t.Fatalf("frame stream corrupted: %v", err)
	}
	expected := make(map[string]bool, writers*messagesPerWrite)
	for writer := 0; writer < writers; writer++ {
		for message := 0; message < messagesPerWrite; message++ {
			expected[fmt.Sprintf("w%02d-m%03d", writer, message)] = false
		}
	}
	seenPings := 0
	for _, frame := range frames {
		switch frame.opcode {
		case opcodeText:
			if !frame.fin {
				t.Fatalf("fragmented server output: %+v", frame)
			}
			payload := string(frame.payload)
			delivered, ok := expected[payload]
			if !ok {
				t.Fatalf("unexpected or corrupted payload %q", payload)
			}
			if delivered {
				t.Fatalf("payload %q delivered twice", payload)
			}
			expected[payload] = true
		case opcodePing:
			if string(frame.payload) != "p" {
				t.Fatalf("ping payload = %q", frame.payload)
			}
			seenPings++
		default:
			t.Fatalf("unexpected opcode %d", frame.opcode)
		}
	}
	for payload, delivered := range expected {
		if !delivered {
			t.Fatalf("missing payload %q", payload)
		}
	}
	if seenPings != pingCount {
		t.Fatalf("pings = %d, want %d", seenPings, pingCount)
	}
}

func TestReadPumpAppliesBackpressureInsteadOfDropping(t *testing.T) {
	frames := make([]byte, 0)
	for index := 0; index < 3; index++ {
		frames = append(frames, maskedFrame(opcodeText, []byte(fmt.Sprintf("m%d", index)), true)...)
	}
	conn, _ := newServerConn(frames, 0, false)
	output := conn.StartReadPump(0)

	// Give the pump a bounded chance to misbehave (drop messages and close the
	// output) before a consumer exists. A blocking pump remains blocked here.
	<-time.After(50 * time.Millisecond)

	var received []string
	for message := range output {
		received = append(received, string(message.Data))
	}
	want := []string{"m0", "m1", "m2"}
	if len(received) != len(want) {
		t.Fatalf("received = %v, want %v", received, want)
	}
	for index := range want {
		if received[index] != want[index] {
			t.Fatalf("received = %v, want ordered %v", received, want)
		}
	}
}

func TestReadPumpDropPolicyDropsWhenFull(t *testing.T) {
	frames := make([]byte, 0)
	for index := 0; index < 6; index++ {
		frames = append(frames, maskedFrame(opcodeText, []byte(fmt.Sprintf("m%d", index)), true)...)
	}
	conn, _ := newServerConn(frames, 0, false)
	output := conn.StartReadPumpDrop(1)

	var received []string
	for message := range output {
		received = append(received, string(message.Data))
	}
	if len(received) == 0 {
		t.Fatal("drop pump delivered nothing")
	}
	if len(received) > 2 {
		t.Fatalf("drop pump delivered %d messages, buffer was 1", len(received))
	}
	if received[0] != "m0" {
		t.Fatalf("drop pump delivered %v; want the earliest message first", received)
	}
}

func TestReadMessageRejectsOversizedFrame(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 128)
	conn, _ := newServerConn(maskedFrame(opcodeText, payload, true), 32, false)

	_, _, err := conn.ReadMessage()
	if err == nil {
		t.Fatal("expected oversized frame to be rejected")
	}
	if !strings.Contains(err.Error(), "too big") {
		t.Fatalf("error = %v, want a size-limit error", err)
	}
}

func TestReadMessageRejectsCompressedMessageOverLimit(t *testing.T) {
	payload := bytes.Repeat([]byte("compressible "), 512)
	compressed, err := compressMessage(payload)
	if err != nil {
		t.Fatal(err)
	}
	frame := maskedFrame(opcodeText, compressed, true)
	frame[0] |= 0x40 // RSV1: permessage-deflate

	conn, _ := newServerConn(frame, 64, true)
	_, _, err = conn.ReadMessage()
	if err == nil {
		t.Fatal("expected inflated message over limit to be rejected")
	}
	if !strings.Contains(err.Error(), "too big") {
		t.Fatalf("error = %v, want a size-limit error", err)
	}
}

func TestReadMessageAcceptsMessageAtLimit(t *testing.T) {
	payload := []byte("1234567890")
	conn, _ := newServerConn(maskedFrame(opcodeText, payload, true), int64(len(payload)), false)

	messageType, received, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if messageType != MessageText || string(received) != string(payload) {
		t.Fatalf("message = %d %q", messageType, received)
	}
}
