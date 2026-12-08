package sse

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Event is one Server-Sent Events message. Name maps to the SSE event field,
// ID to id, Retry to retry milliseconds, Comment to a comment line, and Data to
// JSON data. Use EmitText for plain multi-line text rather than JSON strings.
type Event struct {
	ID      string
	Name    string
	Data    interface{}
	Retry   int
	Comment string
}

type Stream struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

func NewStream(w http.ResponseWriter) (*Stream, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, fmt.Errorf("flusher not supported")
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	return &Stream{w: w, flusher: flusher}, nil
}

// Emit emits a named event whose payload is JSON.
func (s *Stream) Emit(event string, data interface{}) error {
	return s.EmitEvent(Event{Name: event, Data: data})
}

func (s *Stream) EmitEvent(event Event) error { return s.emit(event) }

// EmitWithTimeout applies a per-event write deadline using
// http.ResponseController. The deadline is reset afterwards. It does not drop
// data; a timeout returns an error to the producer.
func (s *Stream) EmitWithTimeout(event Event, timeout time.Duration) error {
	if timeout <= 0 {
		return s.EmitEvent(event)
	}
	controller := http.NewResponseController(s.w)
	if err := controller.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	err := s.EmitEvent(event)
	_ = controller.SetWriteDeadline(time.Time{})
	return err
}

// EmitText emits a named event with plain UTF-8 text. CRLF, CR and LF are
// correctly represented as multiple SSE data fields.
func (s *Stream) EmitText(event, data string) error {
	if event != "" {
		if err := validateSingleLine("event", event); err != nil {
			return err
		}
	}
	return s.emitText(event, data)
}

func (s *Stream) emitText(eventName, data string) error {
	var output strings.Builder
	if eventName != "" {
		output.WriteString("event: ")
		output.WriteString(eventName)
		output.WriteByte('\n')
	}
	for _, line := range splitLines(data) {
		output.WriteString("data: ")
		output.WriteString(line)
		output.WriteByte('\n')
	}
	output.WriteByte('\n')
	if _, err := io.WriteString(s.w, output.String()); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}

func (s *Stream) emit(event Event) error {
	if event.Name != "" {
		if err := validateSingleLine("event", event.Name); err != nil {
			return err
		}
	}
	if event.ID != "" {
		if err := validateSingleLine("id", event.ID); err != nil {
			return err
		}
		if strings.ContainsRune(event.ID, '\x00') {
			return fmt.Errorf("id contains NUL")
		}
	}
	if event.Retry < 0 {
		return fmt.Errorf("retry must not be negative")
	}

	var output strings.Builder
	if event.Comment != "" {
		for _, line := range splitLines(event.Comment) {
			output.WriteString(": ")
			output.WriteString(line)
			output.WriteByte('\n')
		}
	}
	if event.ID != "" {
		output.WriteString("id: ")
		output.WriteString(event.ID)
		output.WriteByte('\n')
	}
	if event.Name != "" {
		output.WriteString("event: ")
		output.WriteString(event.Name)
		output.WriteByte('\n')
	}
	if event.Retry > 0 {
		output.WriteString("retry: ")
		output.WriteString(strconv.Itoa(event.Retry))
		output.WriteByte('\n')
	}

	encoded, err := json.Marshal(event.Data)
	if err != nil {
		return err
	}
	dataLines := splitLines(string(encoded))
	for _, line := range dataLines {
		output.WriteString("data: ")
		output.WriteString(line)
		output.WriteByte('\n')
	}
	output.WriteByte('\n')
	if _, err := io.WriteString(s.w, output.String()); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}

func splitLines(value string) []string {
	if value == "" {
		return []string{""}
	}
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	return strings.Split(value, "\n")
}
func validateSingleLine(field, value string) error {
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("%s must not contain newlines", field)
	}
	return nil
}

func (s *Stream) Comment(comment string) error {
	var output strings.Builder
	for _, line := range splitLines(comment) {
		output.WriteString(": ")
		output.WriteString(line)
		output.WriteByte('\n')
	}
	output.WriteByte('\n')
	if _, err := io.WriteString(s.w, output.String()); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}
func (s *Stream) Retry(milliseconds int) error {
	if milliseconds < 0 {
		return fmt.Errorf("retry must not be negative")
	}
	if _, err := fmt.Fprintf(s.w, "retry: %d\n\n", milliseconds); err != nil {
		return err
	}
	s.flusher.Flush()
	return nil
}
func (s *Stream) Flush() { s.flusher.Flush() }

// Handler streams events from a channel until the channel closes or the request
// is cancelled. A final shutdown event is not injected; producers control event
// names and payloads explicitly.
// HandlerWithTimeout uses per-event write deadlines and stops on timeout.
func HandlerWithTimeout(events <-chan Event, timeout time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		stream, err := NewStream(w)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for {
			select {
			case event, ok := <-events:
				if !ok {
					return
				}
				if err := stream.EmitWithTimeout(event, timeout); err != nil {
					return
				}
			case <-req.Context().Done():
				return
			}
		}
	}
}

// HandlerWithDrop applies a per-event timeout and drops events that cannot be
// written in time instead of letting a slow client stall the shared source.
func HandlerWithDrop(events <-chan Event, timeout time.Duration) http.HandlerFunc {
	if timeout <= 0 {
		timeout = time.Second
	}
	return func(w http.ResponseWriter, req *http.Request) {
		stream, err := NewStream(w)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for {
			select {
			case event, ok := <-events:
				if !ok {
					return
				}
				if err := stream.EmitWithTimeout(event, timeout); err != nil {
					if req.Context().Err() != nil {
						return
					} /* drop slow event */
				}
			case <-req.Context().Done():
				return
			}
		}
	}
}

func Handler(events <-chan Event) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		stream, err := NewStream(w)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for {
			select {
			case event, ok := <-events:
				if !ok {
					return
				}
				if err := stream.EmitEvent(event); err != nil {
					return
				}
			case <-req.Context().Done():
				return
			}
		}
	}
}

// Producer streams events generated for one request. Returning stops the stream;
// returned errors are not converted into SSE error events after streaming has
// started.
func Producer(produce func(ctx context.Context, emit func(Event) error) error) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		stream, err := NewStream(w)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if produce == nil {
			return
		}
		if err := produce(req.Context(), stream.EmitEvent); err != nil && req.Context().Err() == nil {
			log.Printf("alap: SSE producer: %v", err)
		}
	}
}
