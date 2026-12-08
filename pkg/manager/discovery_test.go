package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFetchDiscoveryAndDiscoverIndex(t *testing.T) {
	var wellKnownAuth, indexAuth atomic.Value
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case DiscoveryPath:
			wellKnownAuth.Store(r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"formatVersion":1,"index":%q}`, server.URL+"/index.json")
		case "/index.json":
			indexAuth.Store(r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, testIndexJSON())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	reg := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{
		Client:    server.Client(),
		Authorize: BearerToken("disc-token"),
	})

	result, err := reg.FetchDiscovery(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("FetchDiscovery: %v", err)
	}
	if result.DiscoveryURL != server.URL+DiscoveryPath {
		t.Errorf("DiscoveryURL = %q", result.DiscoveryURL)
	}
	if result.IndexURL != server.URL+"/index.json" {
		t.Errorf("IndexURL = %q", result.IndexURL)
	}
	if result.Discovery.FormatVersion != 1 {
		t.Errorf("FormatVersion = %d, want 1", result.Discovery.FormatVersion)
	}
	if result.CrossOriginRedirect {
		t.Error("CrossOriginRedirect = true for a direct fetch")
	}

	index, indexURL, err := reg.DiscoverIndex(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("DiscoverIndex: %v", err)
	}
	if _, ok := index.Packages["app"]; !ok {
		t.Error("discovered index has no app package")
	}
	if indexURL != result.IndexURL {
		t.Errorf("DiscoverIndex URL = %q, want %q", indexURL, result.IndexURL)
	}
	if value, _ := wellKnownAuth.Load().(string); value != "Bearer disc-token" {
		t.Errorf("discovery Authorization = %q", value)
	}
	if value, _ := indexAuth.Load().(string); value != "Bearer disc-token" {
		t.Errorf("index Authorization = %q", value)
	}
}

func TestDiscoveryRejectsMalformedDocuments(t *testing.T) {
	valid := `{"formatVersion":1,"index":"https://example.com/index.json"}`
	cases := []struct {
		name string
		body string
		want error
	}{
		{"malformed json", `{`, ErrInvalidDiscovery},
		{"trailing json", valid + ` {}`, ErrInvalidDiscovery},
		{"unsupported format", `{"formatVersion":2,"index":"https://example.com/index.json"}`, ErrInvalidDiscovery},
		{"missing index", `{"formatVersion":1}`, ErrInvalidDiscovery},
		{"empty index", `{"index":"  "}`, ErrInvalidDiscovery},
		{"relative index", `{"index":"/index.json"}`, ErrInvalidDiscovery},
		{"ftp index", `{"index":"ftp://example.com/index.json"}`, ErrInvalidDiscovery},
		{"credentials in index", `{"index":"https://user:pass@example.com/index.json"}`, ErrInvalidDiscovery},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			reg := NewHTTPIndexRegistry(server.Client())
			_, err := reg.FetchDiscovery(context.Background(), server.URL)
			if !errors.Is(err, tc.want) {
				t.Fatalf("FetchDiscovery error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDiscoveryStatusAndSizeLimits(t *testing.T) {
	missing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer missing.Close()
	if _, err := NewHTTPIndexRegistry(missing.Client()).FetchDiscovery(context.Background(), missing.URL); !errors.Is(err, ErrHTTPStatus) {
		t.Fatalf("missing discovery error = %v, want ErrHTTPStatus", err)
	}

	oversized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 1024))
	}))
	defer oversized.Close()
	reg := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{
		Client:            oversized.Client(),
		MaxDiscoveryBytes: 64,
	})
	if _, err := reg.FetchDiscovery(context.Background(), oversized.URL); !errors.Is(err, ErrDiscoveryTooLarge) {
		t.Fatalf("oversized discovery error = %v, want ErrDiscoveryTooLarge", err)
	}
}

func TestDiscoveryRejectsInvalidBaseURL(t *testing.T) {
	reg := NewHTTPIndexRegistry()
	for _, base := range []string{"", "/relative", "ftp://example.com/registry", "https://user:pass@example.com/registry", "https://example.com/registry?x=1", "https://example.com/registry#frag"} {
		if _, err := reg.FetchDiscovery(context.Background(), base); !errors.Is(err, ErrInvalidDiscovery) {
			t.Errorf("FetchDiscovery(%q) error = %v, want ErrInvalidDiscovery", base, err)
		}
	}
}

func TestDiscoveryCrossOriginPolicy(t *testing.T) {
	var indexAuth atomic.Value
	indexServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		indexAuth.Store(r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, testIndexJSON())
	}))
	defer indexServer.Close()

	var discoveryAuth atomic.Value
	discoveryServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		discoveryAuth.Store(r.Header.Get("Authorization"))
		_, _ = fmt.Fprintf(w, `{"formatVersion":1,"index":%q}`, indexServer.URL+"/index.json")
	}))
	defer discoveryServer.Close()

	// Default policy: a cross-origin index URL is rejected during discovery.
	strict := NewHTTPIndexRegistry(discoveryServer.Client())
	_, err := strict.FetchDiscovery(context.Background(), discoveryServer.URL)
	if !errors.Is(err, ErrCrossOriginDiscovery) {
		t.Fatalf("strict discovery error = %v, want ErrCrossOriginDiscovery", err)
	}
	if !errors.Is(err, ErrInvalidDiscovery) {
		t.Fatalf("strict discovery error = %v, want ErrInvalidDiscovery too", err)
	}
	if indexAuth.Load() != nil {
		t.Fatal("cross-origin index was fetched despite strict policy")
	}

	// Explicit opt-in succeeds, but credentials are not forwarded.
	open := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{
		Client:           discoveryServer.Client(),
		Authorize:        BearerToken("cross-token"),
		AllowCrossOrigin: true,
	})
	index, indexURL, err := open.DiscoverIndex(context.Background(), discoveryServer.URL)
	if err != nil {
		t.Fatalf("cross-origin DiscoverIndex: %v", err)
	}
	if _, ok := index.Packages["app"]; !ok {
		t.Error("cross-origin index has no app package")
	}
	if indexURL != indexServer.URL+"/index.json" {
		t.Errorf("index URL = %q", indexURL)
	}
	if value, _ := discoveryAuth.Load().(string); value != "Bearer cross-token" {
		t.Errorf("discovery Authorization = %q", value)
	}
	if value, _ := indexAuth.Load().(string); value != "" {
		t.Errorf("credentials leaked to cross-origin index: %q", value)
	}
}

func TestDiscoverySameHostRedirectKeepsAuth(t *testing.T) {
	var finalAuth, indexAuth atomic.Value
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case DiscoveryPath:
			http.Redirect(w, r, "/real-discovery.json", http.StatusFound)
		case "/real-discovery.json":
			finalAuth.Store(r.Header.Get("Authorization"))
			_, _ = fmt.Fprintf(w, `{"formatVersion":1,"index":%q}`, server.URL+"/index.json")
		case "/index.json":
			indexAuth.Store(r.Header.Get("Authorization"))
			_, _ = io.WriteString(w, testIndexJSON())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	reg := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{
		Client:    server.Client(),
		Authorize: BearerToken("same-origin-token"),
	})
	if _, _, err := reg.DiscoverIndex(context.Background(), server.URL); err != nil {
		t.Fatalf("DiscoverIndex: %v", err)
	}
	if value, _ := finalAuth.Load().(string); value != "Bearer same-origin-token" {
		t.Errorf("auth after same-host redirect = %q", value)
	}
	if value, _ := indexAuth.Load().(string); value != "Bearer same-origin-token" {
		t.Errorf("index auth = %q", value)
	}
}

func TestDiscoveryCrossHostRedirectSuppressesAuth(t *testing.T) {
	var discoveryAuth, indexAuth atomic.Value
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/real-discovery.json":
			discoveryAuth.Store(r.Header.Get("Authorization"))
			_, _ = fmt.Fprintf(w, `{"formatVersion":1,"index":%q}`, "http://"+r.Host+"/index.json")
		case "/index.json":
			indexAuth.Store(r.Header.Get("Authorization"))
			_, _ = io.WriteString(w, testIndexJSON())
		default:
			http.NotFound(w, r)
		}
	}))
	defer destination.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL+"/real-discovery.json", http.StatusFound)
	}))
	defer source.Close()

	reg := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{
		Client:    source.Client(),
		Authorize: BearerToken("do-not-leak"),
	})
	result, err := reg.FetchDiscovery(context.Background(), source.URL)
	if err != nil {
		t.Fatalf("FetchDiscovery: %v", err)
	}
	if !result.CrossOriginRedirect {
		t.Error("CrossOriginRedirect = false after a cross-host redirect")
	}
	if _, _, err := reg.DiscoverIndex(context.Background(), source.URL); err != nil {
		t.Fatalf("DiscoverIndex: %v", err)
	}
	if value, _ := discoveryAuth.Load().(string); value != "" {
		t.Errorf("credentials leaked on discovery redirect: %q", value)
	}
	if value, _ := indexAuth.Load().(string); value != "" {
		t.Errorf("credentials leaked to redirected index host: %q", value)
	}
}

func TestStandaloneFetchDiscovery(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"formatVersion":1,"index":%q}`, server.URL+"/index.json")
	}))
	defer server.Close()

	// Standalone discovery validates the document but never fetches the index.
	result, err := FetchDiscovery(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("FetchDiscovery: %v", err)
	}
	if result.IndexURL != server.URL+"/index.json" {
		t.Errorf("IndexURL = %q", result.IndexURL)
	}
}
