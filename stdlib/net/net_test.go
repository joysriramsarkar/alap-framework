package net

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGetSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		io.WriteString(w, "hello from server")
	}))
	defer srv.Close()

	body, err := Get(srv.URL)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if body != "hello from server" {
		t.Errorf("body = %q, want %q", body, "hello from server")
	}
}

func TestPostSuccess(t *testing.T) {
	var gotContentType, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		gotContentType = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, "created")
	}))
	defer srv.Close()

	body, err := Post(srv.URL, "application/json", `{"a":1}`)
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if body != "created" {
		t.Errorf("body = %q, want %q", body, "created")
	}
	if gotContentType != "application/json" {
		t.Errorf("content type = %q, want application/json", gotContentType)
	}
	if gotBody != `{"a":1}` {
		t.Errorf("request body = %q, want %q", gotBody, `{"a":1}`)
	}
}

func TestFetchSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if got := r.Header.Get("X-Token"); got != "secret" {
			t.Errorf("X-Token = %q, want secret", got)
		}
		w.Header().Set("X-Reply", "yes")
		io.WriteString(w, "fetched")
	}))
	defer srv.Close()

	resp, err := Fetch(http.MethodGet, srv.URL, map[string]string{"X-Token": "secret"}, "")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, want 200", resp.StatusCode)
	}
	if !resp.OK {
		t.Errorf("OK = false, want true")
	}
	if resp.Body != "fetched" {
		t.Errorf("Body = %q, want fetched", resp.Body)
	}
	if got := resp.Headers["X-Reply"]; got != "yes" {
		t.Errorf("response header X-Reply = %q, want yes", got)
	}
}

func TestFetchNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer srv.Close()

	resp, err := Fetch(http.MethodGet, srv.URL, nil, "")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("StatusCode = %d, want 404", resp.StatusCode)
	}
	if resp.OK {
		t.Errorf("OK = true for 404, want false")
	}
	if !strings.Contains(resp.Body, "nope") {
		t.Errorf("Body = %q, want it to contain nope", resp.Body)
	}
}

func TestFetchPostBody(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		io.WriteString(w, "ok")
	}))
	defer srv.Close()

	resp, err := Fetch(http.MethodPost, srv.URL, nil, "payload")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if gotBody != "payload" {
		t.Errorf("request body = %q, want payload", gotBody)
	}
	if resp.Body != "ok" {
		t.Errorf("response body = %q, want ok", resp.Body)
	}
}

func TestGetErrorOnInvalidURL(t *testing.T) {
	_, err := Get("http://%zz")
	if err == nil {
		t.Fatalf("Get on invalid URL succeeded, want error")
	}
	if !strings.Contains(err.Error(), "net.get error") {
		t.Errorf("error = %v, want net.get error context", err)
	}
}

func TestPostErrorOnInvalidURL(t *testing.T) {
	_, err := Post("http://%zz", "text/plain", "x")
	if err == nil {
		t.Fatalf("Post on invalid URL succeeded, want error")
	}
	if !strings.Contains(err.Error(), "net.post error") {
		t.Errorf("error = %v, want net.post error context", err)
	}
}

func TestFetchErrorOnInvalidMethod(t *testing.T) {
	_, err := Fetch("BAD METHOD", "http://example.invalid", nil, "")
	if err == nil {
		t.Fatalf("Fetch with invalid method succeeded, want error")
	}
	if !strings.Contains(err.Error(), "net.fetch request error") {
		t.Errorf("error = %v, want net.fetch request error context", err)
	}
}

func TestFetchErrorOnInvalidURL(t *testing.T) {
	_, err := Fetch(http.MethodGet, "http://%zz", nil, "")
	if err == nil {
		t.Fatalf("Fetch on invalid URL succeeded, want error")
	}
	if !strings.Contains(err.Error(), "net.fetch request error") {
		t.Errorf("error = %v, want net.fetch request error context", err)
	}
}
