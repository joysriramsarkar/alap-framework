package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/pkg/manager"
)

type artifactSeed struct {
	name    string
	version string
	data    []byte
}

func startTestServer(t *testing.T, cfg Config, seeds ...artifactSeed) (*Server, *httptest.Server) {
	t.Helper()
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	for _, seed := range seeds {
		if err := srv.Repository().PutArtifact(seed.name, seed.version, seed.data); err != nil {
			t.Fatalf("PutArtifact(%s@%s): %v", seed.name, seed.version, err)
		}
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	if err := srv.SetBaseURL(ts.URL); err != nil {
		t.Fatalf("SetBaseURL: %v", err)
	}
	return srv, ts
}

func TestDiscoveryAndIndex(t *testing.T) {
	root := t.TempDir()
	alphaData := []byte("alpha artifact bytes")
	zetaData := []byte("zeta artifact bytes")

	srv, err := NewServer(Config{Root: root})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Repository().PutArtifact("zeta", "1.0.0", zetaData); err != nil {
		t.Fatalf("PutArtifact zeta: %v", err)
	}
	if err := srv.Repository().PutArtifact("alpha", "2.1.0", alphaData); err != nil {
		t.Fatalf("PutArtifact alpha: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// No SetBaseURL: the unsigned server derives the origin from the request.
	ctx := context.Background()
	discovery, err := manager.FetchDiscovery(ctx, ts.URL)
	if err != nil {
		t.Fatalf("FetchDiscovery: %v", err)
	}
	if discovery.IndexURL != ts.URL+"/index.json" {
		t.Errorf("IndexURL = %q, want %q", discovery.IndexURL, ts.URL+"/index.json")
	}

	registry := manager.NewHTTPIndexRegistry()
	raw, err := registry.FetchIndexBytes(ctx, discovery.IndexURL)
	if err != nil {
		t.Fatalf("FetchIndexBytes: %v", err)
	}
	index, err := manager.LoadIndex(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	fetchedIndex, err := registry.FetchIndex(ctx, discovery.IndexURL)
	if err != nil {
		t.Fatalf("FetchIndex: %v", err)
	}
	fetchedCanonical, err := fetchedIndex.CanonicalBytes()
	if err != nil {
		t.Fatalf("fetched CanonicalBytes: %v", err)
	}
	if !bytes.Equal(fetchedCanonical, raw) {
		t.Error("FetchIndex result differs from raw index bytes")
	}

	alpha, ok := index.Packages["alpha"]["2.1.0"]
	if !ok {
		t.Fatal("missing alpha@2.1.0")
	}
	zeta, ok := index.Packages["zeta"]["1.0.0"]
	if !ok {
		t.Fatal("missing zeta@1.0.0")
	}
	if want := manager.SHA256Integrity(alphaData).String(); alpha.Integrity != want {
		t.Errorf("alpha integrity = %q, want %q", alpha.Integrity, want)
	}
	if want := manager.SHA256Integrity(zetaData).String(); zeta.Integrity != want {
		t.Errorf("zeta integrity = %q, want %q", zeta.Integrity, want)
	}
	if want := ts.URL + "/artifacts/alpha/2.1.0.tar.gz"; alpha.DownloadURL() != want {
		t.Errorf("alpha URL = %q, want %q", alpha.DownloadURL(), want)
	}
	fetchedAlpha, fetchedIntegrity, err := manager.NewHTTPRegistry().Fetch(ctx, alpha.Artifact("alpha", "2.1.0"))
	if err != nil {
		t.Fatalf("fetch request-derived artifact: %v", err)
	}
	if !bytes.Equal(fetchedAlpha, alphaData) || fetchedIntegrity.String() != alpha.Integrity {
		t.Error("request-derived artifact download mismatch")
	}

	integrityPattern := regexp.MustCompile(`^sha256-[A-Za-z0-9+/]+={0,2}$`)
	for name, versions := range index.Packages {
		for version, entry := range versions {
			if !integrityPattern.MatchString(entry.Integrity) {
				t.Errorf("%s@%s integrity = %q, want sha256-<base64>", name, version, entry.Integrity)
			}
		}
	}

	// Canonical bytes are deterministic and sorted by package name.
	canonical, err := index.CanonicalBytes()
	if err != nil {
		t.Fatalf("CanonicalBytes: %v", err)
	}
	if !bytes.Equal(canonical, raw) {
		t.Error("served index bytes differ from canonical bytes")
	}
	rawAgain, err := registry.FetchIndexBytes(ctx, discovery.IndexURL)
	if err != nil {
		t.Fatalf("second FetchIndexBytes: %v", err)
	}
	if !bytes.Equal(raw, rawAgain) {
		t.Error("index bytes are not deterministic across requests")
	}
	if strings.Index(string(raw), `"alpha"`) > strings.Index(string(raw), `"zeta"`) {
		t.Error("canonical index is not ordered by package name")
	}
}

func TestSignedIndexVerification(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	data := []byte("signed artifact")

	root := t.TempDir()
	srv, ts := startTestServer(t, Config{
		Root:       root,
		BaseURL:    "http://registry.invalid",
		SignKeyID:  "registry-test-key",
		SigningKey: privateKey,
	}, artifactSeed{name: "pkg", version: "1.0.0", data: data})
	if !srv.Signed() {
		t.Fatal("Signed() = false, want true")
	}

	resp, err := http.Get(ts.URL + IndexRoute)
	if err != nil {
		t.Fatalf("GET index: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET index status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get(SignedHeader); got != "true" {
		t.Errorf("%s = %q, want true", SignedHeader, got)
	}

	sigResp, err := http.Get(ts.URL + SignatureRoute)
	if err != nil {
		t.Fatalf("GET signature: %v", err)
	}
	signatureBytes, _ := io.ReadAll(sigResp.Body)
	sigResp.Body.Close()
	if sigResp.StatusCode != http.StatusOK {
		t.Fatalf("GET signature status = %d", sigResp.StatusCode)
	}
	signature := strings.TrimSpace(string(signatureBytes))

	store := manager.NewTrustStore()
	if err := store.AddKey("registry-test-key", publicKey); err != nil {
		t.Fatalf("AddKey: %v", err)
	}
	if err := manager.VerifySignedIndex(raw, signature, store); err != nil {
		t.Fatalf("VerifySignedIndex: %v", err)
	}

	// A different key registered under the same ID must fail verification.
	wrongPublic, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey wrong: %v", err)
	}
	wrongStore := manager.NewTrustStore()
	if err := wrongStore.AddKey("registry-test-key", wrongPublic); err != nil {
		t.Fatalf("wrong AddKey: %v", err)
	}
	if err := manager.VerifySignedIndex(raw, signature, wrongStore); !errors.Is(err, manager.ErrSignatureVerification) {
		t.Errorf("wrong-key verification = %v, want ErrSignatureVerification", err)
	}

	// WriteIndex persists exactly the bytes and signature the server serves.
	result, err := srv.Repository().WriteIndex()
	if err != nil {
		t.Fatalf("WriteIndex: %v", err)
	}
	if !result.Signed {
		t.Fatal("WriteIndex reported unsigned")
	}
	writtenIndex, err := os.ReadFile(result.IndexPath)
	if err != nil {
		t.Fatalf("read written index: %v", err)
	}
	if !bytes.Equal(writtenIndex, raw) {
		t.Error("written index bytes differ from served index bytes")
	}
	writtenSignature, err := os.ReadFile(result.SignaturePath)
	if err != nil {
		t.Fatalf("read written signature: %v", err)
	}
	if strings.TrimSpace(string(writtenSignature)) != signature {
		t.Error("written signature differs from served signature")
	}
}

func TestArtifactDownloadAndVerification(t *testing.T) {
	root := t.TempDir()
	payload := []byte("downloaded artifact payload")
	scopedPayload := []byte("scoped artifact payload")
	srv, ts := startTestServer(t, Config{Root: root, BaseURL: "http://registry.invalid"},
		artifactSeed{name: "pkg", version: "1.0.0", data: payload},
		artifactSeed{name: "@scope/pkg", version: "2.0.0", data: scopedPayload},
	)

	ctx := context.Background()
	registry := manager.NewHTTPIndexRegistry()
	index, indexURL, err := registry.DiscoverIndex(ctx, ts.URL)
	if err != nil {
		t.Fatalf("DiscoverIndex: %v", err)
	}
	if indexURL != ts.URL+"/index.json" {
		t.Errorf("indexURL = %q", indexURL)
	}

	entry := index.Packages["pkg"]["1.0.0"]
	artifact := entry.Artifact("pkg", "1.0.0")
	httpRegistry := manager.NewHTTPRegistry()
	fetched, integrity, err := httpRegistry.Fetch(ctx, artifact)
	if err != nil {
		t.Fatalf("HTTPRegistry.Fetch: %v", err)
	}
	if !bytes.Equal(fetched, payload) {
		t.Error("downloaded artifact bytes differ")
	}
	if integrity.String() != entry.Integrity {
		t.Errorf("download integrity = %q, want %q", integrity.String(), entry.Integrity)
	}

	path := filepath.Join(t.TempDir(), "pkg-1.0.0.tar.gz")
	if err := os.WriteFile(path, fetched, 0o644); err != nil {
		t.Fatalf("write downloaded artifact: %v", err)
	}
	if err := manager.VerifyArtifact(path, entry.Integrity); err != nil {
		t.Errorf("VerifyArtifact: %v", err)
	}

	scoped := index.Packages["@scope/pkg"]["2.0.0"]
	scopedFetched, _, err := httpRegistry.Fetch(ctx, scoped.Artifact("@scope/pkg", "2.0.0"))
	if err != nil {
		t.Fatalf("scoped Fetch: %v", err)
	}
	if !bytes.Equal(scopedFetched, scopedPayload) {
		t.Error("scoped artifact bytes differ")
	}

	// The server-side verifier succeeds for an intact artifact.
	if err := srv.Repository().VerifyArtifact("pkg", "1.0.0"); err != nil {
		t.Errorf("Repository.VerifyArtifact: %v", err)
	}

	// A wrong expected digest fails closed.
	bad := artifact
	bad.Integrity = manager.SHA256Integrity([]byte("different bytes")).String()
	if _, err := httpRegistry.Download(ctx, bad, io.Discard); !errors.Is(err, manager.ErrIntegrityMismatch) {
		t.Errorf("wrong-integrity download = %v, want ErrIntegrityMismatch", err)
	}
}

func TestVerifyArtifactAgainstPersistedIndex(t *testing.T) {
	root := t.TempDir()
	srv, _ := startTestServer(t, Config{Root: root, BaseURL: "http://registry.invalid"},
		artifactSeed{name: "pkg", version: "1.0.0", data: []byte("original bytes")},
	)
	repo := srv.Repository()
	result, err := repo.WriteIndex()
	if err != nil {
		t.Fatalf("WriteIndex: %v", err)
	}
	if result.Signed {
		t.Fatal("WriteIndex unexpectedly signed")
	}
	if err := repo.VerifyArtifact("pkg", "1.0.0"); err != nil {
		t.Fatalf("VerifyArtifact intact: %v", err)
	}

	artifactPath, err := repo.ArtifactPath("pkg", "1.0.0")
	if err != nil {
		t.Fatalf("ArtifactPath: %v", err)
	}
	if err := os.WriteFile(artifactPath, []byte("tampered bytes"), 0o644); err != nil {
		t.Fatalf("tamper artifact: %v", err)
	}
	if err := repo.VerifyArtifact("pkg", "1.0.0"); !errors.Is(err, manager.ErrIntegrityMismatch) {
		t.Errorf("tampered VerifyArtifact = %v, want ErrIntegrityMismatch", err)
	}
	if err := repo.VerifyArtifact("pkg", "9.9.9"); !errors.Is(err, ErrArtifactNotFound) {
		t.Errorf("missing VerifyArtifact = %v, want ErrArtifactNotFound", err)
	}
}

func TestPublishAuthValidationAndLimits(t *testing.T) {
	root := t.TempDir()
	srv, ts := startTestServer(t, Config{
		Root:             root,
		BaseURL:          "http://registry.invalid",
		Token:            "secret-token",
		MaxArtifactBytes: 64,
	})

	validData := []byte("published payload")
	validBody := publishJSON(t, "published", "1.0.0", validData)

	status, headers, _ := doJSON(t, http.MethodPost, ts.URL+PublishRoute, "", validBody)
	if status != http.StatusUnauthorized {
		t.Errorf("publish without token status = %d, want 401", status)
	}
	if headers.Get("WWW-Authenticate") == "" {
		t.Error("401 response is missing WWW-Authenticate")
	}

	status, _, _ = doJSON(t, http.MethodPost, ts.URL+PublishRoute, "wrong-token", validBody)
	if status != http.StatusUnauthorized {
		t.Errorf("publish with wrong token status = %d, want 401", status)
	}

	invalidBodies := map[string][]byte{
		"traversal name":   publishJSON(t, "../evil", "1.0.0", validData),
		"slash version":    publishJSON(t, "pkg", "1/2", validData),
		"empty name":       publishJSON(t, "", "1.0.0", validData),
		"empty version":    publishJSON(t, "pkg", "", validData),
		"invalid base64":   []byte(`{"name":"pkg","version":"1.0.0","artifact_base64":"!!!"}`),
		"trailing payload": append(append([]byte(nil), validBody...), []byte(`{}`)...),
		"unknown field":    []byte(`{"name":"pkg","version":"1.0.0","artifact_base64":"eA==","extra":true}`),
	}
	for label, body := range invalidBodies {
		status, _, _ := doJSON(t, http.MethodPost, ts.URL+PublishRoute, "secret-token", body)
		if status != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", label, status)
		}
	}

	tooLargeBody := publishJSON(t, "pkg", "1.0.0", bytes.Repeat([]byte("x"), 65))
	status, _, _ = doJSON(t, http.MethodPost, ts.URL+PublishRoute, "secret-token", tooLargeBody)
	if status != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized artifact status = %d, want 413", status)
	}

	hugeBody := []byte(`{"name":"pkg","version":"1.0.0","artifact_base64":"` +
		strings.Repeat("A", 100<<10) + `"}`)
	status, _, _ = doJSON(t, http.MethodPost, ts.URL+PublishRoute, "secret-token", hugeBody)
	if status != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body status = %d, want 413", status)
	}

	status, _, responseBody := doJSON(t, http.MethodPost, ts.URL+PublishRoute, "secret-token", validBody)
	if status != http.StatusOK {
		t.Fatalf("successful publish status = %d, want 200", status)
	}
	var response publishResponse
	if err := json.Unmarshal(responseBody, &response); err != nil {
		t.Fatalf("decode publish response: %v", err)
	}
	if response.Status != "ok" || response.Name != "published" || response.Version != "1.0.0" {
		t.Errorf("publish response = %+v", response)
	}
	if want := manager.SHA256Integrity(validData).String(); response.Integrity != want {
		t.Errorf("publish integrity = %q, want %q", response.Integrity, want)
	}
	if response.Signed {
		t.Error("unsigned publish response reported signed")
	}

	artifactPath, err := srv.Repository().ArtifactPath("published", "1.0.0")
	if err != nil {
		t.Fatalf("ArtifactPath: %v", err)
	}
	stored, err := os.ReadFile(artifactPath)
	if err != nil {
		t.Fatalf("read published artifact: %v", err)
	}
	if !bytes.Equal(stored, validData) {
		t.Error("stored artifact bytes differ")
	}

	// The configured static index is rebuilt after a successful publish.
	indexFile := filepath.Join(root, DefaultIndexFile)
	indexData, err := os.ReadFile(indexFile)
	if err != nil {
		t.Fatalf("read rebuilt index: %v", err)
	}
	index, err := manager.LoadIndex(bytes.NewReader(indexData))
	if err != nil {
		t.Fatalf("LoadIndex rebuilt: %v", err)
	}
	entry, ok := index.Packages["published"]["1.0.0"]
	if !ok {
		t.Fatal("published package missing from index")
	}
	if want := manager.SHA256Integrity(validData).String(); entry.Integrity != want {
		t.Errorf("published integrity = %q, want %q", entry.Integrity, want)
	}

	// The published artifact is downloadable through the normal route.
	getResp, err := http.Get(ts.URL + "/artifacts/published/1.0.0.tar.gz")
	if err != nil {
		t.Fatalf("GET published artifact: %v", err)
	}
	downloaded, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Errorf("GET published artifact status = %d", getResp.StatusCode)
	}
	if !bytes.Equal(downloaded, validData) {
		t.Error("downloaded published bytes differ")
	}

	// Repeating the same publish is idempotent from the API's perspective.
	status, _, _ = doJSON(t, http.MethodPost, ts.URL+PublishRoute, "secret-token", validBody)
	if status != http.StatusOK {
		t.Errorf("repeat publish status = %d, want 200", status)
	}

	// A non-JSON content type is rejected.
	req, err := http.NewRequest(http.MethodPost, ts.URL+PublishRoute, bytes.NewReader(validBody))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer secret-token")
	req.Header.Set("Content-Type", "text/plain")
	badTypeResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("wrong content type request: %v", err)
	}
	badTypeResp.Body.Close()
	if badTypeResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("wrong content type status = %d, want 415", badTypeResp.StatusCode)
	}
}

func TestTraversalAndMethodRestrictions(t *testing.T) {
	srv, _ := startTestServer(t, Config{Root: t.TempDir(), BaseURL: "http://registry.invalid"},
		artifactSeed{name: "pkg", version: "1.0.0", data: []byte("payload")},
	)

	traversalPaths := []string{
		"/artifacts/../secret/1.0.0.tar.gz",
		"/artifacts/%2e%2e/secret/1.0.0.tar.gz",
		"/artifacts//etc/passwd.tar.gz",
		"/artifacts/%2Fetc%2Fpasswd.tar.gz",
		"/artifacts/pkg%5C..%5Cevil/1.0.0.tar.gz",
		"/artifacts/pkg/../1.0.0.tar.gz",
		"/artifacts/pkg/%2e%2e.tar.gz",
	}
	for _, path := range traversalPaths {
		req := httptest.NewRequest(http.MethodGet, "http://registry.invalid"+path, nil)
		recorder := httptest.NewRecorder()
		srv.Handler().ServeHTTP(recorder, req)
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", path, recorder.Code)
		}
	}

	// A valid artifact still works.
	req := httptest.NewRequest(http.MethodGet, "http://registry.invalid/artifacts/pkg/1.0.0.tar.gz", nil)
	recorder := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Errorf("valid artifact status = %d, want 200", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/gzip" {
		t.Errorf("artifact Content-Type = %q", got)
	}
	if got := recorder.Header().Get("Content-Length"); got != "7" {
		t.Errorf("artifact Content-Length = %q, want 7", got)
	}

	methodCases := []struct {
		method string
		path   string
	}{
		{http.MethodPost, IndexRoute},
		{http.MethodPut, DiscoveryRoute},
		{http.MethodDelete, "/artifacts/pkg/1.0.0.tar.gz"},
		{http.MethodGet, PublishRoute},
		{http.MethodPost, SignatureRoute},
	}
	for _, test := range methodCases {
		req := httptest.NewRequest(test.method, "http://registry.invalid"+test.path, strings.NewReader("{}"))
		recorder := httptest.NewRecorder()
		srv.Handler().ServeHTTP(recorder, req)
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s status = %d, want 405", test.method, test.path, recorder.Code)
		}
		if recorder.Header().Get("Allow") == "" {
			t.Errorf("%s %s missing Allow header", test.method, test.path)
		}
	}

	// HEAD returns headers without a body.
	headReq := httptest.NewRequest(http.MethodHead, "http://registry.invalid"+IndexRoute, nil)
	headRecorder := httptest.NewRecorder()
	srv.Handler().ServeHTTP(headRecorder, headReq)
	if headRecorder.Code != http.StatusOK {
		t.Errorf("HEAD index status = %d", headRecorder.Code)
	}
	if headRecorder.Body.Len() != 0 {
		t.Errorf("HEAD index body = %q, want empty", headRecorder.Body.String())
	}
}

func TestUnsignedModeAndConfigValidation(t *testing.T) {
	root := t.TempDir()
	srv, ts := startTestServer(t, Config{Root: root},
		artifactSeed{name: "pkg", version: "1.0.0", data: []byte("payload")},
	)
	if srv.Signed() {
		t.Fatal("Signed() = true, want false")
	}

	resp, err := http.Get(ts.URL + IndexRoute)
	if err != nil {
		t.Fatalf("GET index: %v", err)
	}
	indexBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if got := resp.Header.Get(SignedHeader); got != "false" {
		t.Errorf("%s = %q, want false", SignedHeader, got)
	}

	sigResp, err := http.Get(ts.URL + SignatureRoute)
	if err != nil {
		t.Fatalf("GET signature: %v", err)
	}
	sigResp.Body.Close()
	if sigResp.StatusCode != http.StatusNotFound {
		t.Errorf("unsigned signature status = %d, want 404", sigResp.StatusCode)
	}

	result, err := srv.Repository().WriteIndex()
	if err != nil {
		t.Fatalf("WriteIndex: %v", err)
	}
	if result.Signed {
		t.Fatal("WriteIndex reported signed")
	}
	if _, err := os.Stat(result.SignaturePath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unsigned signature file exists: %v", err)
	}
	written, err := os.ReadFile(result.IndexPath)
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	if !bytes.Equal(written, indexBody) {
		t.Error("written unsigned index differs from served bytes")
	}

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	if _, err := NewServer(Config{
		Root:       t.TempDir(),
		SignKeyID:  "key",
		SigningKey: privateKey,
	}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("signed server without BaseURL error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewServer(Config{
		Root:      t.TempDir(),
		SignKeyID: "key",
	}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("SignKeyID without key error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewServer(Config{
		Root:    t.TempDir(),
		BaseURL: "https://registry.example.com/path",
	}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("BaseURL with path error = %v, want ErrInvalidConfig", err)
	}

	repo, err := NewRepository(Config{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("NewRepository: %v", err)
	}
	if _, _, err := repo.BuildIndex(); !errors.Is(err, ErrBaseURLRequired) {
		t.Errorf("BuildIndex without base URL error = %v, want ErrBaseURLRequired", err)
	}
}

func publishJSON(t *testing.T, name, version string, data []byte) []byte {
	t.Helper()
	encoded, err := json.Marshal(map[string]string{
		"name":            name,
		"version":         version,
		"artifact_base64": base64.StdEncoding.EncodeToString(data),
	})
	if err != nil {
		t.Fatalf("marshal publish body: %v", err)
	}
	return encoded
}

func doJSON(t *testing.T, method, url, token string, body []byte) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, resp.Header, responseBody
}
