package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testIndexJSON() string {
	integrity := SHA256Integrity([]byte("artifact")).String()
	return fmt.Sprintf(`{
  "formatVersion": 1,
  "packages": {
    "app": {
      "1.0.0": {
        "url": "https://registry.example.com/app-1.0.0.tar.gz",
        "integrity": "%s",
        "dependencies": {"lib": "^1.0.0", "util": "~1.2.0"}
      },
      "1.1.0": {
        "url": "https://registry.example.com/app-1.1.0.tar.gz",
        "integrity": "%s",
        "dependencies": {"lib": "^1.0.0", "util": "~1.2.0"}
      }
    },
    "lib": {
      "1.0.0": {"url": "https://registry.example.com/lib-1.0.0.tar.gz", "integrity": "%s"},
      "1.5.0": {"resolved": "https://registry.example.com/lib-1.5.0.tar.gz", "integrity": "%s"},
      "2.0.0": {"url": "https://registry.example.com/lib-2.0.0.tar.gz", "integrity": "%s"},
      "2.5.0": {"url": "https://registry.example.com/lib-2.5.0.tar.gz", "integrity": "%s"}
    },
    "util": {
      "1.2.0": {"url": "https://registry.example.com/util-1.2.0.tar.gz", "integrity": "%s"},
      "1.2.5": {"url": "https://registry.example.com/util-1.2.5.tar.gz", "integrity": "%s"},
      "1.3.0": {"url": "https://registry.example.com/util-1.3.0.tar.gz", "integrity": "%s"}
    },
    "plugin": {
      "1.0.0": {
        "url": "https://registry.example.com/plugin-1.0.0.tar.gz",
        "integrity": "%s",
        "dependencies": {"lib": "^2.0.0"}
      }
    },
    "cycle-a": {
      "1.0.0": {
        "url": "https://registry.example.com/cycle-a-1.0.0.tar.gz",
        "integrity": "%s",
        "dependencies": {"cycle-b": "^1.0.0"}
      }
    },
    "cycle-b": {
      "1.0.0": {
        "url": "https://registry.example.com/cycle-b-1.0.0.tar.gz",
        "integrity": "%s",
        "dependencies": {"cycle-a": "^1.0.0"}
      }
    }
  }
}`, integrity, integrity, integrity, integrity, integrity, integrity, integrity, integrity, integrity, integrity, integrity, integrity)
}

func loadTestIndex(t *testing.T) *Index {
	t.Helper()
	index, err := LoadIndex(strings.NewReader(testIndexJSON()))
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	return index
}

func TestLoadIndexDocumentedFormat(t *testing.T) {
	index := loadTestIndex(t)
	if index.FormatVersion != 1 {
		t.Errorf("FormatVersion = %d, want 1", index.FormatVersion)
	}
	if len(index.Packages["app"]) != 2 {
		t.Errorf("app has %d versions, want 2", len(index.Packages["app"]))
	}
	entry, ok := index.Packages["app"]["1.0.0"]
	if !ok {
		t.Fatal("app@1.0.0 missing")
	}
	if entry.DownloadURL() != "https://registry.example.com/app-1.0.0.tar.gz" {
		t.Errorf("DownloadURL = %q", entry.DownloadURL())
	}
	if entry.Dependencies["lib"] != "^1.0.0" {
		t.Errorf("dependency lib = %q", entry.Dependencies["lib"])
	}
	if alias := index.Packages["lib"]["1.5.0"]; alias.DownloadURL() != "https://registry.example.com/lib-1.5.0.tar.gz" {
		t.Errorf("resolved alias not accepted: %q", alias.DownloadURL())
	}
	if _, err := index.CanonicalBytes(); err != nil {
		t.Errorf("CanonicalBytes: %v", err)
	}
}

func TestLoadIndexRejectsMalformed(t *testing.T) {
	valid := testIndexJSON()
	integrity := SHA256Integrity([]byte("artifact")).String()

	cases := map[string]string{
		"not json":            `{`,
		"trailing document":   valid + ` {}`,
		"missing packages":    `{"formatVersion":1}`,
		"unsupported format":  `{"formatVersion":99,"packages":{}}`,
		"empty versions":      `{"packages":{"app":{}}}`,
		"invalid version":     `{"packages":{"app":{"1.0":{"url":"https://example.com/a.tgz","integrity":"` + integrity + `"}}}}`,
		"missing url":         `{"packages":{"app":{"1.0.0":{"integrity":"` + integrity + `"}}}}`,
		"relative url":        `{"packages":{"app":{"1.0.0":{"url":"/a.tgz","integrity":"` + integrity + `"}}}}`,
		"ftp url":             `{"packages":{"app":{"1.0.0":{"url":"ftp://example.com/a.tgz","integrity":"` + integrity + `"}}}}`,
		"bad integrity":       `{"packages":{"app":{"1.0.0":{"url":"https://example.com/a.tgz","integrity":"sha1-AAAA"}}}}`,
		"bad dependency":      `{"packages":{"app":{"1.0.0":{"url":"https://example.com/a.tgz","dependencies":{"lib":"not-a-range"}}}}}`,
		"bad dependency name": `{"packages":{"app":{"1.0.0":{"url":"https://example.com/a.tgz","dependencies":{"../evil":"^1.0.0"}}}}}`,
		"unsafe package name": `{"packages":{"../evil":{"1.0.0":{"url":"https://example.com/a.tgz"}}}}`,
	}
	for name, document := range cases {
		if _, err := LoadIndex(strings.NewReader(document)); err == nil {
			t.Errorf("%s: LoadIndex unexpectedly succeeded", name)
		}
	}

	if _, err := LoadIndexLimited(strings.NewReader(valid), 16); !errors.Is(err, ErrIndexTooLarge) {
		t.Errorf("expected ErrIndexTooLarge, got %v", err)
	}
	if _, err := LoadIndex(nil); err == nil {
		t.Error("LoadIndex(nil) unexpectedly succeeded")
	}
}

func TestHTTPIndexRegistryFetch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, testIndexJSON())
	}))
	defer server.Close()

	registry := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{MaxBytes: 1 << 20})
	index, err := registry.FetchIndex(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("FetchIndex: %v", err)
	}
	if _, ok := index.Packages["app"]; !ok {
		t.Errorf("fetched index has no app package")
	}

	raw, err := registry.FetchIndexBytes(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("FetchIndexBytes: %v", err)
	}
	if string(raw) != testIndexJSON() {
		t.Errorf("FetchIndexBytes did not return exact document bytes")
	}
}

func TestHTTPIndexRegistryStatusAndSizeLimits(t *testing.T) {
	statusServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer statusServer.Close()

	registry := NewHTTPIndexRegistry()
	if _, err := registry.FetchIndex(context.Background(), statusServer.URL); !errors.Is(err, ErrHTTPStatus) {
		t.Errorf("expected ErrHTTPStatus, got %v", err)
	}

	sizeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 1024))
	}))
	defer sizeServer.Close()

	small := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{MaxBytes: 64})
	if _, err := small.FetchIndex(context.Background(), sizeServer.URL); !errors.Is(err, ErrIndexTooLarge) {
		t.Errorf("expected ErrIndexTooLarge, got %v", err)
	}

	for _, rawURL := range []string{"", "/relative", "ftp://example.com/index.json", "https://user:pass@example.com/index.json"} {
		if _, err := registry.FetchIndex(context.Background(), rawURL); !errors.Is(err, ErrInvalidIndexURL) {
			t.Errorf("FetchIndex(%q): expected ErrInvalidIndexURL, got %v", rawURL, err)
		}
	}
}

func TestHTTPIndexRegistryTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer server.Close()

	registry := NewHTTPIndexRegistryWithOptions(HTTPIndexOptions{Timeout: 25 * time.Millisecond})
	start := time.Now()
	_, err := registry.FetchIndex(context.Background(), server.URL)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected context deadline exceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("timeout took too long: %v", elapsed)
	}
}

func TestIndexResolve(t *testing.T) {
	index := loadTestIndex(t)

	got, err := index.Resolve("lib", "^1.0.0")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.Version != "1.5.0" {
		t.Errorf("Resolve lib ^1.0.0 = %s, want 1.5.0", got.Version)
	}

	if _, err := index.Resolve("lib", "^3.0.0"); !errors.Is(err, ErrNoMatchingVersion) {
		t.Errorf("expected ErrNoMatchingVersion, got %v", err)
	}
	if _, err := index.Resolve("missing", "*"); !errors.Is(err, ErrPackageNotFound) {
		t.Errorf("expected ErrPackageNotFound, got %v", err)
	}
	if _, err := index.Resolve("lib", "not-a-range"); !errors.Is(err, ErrInvalidConstraint) {
		t.Errorf("expected ErrInvalidConstraint, got %v", err)
	}
	if err := ValidatePackageName("../evil"); err == nil {
		t.Error("expected unsafe package name rejection")
	}
}

func TestIndexResolveSkipsYankedAndPrefersStableBuild(t *testing.T) {
	index := &Index{
		FormatVersion: 1,
		Packages: map[string]map[string]IndexEntry{
			"pkg": {
				"1.0.0":       {URL: "https://example.com/pkg-1.0.0.tgz"},
				"1.0.0+build": {URL: "https://example.com/pkg-1.0.0-build.tgz"},
				"1.1.0":       {URL: "https://example.com/pkg-1.1.0.tgz", Yanked: true},
			},
		},
	}
	got, err := index.Resolve("pkg", "^1.0.0")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got.Version != "1.0.0" {
		t.Errorf("Resolve = %s, want 1.0.0 (yanked skipped, build-free tie winner)", got.Version)
	}
}

func TestResolveGraphTransitiveAndDeterministic(t *testing.T) {
	index := loadTestIndex(t)
	roots := map[string]string{"app": "^1.0.0"}

	first, err := index.ResolveGraph(roots)
	if err != nil {
		t.Fatalf("ResolveGraph: %v", err)
	}
	want := map[string]string{
		"app":  "1.1.0",
		"lib":  "1.5.0",
		"util": "1.2.5",
	}
	for name, version := range want {
		pkg, ok := first.Packages[name]
		if !ok {
			t.Errorf("missing resolved package %s", name)
			continue
		}
		if pkg.Version != version {
			t.Errorf("%s version = %s, want %s", name, pkg.Version, version)
		}
	}
	if names := first.Names(); len(names) != 3 || names[0] != "app" || names[1] != "lib" || names[2] != "util" {
		t.Errorf("Names() = %v, want [app lib util]", names)
	}

	second, err := index.ResolveGraph(roots)
	if err != nil {
		t.Fatalf("ResolveGraph second call: %v", err)
	}
	if len(first.Packages) != len(second.Packages) {
		t.Fatalf("nondeterministic size: %d vs %d", len(first.Packages), len(second.Packages))
	}
	for name, pkg := range first.Packages {
		if second.Packages[name].Version != pkg.Version {
			t.Errorf("nondeterministic %s: %s vs %s", name, pkg.Version, second.Packages[name].Version)
		}
	}
}

func TestResolveGraphConflict(t *testing.T) {
	index := loadTestIndex(t)
	_, err := index.ResolveGraph(map[string]string{
		"app":    "^1.0.0",
		"plugin": "^1.0.0",
	})
	if !errors.Is(err, ErrDependencyConflict) {
		t.Fatalf("expected ErrDependencyConflict, got %v", err)
	}
	if !strings.Contains(err.Error(), "lib") {
		t.Errorf("conflict error should identify lib: %v", err)
	}
}

func TestResolveGraphCycle(t *testing.T) {
	index := loadTestIndex(t)
	_, err := index.ResolveGraph(map[string]string{"cycle-a": "^1.0.0"})
	if !errors.Is(err, ErrDependencyCycle) {
		t.Fatalf("expected ErrDependencyCycle, got %v", err)
	}
}

func TestResolveGraphMissingDependency(t *testing.T) {
	index := &Index{
		FormatVersion: 1,
		Packages: map[string]map[string]IndexEntry{
			"app": {
				"1.0.0": {
					URL:          "https://example.com/app.tgz",
					Dependencies: map[string]string{"missing": "^1.0.0"},
				},
			},
		},
	}
	_, err := index.ResolveGraph(map[string]string{"app": "^1.0.0"})
	if !errors.Is(err, ErrPackageNotFound) {
		t.Fatalf("expected ErrPackageNotFound, got %v", err)
	}
}

func TestResolveGraphRejectsMalformedRoots(t *testing.T) {
	index := loadTestIndex(t)
	if _, err := index.ResolveGraph(map[string]string{"app": "bad"}); !errors.Is(err, ErrInvalidConstraint) {
		t.Errorf("expected ErrInvalidConstraint, got %v", err)
	}
	if _, err := index.ResolveGraph(map[string]string{"../evil": "^1.0.0"}); err == nil {
		t.Error("expected unsafe root name rejection")
	}
}
