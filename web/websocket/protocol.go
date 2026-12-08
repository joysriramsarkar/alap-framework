package websocket

import (
	"bufio"
	"bytes"
	"compress/flate"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const websocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const (
	MessageText   MessageType = 1
	MessageBinary MessageType = 2
)

const (
	CloseNormalClosure       = 1000
	CloseGoingAway           = 1001
	CloseProtocolError       = 1002
	CloseUnsupportedData     = 1003
	CloseNoStatusReceived    = 1005
	CloseAbnormalClosure     = 1006
	CloseInvalidFramePayload = 1007
	ClosePolicyViolation     = 1008
	CloseMessageTooBig       = 1009
	CloseMandatoryExtension  = 1010
	CloseInternalServerErr   = 1011
)

const (
	opcodeContinuation byte = 0x0
	opcodeText         byte = 0x1
	opcodeBinary       byte = 0x2
	opcodeClose        byte = 0x8
	opcodePing         byte = 0x9
	opcodePong         byte = 0xA
)

var ErrClosed = errors.New("websocket: connection closed")

type MessageType int

type Conn struct {
	netConn net.Conn
	reader  *bufio.Reader

	writeMu sync.Mutex
	closed  bool

	closeOnce sync.Once
	closeErr  error

	maxMessageSize    int64
	subprotocol       string
	perMessageDeflate bool

	lastPong atomic.Int64
}

type Options struct {
	CheckOrigin    func(req *http.Request) bool
	Subprotocols   []string
	MaxMessageSize int64
	ResponseHeader http.Header

	// PerMessageDeflate negotiates RFC 7692 permessage-deflate with
	// server_no_context_takeover + client_no_context_takeover. Each message uses
	// an independent DEFLATE stream; no dictionary context is retained.
	PerMessageDeflate bool
}

// Upgrade performs an RFC 6455 server handshake and returns a full-duplex
// connection. Client frames must be masked; server frames are sent unmasked.
// Concurrent writes are safe; concurrent reads are not. StartReadPump provides a
// single read pump for concurrent consumers.
func Upgrade(w http.ResponseWriter, req *http.Request, options ...Options) (*Conn, error) {
	var opts Options
	if len(options) > 0 {
		opts = options[0]
	}
	if req == nil {
		return nil, errors.New("websocket: nil request")
	}
	if req.Method != http.MethodGet {
		return nil, errors.New("websocket: request method must be GET")
	}
	if !headerContainsToken(req.Header.Get("Connection"), "upgrade") {
		return nil, errors.New("websocket: missing Connection: upgrade")
	}
	if !headerContainsToken(req.Header.Get("Upgrade"), "websocket") {
		return nil, errors.New("websocket: missing Upgrade: websocket")
	}
	if req.Header.Get("Sec-WebSocket-Version") != "13" {
		return nil, errors.New("websocket: unsupported version")
	}
	key := req.Header.Get("Sec-WebSocket-Key")
	decodedKey, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(decodedKey) != 16 {
		return nil, errors.New("websocket: invalid Sec-WebSocket-Key")
	}
	if !originAllowed(req, opts.CheckOrigin) {
		return nil, errors.New("websocket: origin not allowed")
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("websocket: response writer does not support hijacking")
	}
	networkConn, readWriter, err := hijacker.Hijack()
	if err != nil {
		return nil, fmt.Errorf("websocket: hijack: %w", err)
	}
	_ = networkConn.SetDeadline(time.Time{})

	selectedProtocol := ""
	if len(opts.Subprotocols) > 0 {
		requested := headerValues(req.Header.Get("Sec-WebSocket-Protocol"))
		for _, supported := range opts.Subprotocols {
			for _, candidate := range requested {
				if supported == strings.TrimSpace(candidate) {
					selectedProtocol = supported
					break
				}
			}
			if selectedProtocol != "" {
				break
			}
		}
	}

	accept := websocketAccept(key)
	var response strings.Builder
	response.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	response.WriteString("Upgrade: websocket\r\n")
	response.WriteString("Connection: Upgrade\r\n")
	response.WriteString("Sec-WebSocket-Accept: ")
	response.WriteString(accept)
	response.WriteString("\r\n")
	if selectedProtocol != "" {
		response.WriteString("Sec-WebSocket-Protocol: ")
		response.WriteString(selectedProtocol)
		response.WriteString("\r\n")
	}
	perMessageDeflate := opts.PerMessageDeflate && clientOffersPerMessageDeflate(req.Header.Get("Sec-WebSocket-Extensions"))
	if perMessageDeflate {
		response.WriteString("Sec-WebSocket-Extensions: permessage-deflate; server_no_context_takeover; client_no_context_takeover\r\n")
	}
	for key, values := range opts.ResponseHeader {
		if isHopByHopHandshakeHeader(key) {
			continue
		}
		for _, value := range values {
			response.WriteString(key)
			response.WriteString(": ")
			response.WriteString(sanitizeHeaderValue(value))
			response.WriteString("\r\n")
		}
	}
	response.WriteString("\r\n")
	if _, err := readWriter.Writer.WriteString(response.String()); err != nil {
		_ = networkConn.Close()
		return nil, err
	}
	if err := readWriter.Writer.Flush(); err != nil {
		_ = networkConn.Close()
		return nil, err
	}

	maxMessageSize := opts.MaxMessageSize
	if maxMessageSize == 0 {
		maxMessageSize = 4 << 20
	}
	return &Conn{netConn: networkConn, reader: readWriter.Reader, maxMessageSize: maxMessageSize, subprotocol: selectedProtocol, perMessageDeflate: perMessageDeflate}, nil
}

func websocketAccept(key string) string {
	digest := sha1.Sum([]byte(key + websocketGUID))
	return base64.StdEncoding.EncodeToString(digest[:])
}
func headerContainsToken(header, token string) bool {
	for _, value := range headerValues(header) {
		if strings.EqualFold(strings.TrimSpace(value), token) {
			return true
		}
	}
	return false
}
func headerValues(header string) []string {
	if header == "" {
		return nil
	}
	return strings.Split(header, ",")
}
func sanitizeHeaderValue(value string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(value)
}
func isHopByHopHandshakeHeader(key string) bool {
	switch strings.ToLower(key) {
	case "upgrade", "connection", "sec-websocket-accept", "sec-websocket-protocol", "sec-websocket-extensions":
		return true
	}
	return false
}

func clientOffersPerMessageDeflate(header string) bool {
	for _, extension := range strings.Split(header, ",") {
		fields := strings.Split(extension, ";")
		if len(fields) > 0 && strings.EqualFold(strings.TrimSpace(fields[0]), "permessage-deflate") {
			return true
		}
	}
	return false
}

func originAllowed(req *http.Request, check func(req *http.Request) bool) bool {
	if check != nil {
		return check(req)
	}
	origin := req.Header.Get("Origin")
	if origin == "" {
		return true
	}
	originURL, err := url.Parse(origin)
	if err != nil || originURL.Host == "" {
		return false
	}
	return strings.EqualFold(originURL.Host, req.Host)
}

func (c *Conn) Subprotocol() string      { return c.subprotocol }
func (c *Conn) SetReadLimit(limit int64) { c.maxMessageSize = limit }
func (c *Conn) RemoteAddr() net.Addr     { return c.netConn.RemoteAddr() }
func (c *Conn) LocalAddr() net.Addr      { return c.netConn.LocalAddr() }

func (c *Conn) ReadMessage() (MessageType, []byte, error) {
	var messageType MessageType
	var message []byte
	fragmented := false
	compressed := false
	for {
		frame, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		if frame.opcode == opcodeContinuation || frame.opcode == opcodeText || frame.opcode == opcodeBinary {
			if int64(len(message))+int64(len(frame.payload)) > c.messageLimit() {
				_ = c.CloseWithMessage(CloseMessageTooBig, "message too big")
				return 0, nil, errors.New("websocket: message too big")
			}
		}
		switch frame.opcode {
		case opcodePing:
			if err := c.writeFrame(opcodePong, frame.payload); err != nil {
				return 0, nil, err
			}
		case opcodePong:
			c.lastPong.Store(time.Now().UnixNano())
		case opcodeClose:
			_ = c.shutdown(append([]byte(nil), frame.payload...))
			return 0, nil, io.EOF
		case opcodeText, opcodeBinary:
			if fragmented {
				_ = c.CloseWithMessage(CloseProtocolError, "new message before continuation")
				return 0, nil, errors.New("websocket: expected continuation")
			}
			if frame.opcode == opcodeText {
				messageType = MessageText
			} else {
				messageType = MessageBinary
			}
			message = append(message[:0], frame.payload...)
			compressed = frame.rsv1
			if frame.fin {
				return c.finalizeMessage(messageType, message, compressed)
			}
			fragmented = true
		case opcodeContinuation:
			if !fragmented {
				_ = c.CloseWithMessage(CloseProtocolError, "unexpected continuation")
				return 0, nil, errors.New("websocket: unexpected continuation")
			}
			if frame.rsv1 {
				_ = c.CloseWithMessage(CloseProtocolError, "RSV1 on continuation")
				return 0, nil, errors.New("websocket: RSV1 on continuation")
			}
			message = append(message, frame.payload...)
			if frame.fin {
				return c.finalizeMessage(messageType, message, compressed)
			}
		default:
			_ = c.CloseWithMessage(CloseProtocolError, "unknown opcode")
			return 0, nil, errors.New("websocket: unknown opcode")
		}
	}
}

func (c *Conn) finalizeMessage(messageType MessageType, message []byte, compressed bool) (MessageType, []byte, error) {
	if compressed {
		decoded, err := inflateMessage(message, c.messageLimit())
		if err != nil {
			_ = c.CloseWithMessage(CloseMessageTooBig, "message too big")
			return 0, nil, err
		}
		message = decoded
	}
	if c.messageLimit() >= 0 && int64(len(message)) > c.messageLimit() {
		_ = c.CloseWithMessage(CloseMessageTooBig, "message too big")
		return 0, nil, errors.New("websocket: message too big")
	}
	if messageType == MessageText && !utf8.Valid(message) {
		_ = c.CloseWithMessage(CloseInvalidFramePayload, "invalid UTF-8")
		return 0, nil, errors.New("websocket: invalid UTF-8")
	}
	return messageType, message, nil
}

func inflateMessage(payload []byte, maxSize int64) ([]byte, error) {
	// RFC 7692 removes an empty DEFLATE block's 4-byte sync tail. Restore it
	// before reading raw DEFLATE. A per-message reader creates no context
	// takeover dictionary; no_context_takeover was negotiated in both directions.
	compressed := append([]byte(nil), payload...)
	compressed = append(compressed, 0x00, 0x00, 0xff, 0xff)
	reader := flate.NewReader(bytes.NewReader(compressed))
	defer reader.Close()
	var output []byte
	buffer := make([]byte, 32*1024)
	for {
		read, err := reader.Read(buffer)
		if read > 0 {
			output = append(output, buffer[:read]...)
			if maxSize >= 0 && int64(len(output)) > maxSize {
				return nil, errors.New("websocket: inflated message too big")
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("websocket: invalid permessage-deflate payload: %w", err)
		}
	}
	return output, nil
}

func compressMessage(payload []byte) ([]byte, error) {
	var buffer bytes.Buffer
	writer, err := flate.NewWriter(&buffer, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(payload); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	output := buffer.Bytes()
	if len(output) >= 4 && bytes.Equal(output[len(output)-4:], []byte{0x00, 0x00, 0xff, 0xff}) {
		output = output[:len(output)-4]
	}
	return append([]byte(nil), output...), nil
}

func (c *Conn) messageLimit() int64 {
	if c.maxMessageSize < 0 {
		return 1<<63 - 1
	}
	if c.maxMessageSize == 0 {
		return 4 << 20
	}
	return c.maxMessageSize
}

type wireFrame struct {
	fin     bool
	rsv1    bool
	opcode  byte
	payload []byte
}

func (c *Conn) readFrame() (wireFrame, error) {
	var header [2]byte
	if _, err := io.ReadFull(c.reader, header[:]); err != nil {
		return wireFrame{}, err
	}
	fin := header[0]&0x80 != 0
	rsv1 := header[0]&0x40 != 0
	if header[0]&0x30 != 0 {
		return wireFrame{}, protocolViolation(c, "reserved bits set")
	}
	if rsv1 {
		opcodeProbe := header[0] & 0x0f
		if !c.perMessageDeflate {
			return wireFrame{}, protocolViolation(c, "RSV1 without permessage-deflate")
		}
		if opcodeProbe != opcodeText && opcodeProbe != opcodeBinary {
			return wireFrame{}, protocolViolation(c, "RSV1 on non-data frame")
		}
	}
	opcode := header[0] & 0x0f
	masked := header[1]&0x80 != 0
	if !masked {
		return wireFrame{}, protocolViolation(c, "client frame is not masked")
	}
	payloadLength := uint64(header[1] & 0x7f)
	if payloadLength == 126 {
		var extended [2]byte
		if _, err := io.ReadFull(c.reader, extended[:]); err != nil {
			return wireFrame{}, err
		}
		payloadLength = uint64(binary.BigEndian.Uint16(extended[:]))
	} else if payloadLength == 127 {
		var extended [8]byte
		if _, err := io.ReadFull(c.reader, extended[:]); err != nil {
			return wireFrame{}, err
		}
		payloadLength = binary.BigEndian.Uint64(extended[:])
		if payloadLength&(uint64(1)<<63) != 0 {
			return wireFrame{}, protocolViolation(c, "invalid payload length")
		}
	}
	control := opcode&0x8 != 0
	if control {
		if !fin {
			return wireFrame{}, protocolViolation(c, "fragmented control frame")
		}
		if payloadLength > 125 {
			return wireFrame{}, protocolViolation(c, "oversized control frame")
		}
	}
	if !control {
		if limit := uint64(c.messageLimit()); payloadLength > limit {
			_ = c.CloseWithMessage(CloseMessageTooBig, "message too big")
			return wireFrame{}, errors.New("websocket: message too big")
		}
	}
	if payloadLength > uint64(^uint(0)>>1) {
		return wireFrame{}, protocolViolation(c, "payload too large")
	}
	var mask [4]byte
	if _, err := io.ReadFull(c.reader, mask[:]); err != nil {
		return wireFrame{}, err
	}
	payload := make([]byte, int(payloadLength))
	if _, err := io.ReadFull(c.reader, payload); err != nil {
		return wireFrame{}, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return wireFrame{fin: fin, rsv1: rsv1, opcode: opcode, payload: payload}, nil
}

func protocolViolation(c *Conn, message string) error {
	_ = c.CloseWithMessage(CloseProtocolError, message)
	return errors.New("websocket: " + message)
}

func (c *Conn) WriteMessage(messageType MessageType, payload []byte) error {
	return c.writeMessage(messageType, payload, 0)
}
func (c *Conn) WriteMessageWithTimeout(messageType MessageType, payload []byte, timeout time.Duration) error {
	return c.writeMessage(messageType, payload, timeout)
}

func (c *Conn) writeMessage(messageType MessageType, payload []byte, timeout time.Duration) error {
	var opcode byte
	if messageType == MessageBinary {
		opcode = opcodeBinary
	} else if messageType == MessageText {
		opcode = opcodeText
		if !utf8.Valid(payload) {
			return errors.New("websocket: invalid UTF-8")
		}
	} else {
		return errors.New("websocket: invalid message type")
	}
	rsv1 := false
	if c.perMessageDeflate && len(payload) > 0 {
		compressed, err := compressMessage(payload)
		if err != nil {
			return err
		}
		payload = compressed
		rsv1 = true
	}
	if timeout <= 0 {
		return c.writeFrameRSV1(opcode, payload, rsv1)
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if err := c.netConn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	defer c.netConn.SetWriteDeadline(time.Time{})
	return writeAll(c.netConn, buildFrame(opcode, payload, rsv1))
}

func (c *Conn) WriteText(text string) error      { return c.WriteMessage(MessageText, []byte(text)) }
func (c *Conn) WriteBinary(payload []byte) error { return c.WriteMessage(MessageBinary, payload) }
func (c *Conn) WriteJSON(value interface{}) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.WriteText(string(payload))
}
func (c *Conn) ReadJSON(target interface{}) error {
	messageType, payload, err := c.ReadMessage()
	if err != nil {
		return err
	}
	if messageType != MessageText && messageType != MessageBinary {
		return errors.New("websocket: expected data message")
	}
	if err := json.Unmarshal(payload, target); err != nil {
		return err
	}
	return nil
}

// StartKeepAlive periodically sends ping and closes after timeout without a
// pong. Ping replies are observed while reading. stop terminates keepalive; it
// does not close the connection. A non-positive interval selects 30 seconds;
// a non-positive timeout disables pong-timeout checks.
func (c *Conn) StartKeepAlive(interval, timeout time.Duration) (stop func()) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	c.lastPong.Store(time.Now().UnixNano())
	stopped := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if timeout > 0 {
					lastPong := time.Unix(0, c.lastPong.Load())
					if !lastPong.IsZero() && time.Since(lastPong) > timeout {
						_ = c.CloseWithMessage(CloseGoingAway, "ping timeout")
						return
					}
				}
				_ = c.Ping(nil)
			case <-stopped:
				return
			}
		}
	}()
	return func() { once.Do(func() { close(stopped) }) }
}

// ConnMessage is one complete data message received by StartReadPump.
type ConnMessage struct {
	Type MessageType
	Data []byte
}

// StartReadPump uses one reader goroutine and fans complete messages out to
// consumers, allowing concurrent consumers without concurrent reads on Conn.
// The returned channel applies backpressure when buffered capacity is full.
// It closes on disconnect/protocol error. Do not call ReadMessage concurrently
// while a read pump is active. Producers control drop policy separately.
func (c *Conn) StartReadPump(buffer int) <-chan ConnMessage {
	if buffer < 0 {
		buffer = 0
	}
	output := make(chan ConnMessage, buffer)
	go func() {
		defer close(output)
		for {
			messageType, payload, err := c.ReadMessage()
			if err != nil {
				return
			}
			output <- ConnMessage{Type: messageType, Data: payload}
		}
	}()
	return output
}

// StartReadPumpDrop is StartReadPump with non-blocking delivery. A full output
// buffer drops the newest message instead of applying read backpressure; slow
// clients cannot indefinitely block protocol processing.
func (c *Conn) StartReadPumpDrop(buffer int) <-chan ConnMessage {
	if buffer < 1 {
		buffer = 1
	}
	output := make(chan ConnMessage, buffer)
	go func() {
		defer close(output)
		for {
			messageType, payload, err := c.ReadMessage()
			if err != nil {
				return
			}
			select {
			case output <- ConnMessage{Type: messageType, Data: payload}:
			default:
			}
		}
	}()
	return output
}

func (c *Conn) Ping(payload []byte) error {
	if len(payload) > 125 {
		return errors.New("websocket: ping payload too large")
	}
	return c.writeFrame(opcodePing, payload)
}
func (c *Conn) Pong(payload []byte) error {
	if len(payload) > 125 {
		return errors.New("websocket: pong payload too large")
	}
	return c.writeFrame(opcodePong, payload)
}

func (c *Conn) writeFrame(opcode byte, payload []byte) error {
	return c.writeFrameRSV1(opcode, payload, false)
}

func (c *Conn) writeFrameRSV1(opcode byte, payload []byte, rsv1 bool) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if (opcode == opcodePing || opcode == opcodePong || opcode == opcodeClose) && len(payload) > 125 {
		return errors.New("websocket: control payload too large")
	}
	return writeAll(c.netConn, buildFrame(opcode, payload, rsv1))
}

func buildFrame(opcode byte, payload []byte, rsv1 bool) []byte {
	payloadLength := len(payload)
	headerSize := 2
	if payloadLength >= 126 && payloadLength <= 65535 {
		headerSize += 2
	} else if payloadLength > 65535 {
		headerSize += 8
	}
	frame := make([]byte, headerSize+payloadLength)
	frame[0] = 0x80 | opcode
	if rsv1 {
		frame[0] |= 0x40
	}
	if payloadLength < 126 {
		frame[1] = byte(payloadLength)
		copy(frame[2:], payload)
	} else if payloadLength <= 65535 {
		frame[1] = 126
		binary.BigEndian.PutUint16(frame[2:4], uint16(payloadLength))
		copy(frame[4:], payload)
	} else {
		frame[1] = 127
		binary.BigEndian.PutUint64(frame[2:10], uint64(payloadLength))
		copy(frame[10:], payload)
	}
	return frame
}

func writeAll(conn net.Conn, payload []byte) error {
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

func (c *Conn) Close() error { return c.CloseWithMessage(CloseNormalClosure, "") }
func (c *Conn) CloseWithMessage(code int, reason string) error {
	if code == 0 {
		code = CloseNormalClosure
	}
	if !validCloseCode(code) {
		return errors.New("websocket: invalid close code")
	}
	if len(reason) > 123 {
		return errors.New("websocket: close reason too long")
	}
	if !utf8.ValidString(reason) {
		return errors.New("websocket: invalid close reason")
	}
	payload := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(payload[:2], uint16(code))
	copy(payload[2:], reason)
	return c.shutdown(payload)
}

func validCloseCode(code int) bool {
	if code >= 1000 && code <= 1003 {
		return true
	}
	if code >= 1007 && code <= 1011 {
		return true
	}
	if code >= 3000 && code <= 4999 {
		return true
	}
	return false
}

func (c *Conn) shutdown(payload []byte) error {
	c.closeOnce.Do(func() {
		c.closeErr = c.writeFrame(opcodeClose, payload)
		if c.closeErr == ErrClosed {
			c.closeErr = nil
		}
		_ = c.netConn.Close()
		c.writeMu.Lock()
		c.closed = true
		c.writeMu.Unlock()
	})
	return c.closeErr
}
