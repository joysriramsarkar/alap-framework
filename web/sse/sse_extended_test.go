package sse

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmitEventFieldsAndMultiLineText(t *testing.T) {
	recorder := httptest.NewRecorder()
	stream, err := NewStream(recorder)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.EmitEvent(Event{ID: "42", Name: "update", Retry: 1500, Comment: "hello\nworld", Data: map[string]int{"n": 1}}); err != nil {
		t.Fatal(err)
	}
	body := recorder.Body.String()
	for _, want := range []string{": hello\n: world", "id: 42", "event: update", "retry: 1500", `data: {"n":1}`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %q", want, body)
		}
	}
	if recorder.Header().Get("Content-Type") != "text/event-stream; charset=utf-8" {
		t.Fatalf("content type=%q", recorder.Header().Get("Content-Type"))
	}
	recorder = httptest.NewRecorder()
	stream, _ = NewStream(recorder)
	_ = stream.EmitText("message", "first\r\nsecond\rthird\nfourth")
	body = recorder.Body.String()
	for _, want := range []string{"data: first", "data: second", "data: third", "data: fourth"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in %q", want, body)
		}
	}
}

func TestRejectEventInjectionAndInvalidJSON(t *testing.T) {
	recorder := httptest.NewRecorder()
	stream, _ := NewStream(recorder)
	if err := stream.Emit("bad\nevent", nil); err == nil {
		t.Fatal("newline event name accepted")
	}
	if err := stream.EmitEvent(Event{ID: "bad\nid"}); err == nil {
		t.Fatal("newline id accepted")
	}
	if err := stream.Emit("bad", func() {}); err == nil {
		t.Fatal("unsupported JSON accepted")
	}
	if err := stream.Retry(-1); err == nil {
		t.Fatal("negative retry accepted")
	}
}
