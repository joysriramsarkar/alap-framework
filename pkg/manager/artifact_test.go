package manager

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestHTTPRegistryDownloadSuccess(t *testing.T) {
	payload := bytes.Repeat([]byte("nilpm-artifact-"), 64)
	sum := sha256.Sum256(payload)
	expected := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])

	var gotPath string
	var gotUserAgent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotUserAgent = r.UserAgent()
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	reg := NewHTTPRegistry(server.Client())
	reg.MaxBytes = int64(len(payload)) + 1

	var buf bytes.Buffer
	artifact := Artifact{
		Name:      "demo",
		Version:   "1.0.0",
		Resolved:  server.URL + "/pkg/demo-1.0.0.tar.gz",
		Integrity: expected,
	}
	computed, err := reg.Download(context.Background(), artifact, &buf)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), payload) {
		t.Fatalf("downloaded %d bytes, want %d", buf.Len(), len(payload))
	}
	if computed.String() != expected {
		t.Fatalf("computed integrity = %q, want %q", computed.String(), expected)
	}
	if gotPath != "/pkg/demo-1.0.0.tar.gz" {
		t.Fatalf("server path = %q", gotPath)
	}
	if !strings.Contains(gotUserAgent, "nilpm") {
		t.Fatalf("user agent = %q", gotUserAgent)
	}
}

func TestHTTPRegistryHashMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "tampered bytes")
	}))
	defer server.Close()

	reg := NewHTTPRegistry(server.Client())
	artifact := Artifact{
		URL:       server.URL,
		Integrity: SHA256Integrity([]byte("expected bytes")).String(),
	}

	var buf bytes.Buffer
	_, err := reg.Download(context.Background(), artifact, &buf)
	if !errors.Is(err, ErrIntegrityMismatch) {
		t.Fatalf("Download error = %v, want ErrIntegrityMismatch", err)
	}
}

func TestHTTPRegistryHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer server.Close()

	reg := NewHTTPRegistry(server.Client())
	_, err := reg.Download(context.Background(), Artifact{URL: server.URL}, io.Discard)
	if !errors.Is(err, ErrHTTPStatus) {
		t.Fatalf("Download error = %v, want ErrHTTPStatus", err)
	}
}

func TestHTTPRegistryOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 100))
	}))
	defer server.Close()

	reg := NewHTTPRegistry(server.Client())
	reg.MaxBytes = 10

	_, err := reg.Download(context.Background(), Artifact{URL: server.URL}, io.Discard)
	if !errors.Is(err, ErrArtifactTooLarge) {
		t.Fatalf("Download error = %v, want ErrArtifactTooLarge", err)
	}
}

func TestHTTPRegistryRedirectLimit(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	defer server.Close()

	reg := NewHTTPRegistry(server.Client())
	reg.MaxRedirects = 3

	_, err := reg.Download(context.Background(), Artifact{URL: server.URL + "/start"}, io.Discard)
	if !errors.Is(err, ErrTooManyRedirects) {
		t.Fatalf("Download error = %v, want ErrTooManyRedirects", err)
	}
	if hits.Load() == 0 {
		t.Fatal("server received no requests")
	}
}

func TestHTTPRegistryContextCancellation(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-started
		cancel()
	}()

	reg := NewHTTPRegistry(server.Client())
	_, err := reg.Download(ctx, Artifact{URL: server.URL}, io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Download error = %v, want context.Canceled", err)
	}
}

func TestHTTPRegistryInvalidURL(t *testing.T) {
	reg := NewHTTPRegistry()
	cases := []string{
		"",
		"/relative/path",
		"ftp://example.com/artifact.tar.gz",
		"http://",
		"https://user:pass@example.com/artifact.tar.gz",
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			_, err := reg.Download(context.Background(), Artifact{URL: raw}, io.Discard)
			if !errors.Is(err, ErrInvalidArtifactURL) {
				t.Fatalf("Download(%q) error = %v, want ErrInvalidArtifactURL", raw, err)
			}
		})
	}
}

func TestHTTPRegistryNilWriter(t *testing.T) {
	reg := NewHTTPRegistry()
	_, err := reg.Download(context.Background(), Artifact{URL: "http://example.invalid/x"}, nil)
	if !errors.Is(err, ErrNilWriter) {
		t.Fatalf("Download error = %v, want ErrNilWriter", err)
	}
}

func TestHTTPRegistryFetch(t *testing.T) {
	payload := []byte("in-memory fetch")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	reg := NewHTTPRegistry(server.Client())
	got, integ, err := reg.Fetch(context.Background(), Artifact{URL: server.URL})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("Fetch payload = %q, want %q", got, payload)
	}
	if err := integ.Verify(payload); err != nil {
		t.Fatalf("Fetch integrity: %v", err)
	}
}
