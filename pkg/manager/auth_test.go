package manager

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestBearerTokenAuthorizer(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "https://registry.example.com/index.json", nil)
	if err := BearerToken("s3cret").Authorize(req); err != nil {
		t.Fatalf("BearerToken: %v", err)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer s3cret" {
		t.Fatalf("Authorization = %q, want Bearer token", got)
	}

	for _, token := range []string{"", "   ", "bad\ntoken", "bad\rtoken"} {
		req := httptest.NewRequest(http.MethodGet, "https://registry.example.com/", nil)
		if err := BearerToken(token).Authorize(req); !errors.Is(err, ErrInvalidAuthorizer) {
			t.Errorf("BearerToken(%q) error = %v, want ErrInvalidAuthorizer", token, err)
		}
		if got := req.Header.Get("Authorization"); got != "" {
			t.Errorf("BearerToken(%q) set Authorization = %q", token, got)
		}
	}
}

func TestBasicAuthAuthorizer(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "https://registry.example.com/", nil)
	if err := BasicAuth("alice", "wonderland").Authorize(req); err != nil {
		t.Fatalf("BasicAuth: %v", err)
	}
	user, pass, ok := req.BasicAuth()
	if !ok || user != "alice" || pass != "wonderland" {
		t.Fatalf("BasicAuth decoded (%q, %q, %v)", user, pass, ok)
	}

	if err := BasicAuth("", "pass").Authorize(req); !errors.Is(err, ErrInvalidAuthorizer) {
		t.Fatalf("BasicAuth empty user error = %v, want ErrInvalidAuthorizer", err)
	}
	if err := BasicAuth("user", "bad\npass").Authorize(req); !errors.Is(err, ErrInvalidAuthorizer) {
		t.Fatalf("BasicAuth control error = %v, want ErrInvalidAuthorizer", err)
	}
}

func TestAuthorizerFuncNilIsNoop(t *testing.T) {
	var authorizer AuthorizerFunc
	req := httptest.NewRequest(http.MethodGet, "https://registry.example.com/", nil)
	if err := authorizer.Authorize(req); err != nil {
		t.Fatalf("nil AuthorizerFunc: %v", err)
	}
}

func TestHTTPRegistryAppliesAuthorization(t *testing.T) {
	payload := []byte("authenticated artifact")
	var got atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Authorization"))
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	reg := NewHTTPRegistryWithOptions(HTTPRegistryOptions{
		Client:    server.Client(),
		Authorize: BearerToken("token-123"),
	})
	var buf bytes.Buffer
	if _, err := reg.Download(context.Background(), Artifact{URL: server.URL + "/a.tar.gz"}, &buf); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if value, _ := got.Load().(string); value != "Bearer token-123" {
		t.Fatalf("Authorization = %q, want bearer token", value)
	}
	if !bytes.Equal(buf.Bytes(), payload) {
		t.Fatalf("payload mismatch")
	}
}

func TestHTTPRegistryInvalidAuthorizerFailsClosed(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer server.Close()

	reg := NewHTTPRegistryWithOptions(HTTPRegistryOptions{
		Client:    server.Client(),
		Authorize: BearerToken(""),
	})
	_, err := reg.Download(context.Background(), Artifact{URL: server.URL}, io.Discard)
	if !errors.Is(err, ErrInvalidAuthorizer) {
		t.Fatalf("Download error = %v, want ErrInvalidAuthorizer", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("server was contacted despite invalid credentials")
	}
}

func TestHTTPRegistrySameHostRedirectKeepsAuthorization(t *testing.T) {
	var got atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		got.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("redirected artifact"))
	}))
	defer server.Close()

	reg := NewHTTPRegistryWithOptions(HTTPRegistryOptions{
		Client:    server.Client(),
		Authorize: BearerToken("same-host-token"),
	})
	if _, err := reg.Download(context.Background(), Artifact{URL: server.URL + "/start"}, io.Discard); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if value, _ := got.Load().(string); value != "Bearer same-host-token" {
		t.Fatalf("Authorization after same-host redirect = %q", value)
	}
}

func TestHTTPRegistryCrossHostRedirectDropsAuthorization(t *testing.T) {
	var got atomic.Value
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("cross-host artifact"))
	}))
	defer destination.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL+"/final", http.StatusFound)
	}))
	defer source.Close()

	reg := NewHTTPRegistryWithOptions(HTTPRegistryOptions{
		Client:    source.Client(),
		Authorize: BearerToken("do-not-leak"),
	})
	if _, err := reg.Download(context.Background(), Artifact{URL: source.URL + "/start"}, io.Discard); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if value, _ := got.Load().(string); value != "" {
		t.Fatalf("Authorization leaked to cross-host redirect: %q", value)
	}
}

func TestHTTPRegistryCrossHostRedirectRejectedWhenConfigured(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("unexpected"))
	}))
	defer destination.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL+"/final", http.StatusFound)
	}))
	defer source.Close()

	reg := NewHTTPRegistryWithOptions(HTTPRegistryOptions{
		Client:                   source.Client(),
		Authorize:                BearerToken("do-not-leak"),
		RejectCrossHostRedirects: true,
	})
	_, err := reg.Download(context.Background(), Artifact{URL: source.URL + "/start"}, io.Discard)
	if !errors.Is(err, ErrCrossOriginRedirect) {
		t.Fatalf("Download error = %v, want ErrCrossOriginRedirect", err)
	}
}

func TestHTTPIndexRegistrySameHostRedirectKeepsAuthorization(t *testing.T) {
	var got atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/index.json", http.StatusFound)
			return
		}
		got.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, testIndexJSON())
	}))
	defer server.Close()

	reg := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{
		Client:    server.Client(),
		Authorize: BearerToken("index-token"),
	})
	if _, err := reg.FetchIndex(context.Background(), server.URL+"/start"); err != nil {
		t.Fatalf("FetchIndex: %v", err)
	}
	if value, _ := got.Load().(string); value != "Bearer index-token" {
		t.Fatalf("Authorization after same-host redirect = %q", value)
	}
}

func TestHTTPIndexRegistryCrossHostRedirectDropsAuthorization(t *testing.T) {
	var got atomic.Value
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, testIndexJSON())
	}))
	defer destination.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL+"/index.json", http.StatusFound)
	}))
	defer source.Close()

	reg := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{
		Client:    source.Client(),
		Authorize: BearerToken("do-not-leak"),
	})
	if _, err := reg.FetchIndex(context.Background(), source.URL+"/index.json"); err != nil {
		t.Fatalf("FetchIndex: %v", err)
	}
	if value, _ := got.Load().(string); value != "" {
		t.Fatalf("Authorization leaked to cross-host redirect: %q", value)
	}
}

func TestSameOriginURL(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://example.com/a", "https://example.com/b", true},
		{"https://example.com:443/a", "https://example.com/b", false},
		{"https://example.com/a", "http://example.com/a", false},
		{"https://example.com/a", "https://sub.example.com/a", false},
	}
	for _, tc := range cases {
		a := mustParseURL(t, tc.a)
		b := mustParseURL(t, tc.b)
		if got := sameOriginURL(a, b); got != tc.want {
			t.Errorf("sameOriginURL(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return parsed
}
