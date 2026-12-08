package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joysriramsarkar/alap-framework/pkg/manager"
)

func runPMTest(t *testing.T, dir string, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := runPMIn(dir, args, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func writeManifest(t *testing.T, dir string, deps map[string]string) {
	t.Helper()
	names := make([]string, 0, len(deps))
	for name := range deps {
		names = append(names, name)
	}
	sort.Strings(names)

	var sb strings.Builder
	sb.WriteString("# test manifest\nname: test-app\nversion: 0.1.0\n\ndependencies:\n")
	for _, name := range names {
		sb.WriteString(fmt.Sprintf("  %q: %q\n", name, deps[name]))
	}
	if err := os.WriteFile(filepath.Join(dir, "alap.yaml"), []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeLockfile(t *testing.T, dir string, packages map[string]manager.PackageLock) *manager.Lockfile {
	t.Helper()
	lock := &manager.Lockfile{
		LockfileVersion: manager.CurrentLockfileVersion,
		GeneratedAt:     "2026-12-08T00:00:00Z",
		Packages:        packages,
	}
	if err := lock.Write(filepath.Join(dir, "alap.lock")); err != nil {
		t.Fatal(err)
	}
	return lock
}

func makeTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		data := files[name]
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func countOccurrences(value, needle string) int {
	return strings.Count(value, needle)
}

func TestPMRejectsUnknownCommandsFlagsAndArguments(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, map[string]string{"app": "^1.0.0"})

	cases := []struct {
		name  string
		args  []string
		usage bool
	}{
		{"no subcommand", nil, true},
		{"unknown subcommand", []string{"frobnicate"}, true},
		{"install unknown flag", []string{"install", "--bogus"}, true},
		{"install extra arg", []string{"install", "extra"}, true},
		{"sync unknown flag", []string{"sync", "--locked"}, true},
		{"verify extra arg", []string{"verify", "extra"}, true},
		{"list extra arg", []string{"list", "extra"}, true},
		{"resolve missing index", []string{"resolve"}, true},
		{"resolve unknown flag", []string{"resolve", "--index", "index.json", "--bogus"}, true},
		{"add missing name", []string{"add"}, true},
		{"add too many args", []string{"add", "a", "b", "c"}, true},
		{"remove missing name", []string{"remove"}, true},
		{"remove extra arg", []string{"remove", "a", "b"}, true},
		{"add unsafe name", []string{"add", "../evil"}, false},
		{"remove unsafe name", []string{"remove", "../evil"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runPMTest(t, dir, tc.args...)
			if err == nil {
				t.Fatalf("%v: expected error", tc.args)
			}
			if got := isUsageError(err); got != tc.usage {
				t.Fatalf("%v: isUsageError = %v, want %v (err: %v)", tc.args, got, tc.usage, err)
			}
		})
	}

	if _, err := os.Stat(filepath.Join(dir, "alap.lock")); !os.IsNotExist(err) {
		t.Fatalf("rejected commands must not create a lockfile: %v", err)
	}
}

func TestPMInstallKeepsHonestLockfile(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, map[string]string{
		"alpha":      "^1.2.0",
		"@scope/pkg": "~2.0.0",
	})

	stdout, _, err := runPMTest(t, dir, "install")
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !strings.Contains(stdout, "integrity unresolved") {
		t.Errorf("install output should be honest about unresolved integrity: %q", stdout)
	}

	lock, err := manager.ReadLockfile(filepath.Join(dir, "alap.lock"))
	if err != nil {
		t.Fatalf("read lockfile: %v", err)
	}
	if len(lock.Packages) != 2 {
		t.Fatalf("lock packages = %d, want 2", len(lock.Packages))
	}
	if _, ok := lock.Packages["@scope/pkg"]; !ok {
		t.Fatalf("scoped package was not parsed from the manifest: %#v", lock.Packages)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "alap.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `integrity: "unresolved"`) || strings.Contains(string(raw), "sha256-") {
		t.Fatalf("lockfile must not fabricate an integrity digest:\n%s", raw)
	}
}

func TestPMSyncDownloadsVerifiesCachesAndExtracts(t *testing.T) {
	payload := makeTarGz(t, map[string][]byte{"index.nil": []byte("package source")})
	integrity := manager.SHA256Integrity(payload).String()

	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/demo-1.0.0.tar.gz" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	writeLockfile(t, dir, map[string]manager.PackageLock{
		"demo": {
			Version:   "1.0.0",
			Resolved:  server.URL + "/demo-1.0.0.tar.gz",
			Integrity: integrity,
		},
	})

	stdout, _, err := runPMTest(t, dir, "install", "--locked")
	if err != nil {
		t.Fatalf("install --locked: %v", err)
	}
	if !strings.Contains(stdout, "downloaded demo@1.0.0") {
		t.Errorf("unexpected output: %q", stdout)
	}
	cachePath := filepath.Join(dir, ".nilpm", "cache", "demo", "1.0.0.tar.gz")
	cached, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("read cached artifact: %v", err)
	}
	if !bytes.Equal(cached, payload) {
		t.Fatalf("cached artifact bytes differ from server payload")
	}
	if hits.Load() != 1 {
		t.Fatalf("server hits = %d, want 1", hits.Load())
	}

	stdout, _, err = runPMTest(t, dir, "sync")
	if err != nil {
		t.Fatalf("sync second run: %v", err)
	}
	if !strings.Contains(stdout, "cached demo@1.0.0") {
		t.Errorf("second run should use the cache: %q", stdout)
	}
	if hits.Load() != 1 {
		t.Fatalf("server hits after cache hit = %d, want 1", hits.Load())
	}

	stdout, _, err = runPMTest(t, dir, "sync", "--extract", "--install-dir", "packages")
	if err != nil {
		t.Fatalf("sync --extract: %v", err)
	}
	if !strings.Contains(stdout, "extracted demo@1.0.0") {
		t.Errorf("extract output: %q", stdout)
	}
	extracted, err := os.ReadFile(filepath.Join(dir, "packages", "demo", "1.0.0", "index.nil"))
	if err != nil {
		t.Fatalf("read extracted file: %v", err)
	}
	if string(extracted) != "package source" {
		t.Fatalf("extracted content = %q", extracted)
	}
	if hits.Load() != 1 {
		t.Fatalf("extraction must reuse the verified cache; hits = %d", hits.Load())
	}
}

func TestPMSyncRejectsCorruptArtifact(t *testing.T) {
	payload := []byte("real bytes")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	writeLockfile(t, dir, map[string]manager.PackageLock{
		"demo": {
			Version:   "1.0.0",
			Resolved:  server.URL + "/demo.tar.gz",
			Integrity: manager.SHA256Integrity([]byte("different bytes")).String(),
		},
	})

	_, _, err := runPMTest(t, dir, "sync")
	if err == nil {
		t.Fatal("expected integrity failure")
	}
	if !errors.Is(err, manager.ErrIntegrityMismatch) {
		t.Fatalf("error = %v, want ErrIntegrityMismatch", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, ".nilpm", "cache", "demo", "1.0.0.tar.gz")); !os.IsNotExist(statErr) {
		t.Fatalf("corrupt download must not be published: %v", statErr)
	}
}

func TestPMVerifyNeverDownloads(t *testing.T) {
	payload := []byte("verified artifact bytes")
	integrity := manager.SHA256Integrity(payload).String()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	writeLockfile(t, dir, map[string]manager.PackageLock{
		"demo": {
			Version:   "1.0.0",
			Resolved:  server.URL + "/demo.tar.gz",
			Integrity: integrity,
		},
	})
	cachePath := filepath.Join(dir, ".nilpm", "cache", "demo", "1.0.0.tar.gz")
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, _, err := runPMTest(t, dir, "verify")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !strings.Contains(stdout, "ok demo@1.0.0") || !strings.Contains(stdout, "verified 1 package(s), 1 cached") {
		t.Errorf("verify output: %q", stdout)
	}
	if hits.Load() != 0 {
		t.Fatalf("verify contacted the network %d time(s)", hits.Load())
	}

	if err := os.WriteFile(cachePath, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, _, err = runPMTest(t, dir, "verify")
	if err == nil {
		t.Fatal("expected verification failure for tampered cache")
	}
	if !strings.Contains(stdout, "FAIL demo@1.0.0") {
		t.Errorf("tamper output: %q", stdout)
	}

	if err := os.Remove(cachePath); err != nil {
		t.Fatal(err)
	}
	stdout, _, err = runPMTest(t, dir, "verify")
	if err != nil {
		t.Fatalf("verify with a missing cache entry should not fail: %v", err)
	}
	if !strings.Contains(stdout, "not-cached demo@1.0.0") {
		t.Errorf("missing cache output: %q", stdout)
	}
	if hits.Load() != 0 {
		t.Fatalf("verify contacted the network %d time(s)", hits.Load())
	}
}

func TestPMListPrintsLockfilePackages(t *testing.T) {
	dir := t.TempDir()
	writeLockfile(t, dir, map[string]manager.PackageLock{
		"zeta":  {Version: "2.0.0", Resolved: "https://example.com/z.tgz", Integrity: manager.SHA256Integrity([]byte("z")).String()},
		"alpha": {Version: "1.0.0", Resolved: "https://example.com/a.tgz", Integrity: manager.SHA256Integrity([]byte("a")).String()},
	})

	stdout, _, err := runPMTest(t, dir, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if stdout != "alpha 1.0.0\nzeta 2.0.0\n" {
		t.Fatalf("list output = %q", stdout)
	}
}

func TestPMAddRemoveManifestSafety(t *testing.T) {
	dir := t.TempDir()
	manifest := `# keep this comment
name: demo
version: 0.1.0
dependencies:
  "alap-util": "^1.0.0"
targets:
  linux:
    display: wayland
`
	manifestPath := filepath.Join(dir, "alap.yaml")
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := runPMTest(t, dir, "add", "@scope/pkg", "^2.0.0"); err != nil {
		t.Fatalf("add scoped package: %v", err)
	}
	current, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if countOccurrences(string(current), `"@scope/pkg"`) != 1 {
		t.Fatalf("scoped package should appear exactly once:\n%s", current)
	}
	if !strings.Contains(string(current), "display: wayland") || !strings.Contains(string(current), "# keep this comment") {
		t.Fatalf("unrelated manifest content was lost:\n%s", current)
	}

	if _, _, err := runPMTest(t, dir, "add", "@scope/pkg@~2.1.0"); err != nil {
		t.Fatalf("update scoped package: %v", err)
	}
	current, err = os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if countOccurrences(string(current), `"@scope/pkg"`) != 1 || !strings.Contains(string(current), `"~2.1.0"`) {
		t.Fatalf("add should update rather than duplicate:\n%s", current)
	}

	if _, _, err := runPMTest(t, dir, "add", "alap-util", "^1.1.0"); err != nil {
		t.Fatalf("update existing package: %v", err)
	}
	if _, _, err := runPMTest(t, dir, "add", "util", "^3.0.0"); err != nil {
		t.Fatalf("add similar name: %v", err)
	}
	current, err = os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if countOccurrences(string(current), "alap-util:") != 1 || countOccurrences(string(current), "util:") != 2 {
		t.Fatalf("similar package names collided:\n%s", current)
	}

	if _, _, err := runPMTest(t, dir, "remove", "util"); err != nil {
		t.Fatalf("remove util: %v", err)
	}
	current, err = os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(current), "alap-util:") || strings.Contains(string(current), "\n  util:") {
		t.Fatalf("remove matched the wrong package:\n%s", current)
	}

	before := string(current)
	if _, _, err := runPMTest(t, dir, "add", "../evil"); err == nil {
		t.Fatal("expected unsafe package name rejection")
	}
	if _, _, err := runPMTest(t, dir, "add", "good-pkg", "not-a-range"); err == nil {
		t.Fatal("expected malformed constraint rejection")
	}
	if _, _, err := runPMTest(t, dir, "remove", "missing-pkg"); err == nil {
		t.Fatal("expected missing dependency error")
	}
	after, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != before {
		t.Fatalf("failed add/remove mutated the manifest:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	lock, err := manager.ReadLockfile(filepath.Join(dir, "alap.lock"))
	if err != nil {
		t.Fatalf("read lockfile after add: %v", err)
	}
	if _, ok := lock.Packages["@scope/pkg"]; !ok {
		t.Fatalf("add should have locked the new dependency: %#v", lock.Packages)
	}
}

func TestPMAddHandlesInlineEmptyDependencies(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "alap.yaml")
	if err := os.WriteFile(manifestPath, []byte("name: demo\nversion: 0.1.0\ndependencies: {} # none yet\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := runPMTest(t, dir, "add", "demo-lib", "^1.0.0"); err != nil {
		t.Fatalf("add to inline empty dependencies: %v", err)
	}
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "{}") {
		t.Fatalf("inline empty map should be normalized:\n%s", content)
	}
	deps, err := manager.New(dir).List()
	if err != nil {
		t.Fatalf("list manifest: %v", err)
	}
	if deps["demo-lib"] != "^1.0.0" {
		t.Fatalf("dependency not recorded: %#v", deps)
	}
}

func testIndexEntry(t *testing.T, key string, deps map[string]string) manager.IndexEntry {
	t.Helper()
	return manager.IndexEntry{
		URL:          "https://registry.example.com/" + key + ".tar.gz",
		Integrity:    manager.SHA256Integrity([]byte("artifact-" + key)).String(),
		Dependencies: deps,
	}
}

func backtrackingTestIndex(t *testing.T) *manager.Index {
	t.Helper()
	return &manager.Index{
		FormatVersion: 1,
		Packages: map[string]map[string]manager.IndexEntry{
			"app": {
				"1.0.0": testIndexEntry(t, "app-1.0.0", map[string]string{"shared": "^1.0.0"}),
				"2.0.0": testIndexEntry(t, "app-2.0.0", map[string]string{"shared": "^2.0.0"}),
			},
			"plugin": {
				"1.0.0": testIndexEntry(t, "plugin-1.0.0", map[string]string{"shared": "^1.0.0"}),
			},
			"shared": {
				"1.0.0": testIndexEntry(t, "shared-1.0.0", nil),
				"1.5.0": testIndexEntry(t, "shared-1.5.0", nil),
				"2.0.0": testIndexEntry(t, "shared-2.0.0", nil),
			},
		},
	}
}

func writeIndexFile(t *testing.T, path string, index *manager.Index, indent bool) []byte {
	t.Helper()
	var data []byte
	var err error
	if indent {
		data, err = json.MarshalIndent(index, "", "  ")
	} else {
		data, err = index.CanonicalBytes()
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPMResolveLocalAndHTTPIndex(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, map[string]string{"app": "*", "plugin": "^1.0.0"})
	index := backtrackingTestIndex(t)
	indexPath := filepath.Join(dir, "index.json")
	canonical := writeIndexFile(t, indexPath, index, true)

	stdout, _, err := runPMTest(t, dir, "resolve", "--index", indexPath)
	if err != nil {
		t.Fatalf("resolve local: %v", err)
	}
	for _, want := range []string{"app 1.0.0", "plugin 1.0.0", "shared 1.5.0"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("resolution missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "app 2.0.0") {
		t.Errorf("backtracking should have downgraded app:\n%s", stdout)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "alap.lock")); !os.IsNotExist(statErr) {
		t.Fatalf("resolve without --write must not create a lockfile: %v", statErr)
	}

	if _, _, err := runPMTest(t, dir, "resolve", "--index", indexPath, "--write"); err != nil {
		t.Fatalf("resolve --write: %v", err)
	}
	lock, err := manager.ReadLockfile(filepath.Join(dir, "alap.lock"))
	if err != nil {
		t.Fatalf("read written lockfile: %v", err)
	}
	if lock.Packages["app"].Version != "1.0.0" || lock.Packages["shared"].Version != "1.5.0" {
		t.Fatalf("written lockfile has wrong resolution: %#v", lock.Packages)
	}
	if err := manager.VerifyLockfile(lock); err != nil {
		t.Fatalf("written lockfile should verify: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(canonical)
	}))
	defer server.Close()
	stdout, _, err = runPMTest(t, dir, "resolve", "--index", server.URL)
	if err != nil {
		t.Fatalf("resolve http: %v", err)
	}
	if !strings.Contains(stdout, "app 1.0.0") {
		t.Fatalf("http resolution: %q", stdout)
	}

	if _, _, err := runPMTest(t, dir, "resolve", "--index", "file:///tmp/index.json"); err == nil {
		t.Fatal("expected unsupported index scheme rejection")
	}
}

func TestPMResolveSignedIndexFailsClosed(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, map[string]string{"app": "*", "plugin": "^1.0.0"})
	index := backtrackingTestIndex(t)
	canonical := writeIndexFile(t, filepath.Join(dir, "index.json"), index, false)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := manager.SignIndex("publisher", priv, index)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json.sig"), []byte(signature+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	trustDocument, err := json.Marshal(map[string]any{
		"keys": map[string]string{"publisher": base64.StdEncoding.EncodeToString(pub)},
	})
	if err != nil {
		t.Fatal(err)
	}
	trustPath := filepath.Join(dir, "trust.json")
	if err := os.WriteFile(trustPath, trustDocument, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := runPMTest(t, dir, "resolve", "--index", filepath.Join(dir, "index.json"), "--trust-store", trustPath); err != nil {
		t.Fatalf("signed resolve with sibling .sig: %v", err)
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", filepath.Join(dir, "index.json"), "--trust-store", trustPath, "--signature", signature); err != nil {
		t.Fatalf("signed resolve with explicit signature: %v", err)
	}

	// A signature over canonical bytes must verify even when the on-disk JSON
	// is pretty-printed rather than canonical.
	prettyPath := filepath.Join(dir, "pretty-index.json")
	writeIndexFile(t, prettyPath, index, true)
	if _, _, err := runPMTest(t, dir, "resolve", "--index", prettyPath, "--trust-store", trustPath, "--signature", signature); err != nil {
		t.Fatalf("canonical signature should verify pretty-printed index: %v", err)
	}

	// Tamper with the document while keeping the old signature.
	tampered := *index
	tampered.Packages = map[string]map[string]manager.IndexEntry{
		"app": index.Packages["app"],
	}
	tamperedPath := filepath.Join(dir, "tampered.json")
	tamperedBytes := writeIndexFile(t, tamperedPath, &tampered, false)
	if bytes.Equal(tamperedBytes, canonical) {
		t.Fatal("test setup did not change the document")
	}
	if err := os.WriteFile(tamperedPath+".sig", []byte(signature), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err = runPMTest(t, dir, "resolve", "--index", tamperedPath, "--trust-store", trustPath)
	if err == nil {
		t.Fatal("tampered signed index must be rejected")
	}
	if !errors.Is(err, manager.ErrSignatureVerification) {
		t.Fatalf("error = %v, want ErrSignatureVerification", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "alap.lock")); !os.IsNotExist(statErr) {
		t.Fatalf("failed resolve must not write a lockfile: %v", statErr)
	}

	// Invalid trust file fails closed even before signature handling.
	badTrustPath := filepath.Join(dir, "bad-trust.json")
	if err := os.WriteFile(badTrustPath, []byte(`{"keys":{"publisher":"!!!not-base64"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", filepath.Join(dir, "index.json"), "--trust-store", badTrustPath); err == nil {
		t.Fatal("invalid trust store must fail closed")
	}

	// Requesting a trust store without any signature fails closed.
	unsignedPath := filepath.Join(dir, "unsigned.json")
	writeIndexFile(t, unsignedPath, index, false)
	if _, _, err := runPMTest(t, dir, "resolve", "--index", unsignedPath, "--trust-store", trustPath); err == nil {
		t.Fatal("trust-store without a signature must fail closed")
	}

	// A signature without a trust store is rejected rather than silently
	// treated as verified.
	if _, _, err := runPMTest(t, dir, "resolve", "--index", filepath.Join(dir, "index.json"), "--signature", signature); err == nil {
		t.Fatal("signature without trust store must be rejected")
	}
}

func TestPMResolveWriteRequiresIntegrity(t *testing.T) {
	dir := t.TempDir()
	index := &manager.Index{
		FormatVersion: 1,
		Packages: map[string]map[string]manager.IndexEntry{
			"app": {
				"1.0.0": {URL: "https://registry.example.com/app-1.0.0.tar.gz"},
			},
		},
	}
	indexPath := filepath.Join(dir, "index.json")
	writeIndexFile(t, indexPath, index, false)

	stdout, _, err := runPMTest(t, dir, "resolve", "--index", indexPath, "app@*")
	if err != nil {
		t.Fatalf("resolve without write: %v", err)
	}
	if !strings.Contains(stdout, "app 1.0.0") {
		t.Fatalf("resolution output: %q", stdout)
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", indexPath, "app@*", "--write"); err == nil {
		t.Fatal("--write must reject an entry without integrity")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "alap.lock")); !os.IsNotExist(statErr) {
		t.Fatalf("failed write must not create a lockfile: %v", statErr)
	}
}

func TestPMResolveRejectsBadRequirementsAndLimits(t *testing.T) {
	dir := t.TempDir()
	index := &manager.Index{
		FormatVersion: 1,
		Packages: map[string]map[string]manager.IndexEntry{
			"app": {"1.0.0": testIndexEntry(t, "app-1.0.0", map[string]string{"lib": "^1.0.0"})},
			"lib": {"1.0.0": testIndexEntry(t, "lib-1.0.0", nil)},
		},
	}
	indexPath := filepath.Join(dir, "index.json")
	writeIndexFile(t, indexPath, index, false)

	if _, _, err := runPMTest(t, dir, "resolve", "--index", indexPath, "../evil@^1.0.0"); err == nil {
		t.Fatal("expected unsafe requirement rejection")
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", indexPath, "app@not-a-range"); err == nil {
		t.Fatal("expected malformed constraint rejection")
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", indexPath, "app@>=1.0.0"); err != nil {
		t.Fatalf("constraint containing '=' should parse: %v", err)
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", indexPath, "--max-steps", "1", "app@*"); !errors.Is(err, manager.ErrResolveStepLimit) {
		t.Fatalf("error = %v, want ErrResolveStepLimit", err)
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", indexPath, "app@^2.0.0"); err == nil {
		t.Fatal("expected unsatisfiable resolution error")
	}
}

func TestPMResolveDiscoveryWithBearerToken(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, map[string]string{"app": "*", "plugin": "^1.0.0"})
	index := backtrackingTestIndex(t)
	data, err := index.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case manager.DiscoveryPath:
			_, _ = fmt.Fprintf(w, `{"formatVersion":1,"index":%q}`, server.URL+"/index.json")
		case "/index.json":
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	stdout, _, err := runPMTest(t, dir, "resolve", "--discover", server.URL, "--token", "secret", "app@*")
	if err != nil {
		t.Fatalf("resolve --discover: %v", err)
	}
	if !strings.Contains(stdout, "app 1.0.0") {
		t.Fatalf("discovery resolution output: %q", stdout)
	}
}

func TestPMResolveDiscoveryRejectsCrossOriginByDefault(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, map[string]string{"app": "*"})

	var contacted atomic.Int32
	indexServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacted.Add(1)
		http.NotFound(w, r)
	}))
	defer indexServer.Close()

	discoveryServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"formatVersion":1,"index":%q}`, indexServer.URL+"/index.json")
	}))
	defer discoveryServer.Close()

	if _, _, err := runPMTest(t, dir, "resolve", "--discover", discoveryServer.URL, "app@*"); err == nil {
		t.Fatal("expected cross-origin discovery rejection")
	}
	if contacted.Load() != 0 {
		t.Fatal("cross-origin index server was contacted despite strict policy")
	}
}

func TestPMResolveAuthFlags(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, map[string]string{"app": "*"})
	index := backtrackingTestIndex(t)
	data, err := index.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "key-456" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()

	if _, _, err := runPMTest(t, dir, "resolve", "--index", server.URL, "--auth-header", "X-Api-Key: key-456", "app@*"); err != nil {
		t.Fatalf("resolve with --auth-header: %v", err)
	}

	if _, _, err := runPMTest(t, dir, "resolve", "--index", server.URL, "--token", "t", "--auth-header", "X-Api-Key: k", "app@*"); err == nil {
		t.Fatal("expected --token/--auth-header conflict")
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", server.URL, "--auth-header", "missing-colon", "app@*"); err == nil {
		t.Fatal("expected invalid --auth-header rejection")
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", "index.json", "--discover", server.URL, "app@*"); err == nil {
		t.Fatal("expected --index/--discover conflict")
	}
	if _, _, err := runPMTest(t, dir, "resolve", "--index", server.URL, "--token", "", "app@*"); err == nil {
		t.Fatal("expected empty --token rejection")
	}
}
