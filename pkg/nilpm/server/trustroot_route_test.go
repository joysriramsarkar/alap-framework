package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustRootRouteServesOperatorFile(t *testing.T) {
	root := t.TempDir()
	document := []byte(`{"formatVersion":1,"keys":[],"signatures":[]}`)
	path := filepath.Join(root, "trust-root.json")
	if err := os.WriteFile(path, document, 0o644); err != nil {
		t.Fatal(err)
	}

	server, err := NewServer(Config{Root: root})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()

	resp, err := http.Get(httpServer.URL + TrustRootRoute)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(document) {
		t.Fatalf("body = %q, want %q", body, document)
	}
	if resp.Header.Get("X-NilPM-Trust-Root") != "true" {
		t.Fatal("missing trust-root header")
	}
}

func TestTrustRootRouteMissingAndMethod(t *testing.T) {
	root := t.TempDir()
	server, err := NewServer(Config{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()

	resp, err := http.Get(httpServer.URL + TrustRootRoute)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing trust root status = %d, want 404", resp.StatusCode)
	}

	req, err := http.NewRequest(http.MethodPost, httpServer.URL+TrustRootRoute, strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); !strings.Contains(allow, "GET") {
		t.Fatalf("Allow = %q", allow)
	}
}
