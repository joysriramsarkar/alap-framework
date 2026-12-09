package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joysriramsarkar/alap-framework/pkg/manager"
)

func runPMTestAt(t *testing.T, now time.Time, dir string, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := runPMWithEnv(pmEnv{
		Dir:    dir,
		Stdout: &stdout,
		Stderr: &stderr,
		Now:    func() time.Time { return now },
	}, args)
	return stdout.String(), stderr.String(), err
}

func trustKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return publicKey, privateKey
}

func writeTrustPrivateKey(t *testing.T, path string, privateKey ed25519.PrivateKey) {
	t.Helper()
	encoded := base64.StdEncoding.EncodeToString(privateKey)
	if err := os.WriteFile(path, []byte(encoded+"\n"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
}

func writeTrustStoreFile(t *testing.T, path string, entries map[string]ed25519.PublicKey) {
	t.Helper()
	keys := make(map[string]string, len(entries))
	for id, key := range entries {
		keys[id] = base64.StdEncoding.EncodeToString(key)
	}
	document := struct {
		Keys map[string]string `json:"keys"`
	}{Keys: keys}
	data, err := jsonMarshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func jsonMarshal(value any) ([]byte, error) {
	return json.MarshalIndent(value, "", "  ")
}

func TestPMTrustInitShowVerifyExportRoundTrip(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	publicKey, privateKey := trustKeyPair(t)
	keyPath := filepath.Join(dir, "private.b64")
	rootPath := filepath.Join(dir, "trust.json")
	storePath := filepath.Join(dir, "trust-store.json")
	writeTrustPrivateKey(t, keyPath, privateKey)

	stdout, stderr, err := runPMTestAt(t, now, dir,
		"trust", "init",
		"--key-id", "publisher-2026",
		"--key-file", keyPath,
		"--out", rootPath,
		"--valid-days", "10",
	)
	if err != nil {
		t.Fatalf("trust init: %v", err)
	}
	privateEncoded := base64.StdEncoding.EncodeToString(privateKey)
	if strings.Contains(stdout, privateEncoded) || strings.Contains(stderr, privateEncoded) {
		t.Fatal("trust init echoed private key material")
	}
	if !strings.Contains(stdout, "publisher-2026") {
		t.Fatalf("init output = %q", stdout)
	}

	root, err := manager.LoadTrustRootFile(rootPath)
	if err != nil {
		t.Fatalf("LoadTrustRootFile: %v", err)
	}
	if len(root.Keys) != 1 || len(root.Signatures) != 1 {
		t.Fatalf("root = %#v", root)
	}
	if root.Keys[0].PublicKey != base64.StdEncoding.EncodeToString(publicKey) {
		t.Fatal("root did not embed the expected public key")
	}

	showOut, _, err := runPMTestAt(t, now, dir, "trust", "show", "--trust-root", rootPath)
	if err != nil {
		t.Fatalf("trust show: %v", err)
	}
	for _, want := range []string{
		"publisher-2026",
		"publicKey: " + base64.StdEncoding.EncodeToString(publicKey),
		"status: usable",
		"signatures: 1",
	} {
		if !strings.Contains(showOut, want) {
			t.Errorf("show output missing %q:\n%s", want, showOut)
		}
	}

	exportOut, _, err := runPMTestAt(t, now, dir,
		"trust", "export-store", "--trust-root", rootPath, "--out", storePath)
	if err != nil {
		t.Fatalf("trust export-store: %v", err)
	}
	if !strings.Contains(exportOut, "1 usable key") {
		t.Errorf("export output = %q", exportOut)
	}
	store, err := loadTrustStoreFile(storePath)
	if err != nil {
		t.Fatalf("exported store is not loadable: %v", err)
	}
	if !store.HasKey("publisher-2026") {
		t.Fatalf("exported store keys = %v", store.KeyIDs())
	}

	verifyOut, _, err := runPMTestAt(t, now, dir,
		"trust", "verify", "--trust-root", rootPath, "--trust-store", storePath)
	if err != nil {
		t.Fatalf("trust verify: %v", err)
	}
	if !strings.Contains(verifyOut, "verified trust root") {
		t.Errorf("verify output = %q", verifyOut)
	}
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "verify", "--trust-root", rootPath,
		"--trust-store", storePath, "--signer", "publisher-2026"); err != nil {
		t.Fatalf("trust verify with explicit signer: %v", err)
	}

	// Without a pinned store, verification is structural only and says so.
	out, errOut, err := runPMTestAt(t, now, dir, "trust", "verify", "--trust-root", rootPath)
	if err != nil {
		t.Fatalf("structural verify: %v", err)
	}
	if !strings.Contains(out, "authenticity not established") ||
		!strings.Contains(errOut, "warning: no --trust-store") {
		t.Fatalf("structural verify must be explicit: stdout=%q stderr=%q", out, errOut)
	}
}

func TestPMTrustVerifyWrongSignerExpiredAndTampered(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)
	_, privateKey := trustKeyPair(t)
	wrongPublic, _ := trustKeyPair(t)
	keyPath := filepath.Join(dir, "private.b64")
	rootPath := filepath.Join(dir, "trust.json")
	wrongStorePath := filepath.Join(dir, "wrong-store.json")
	writeTrustPrivateKey(t, keyPath, privateKey)
	writeTrustStoreFile(t, wrongStorePath, map[string]ed25519.PublicKey{"publisher": wrongPublic})

	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "init", "--key-id", "publisher", "--key-file", keyPath, "--out", rootPath); err != nil {
		t.Fatalf("trust init: %v", err)
	}

	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "verify", "--trust-root", rootPath,
		"--trust-store", wrongStorePath, "--signer", "publisher"); !errors.Is(err, manager.ErrTrustRootSigner) {
		t.Fatalf("wrong signer error = %v, want ErrTrustRootSigner", err)
	}
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "verify", "--trust-root", rootPath,
		"--trust-store", wrongStorePath, "--signer", "missing"); !errors.Is(err, manager.ErrTrustRootSigner) {
		t.Fatalf("missing signer error = %v, want ErrTrustRootSigner", err)
	}

	// Past the validity window the root has no usable key.
	if _, _, err := runPMTestAt(t, now.Add(400*24*time.Hour), dir,
		"trust", "verify", "--trust-root", rootPath, "--trust-store", wrongStorePath,
		"--signer", "publisher"); !errors.Is(err, manager.ErrNoUsableTrustKey) {
		t.Fatalf("expired root error = %v, want ErrNoUsableTrustKey", err)
	}

	// Tamper with the embedded key after signing. The document remains
	// structurally valid, but the pinned signature no longer verifies.
	root, err := manager.LoadTrustRootFile(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	otherPublic, _ := trustKeyPair(t)
	root.Keys[0].PublicKey = base64.StdEncoding.EncodeToString(otherPublic)
	if err := manager.WriteTrustRootFile(rootPath, root); err != nil {
		t.Fatalf("write tampered root: %v", err)
	}

	storePath := filepath.Join(dir, "store.json")
	// Recover the real public key from the original private key.
	originalPublic := privateKey.Public().(ed25519.PublicKey)
	writeTrustStoreFile(t, storePath, map[string]ed25519.PublicKey{"publisher": originalPublic})
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "verify", "--trust-root", rootPath,
		"--trust-store", storePath, "--signer", "publisher"); !errors.Is(err, manager.ErrTrustRootSigner) {
		t.Fatalf("tampered root error = %v, want ErrTrustRootSigner", err)
	}

	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "verify", "--trust-root", filepath.Join(dir, "missing.json"),
		"--trust-store", storePath); err == nil {
		t.Fatal("missing trust root must fail")
	}
}

func TestPMTrustRotateOverlapAndVerification(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 8, 3, 10, 0, 0, 0, time.UTC)
	oldPublic, oldPrivate := trustKeyPair(t)
	newPublic, newPrivate := trustKeyPair(t)
	oldKeyPath := filepath.Join(dir, "old.b64")
	newKeyPath := filepath.Join(dir, "new.b64")
	rootPath := filepath.Join(dir, "trust.json")
	rotatedPath := filepath.Join(dir, "rotated.json")
	oldStorePath := filepath.Join(dir, "old-store.json")
	exportPath := filepath.Join(dir, "exported-store.json")
	writeTrustPrivateKey(t, oldKeyPath, oldPrivate)
	writeTrustPrivateKey(t, newKeyPath, newPrivate)
	writeTrustStoreFile(t, oldStorePath, map[string]ed25519.PublicKey{"old-key": oldPublic})

	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "init", "--key-id", "old-key", "--key-file", oldKeyPath, "--out", rootPath); err != nil {
		t.Fatalf("trust init: %v", err)
	}

	rotateOut, _, err := runPMTestAt(t, now, dir,
		"trust", "rotate",
		"--trust-root", rootPath,
		"--old-key-id", "old-key",
		"--old-key-file", oldKeyPath,
		"--new-key-id", "new-key",
		"--new-key-file", newKeyPath,
		"--out", rotatedPath,
		"--overlap-days", "2",
	)
	if err != nil {
		t.Fatalf("trust rotate: %v", err)
	}
	if strings.Contains(rotateOut, base64.StdEncoding.EncodeToString(newPrivate)) {
		t.Fatal("rotation echoed private key material")
	}

	rotated, err := manager.LoadTrustRootFile(rotatedPath)
	if err != nil {
		t.Fatalf("LoadTrustRootFile rotated: %v", err)
	}
	if len(rotated.Keys) != 2 || len(rotated.Signatures) != 2 {
		t.Fatalf("rotated root = %#v", rotated)
	}
	var oldKey, newKey manager.TrustedKey
	for _, key := range rotated.Keys {
		switch key.ID {
		case "old-key":
			oldKey = key
		case "new-key":
			newKey = key
		}
	}
	if !oldKey.ValidUntil.Equal(now.Add(2 * 24 * time.Hour)) {
		t.Errorf("old key overlap end = %s", oldKey.ValidUntil)
	}
	if newKey.PublicKey != base64.StdEncoding.EncodeToString(newPublic) {
		t.Errorf("new key public key mismatch")
	}

	// During the overlap, export-store yields both keys and the rotation
	// verifies with the default (all usable signers).
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "export-store", "--trust-root", rotatedPath, "--out", exportPath); err != nil {
		t.Fatalf("export-store during overlap: %v", err)
	}
	exported, err := loadTrustStoreFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := exported.KeyIDs(); len(got) != 2 {
		t.Fatalf("exported keys during overlap = %v", got)
	}
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "verify", "--trust-root", rotatedPath,
		"--trust-store", exportPath); err != nil {
		t.Fatalf("verify rotation during overlap: %v", err)
	}

	// The pre-rotation pinned store verifies explicitly with the old signer.
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "verify", "--trust-root", rotatedPath,
		"--trust-store", oldStorePath, "--signer", "old-key"); err != nil {
		t.Fatalf("verify rotation with old-only store: %v", err)
	}

	// After the overlap the old key cannot authorize new trust.
	after := now.Add(3 * 24 * time.Hour)
	if _, _, err := runPMTestAt(t, after, dir,
		"trust", "verify", "--trust-root", rotatedPath,
		"--trust-store", oldStorePath, "--signer", "old-key"); !errors.Is(err, manager.ErrTrustRootSigner) {
		t.Fatalf("expired old signer error = %v, want ErrTrustRootSigner", err)
	}
	newStorePath := filepath.Join(dir, "new-store.json")
	writeTrustStoreFile(t, newStorePath, map[string]ed25519.PublicKey{"new-key": newPublic})
	if _, _, err := runPMTestAt(t, after, dir,
		"trust", "verify", "--trust-root", rotatedPath,
		"--trust-store", newStorePath, "--signer", "new-key"); err != nil {
		t.Fatalf("verify after overlap with new key: %v", err)
	}
	if _, _, err := runPMTestAt(t, after, dir,
		"trust", "export-store", "--trust-root", rotatedPath, "--out", exportPath); err != nil {
		t.Fatalf("export-store after overlap: %v", err)
	}
	afterStore, err := loadTrustStoreFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := afterStore.KeyIDs(); len(got) != 1 || got[0] != "new-key" {
		t.Fatalf("exported keys after overlap = %v, want [new-key]", got)
	}
}

func TestPMTrustFlagConflictsAndBadInput(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 8, 4, 10, 0, 0, 0, time.UTC)
	_, privateKey := trustKeyPair(t)
	keyPath := filepath.Join(dir, "private.b64")
	writeTrustPrivateKey(t, keyPath, privateKey)

	usageCases := [][]string{
		{"trust"},
		{"trust", "frobnicate"},
		{"trust", "init"},
		{"trust", "init", "--key-id", "k", "--key-file", keyPath},
		{"trust", "init", "--key-id", "k", "--key-file", keyPath, "--out", filepath.Join(dir, "x.json"), "--valid-days", "0"},
		{"trust", "init", "--key-id", "k", "--key-file", keyPath, "--out", filepath.Join(dir, "x.json"), "extra"},
		{"trust", "show"},
		{"trust", "show", "--trust-root", "x", "--bogus"},
		{"trust", "verify"},
		{"trust", "verify", "--trust-root", "x", "--signer", "k"},
		{"trust", "verify", "--trust-root", "x", "extra"},
		{"trust", "rotate"},
		{"trust", "rotate", "--trust-root", "x", "--old-key-id", "a", "--old-key-file", keyPath,
			"--new-key-id", "b", "--new-key-file", keyPath, "--out", "y", "--overlap-days", "0"},
		{"trust", "export-store"},
		{"trust", "export-store", "--trust-root", "x"},
	}
	for _, args := range usageCases {
		_, _, err := runPMTestAt(t, now, dir, args...)
		if err == nil {
			t.Fatalf("%v: expected error", args)
		}
		if !isUsageError(err) {
			t.Fatalf("%v: error is not a usage error: %v", args, err)
		}
	}

	badKeyCases := []struct {
		name    string
		content string
	}{
		{"not-base64", "this is not base64 !!!\n"},
		{"short", base64.StdEncoding.EncodeToString([]byte{1, 2, 3}) + "\n"},
		{"empty", ""},
	}
	for _, tc := range badKeyCases {
		t.Run("bad key "+tc.name, func(t *testing.T) {
			path := filepath.Join(dir, "bad-"+tc.name)
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			stdout, stderr, err := runPMTestAt(t, now, dir,
				"trust", "init", "--key-id", "k", "--key-file", path,
				"--out", filepath.Join(dir, "bad.json"))
			if err == nil {
				t.Fatal("expected bad key rejection")
			}
			if tc.content != "" && (strings.Contains(stdout, tc.content) || strings.Contains(stderr, tc.content)) {
				t.Fatal("error output echoed key-file content")
			}
		})
	}

	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "init", "--key-id", "bad id", "--key-file", keyPath,
		"--out", filepath.Join(dir, "bad-id.json")); err == nil {
		t.Fatal("invalid key ID must fail")
	}
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "init", "--key-id", "k", "--key-file", filepath.Join(dir, "missing"),
		"--out", filepath.Join(dir, "missing-key.json")); err == nil {
		t.Fatal("missing key file must fail")
	}
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "init", "--key-id", "k", "--key-file", dir,
		"--out", filepath.Join(dir, "dir-key.json")); err == nil {
		t.Fatal("directory key file must fail")
	}

	// Rotation rejects reusing an ID and mismatched old key material.
	rootPath := filepath.Join(dir, "root.json")
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "init", "--key-id", "old", "--key-file", keyPath, "--out", rootPath); err != nil {
		t.Fatal(err)
	}
	_, otherPrivate := trustKeyPair(t)
	otherPath := filepath.Join(dir, "other.b64")
	writeTrustPrivateKey(t, otherPath, otherPrivate)
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "rotate", "--trust-root", rootPath,
		"--old-key-id", "old", "--old-key-file", otherPath,
		"--new-key-id", "new", "--new-key-file", otherPath,
		"--out", filepath.Join(dir, "rotated-bad.json")); err == nil {
		t.Fatal("rotation with wrong old key must fail")
	}
	if _, _, err := runPMTestAt(t, now, dir,
		"trust", "rotate", "--trust-root", rootPath,
		"--old-key-id", "old", "--old-key-file", keyPath,
		"--new-key-id", "old", "--new-key-file", otherPath,
		"--out", filepath.Join(dir, "rotated-dup.json")); err == nil {
		t.Fatal("rotation reusing a key ID must fail")
	}
}

func TestPMTrustFetchRequiresPinnedFingerprintAndVerifies(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	publicKey, privateKey := trustKeyPair(t)
	keyPath := filepath.Join(dir, "private.b64")
	rootPath := filepath.Join(dir, "trust.json")
	writeTrustPrivateKey(t, keyPath, privateKey)
	if _, _, err := runPMTestAt(t, now, dir, "trust", "init",
		"--key-id", "publisher", "--key-file", keyPath, "--out", rootPath); err != nil {
		t.Fatalf("trust init: %v", err)
	}
	data, err := os.ReadFile(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	fingerprint := hex.EncodeToString(sum[:])

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	}))
	defer server.Close()

	outPath := filepath.Join(dir, "fetched.json")
	stdout, _, err := runPMTestAt(t, now, dir, "trust", "fetch",
		"--url", server.URL, "--expect-fingerprint", fingerprint, "--out", outPath)
	if err != nil {
		t.Fatalf("trust fetch: %v (stdout=%s)", err, stdout)
	}
	root, err := manager.LoadTrustRootFile(outPath)
	if err != nil {
		t.Fatalf("fetched root: %v", err)
	}
	if len(root.Keys) != 1 || root.Keys[0].ID != "publisher" {
		t.Fatalf("fetched keys = %#v", root.Keys)
	}

	wrongPath := filepath.Join(dir, "wrong.json")
	if _, _, err := runPMTestAt(t, now, dir, "trust", "fetch",
		"--url", server.URL, "--expect-fingerprint", strings.Repeat("00", 32), "--out", wrongPath); err == nil {
		t.Fatal("expected fingerprint mismatch")
	}
	if _, _, err := runPMTestAt(t, now, dir, "trust", "fetch",
		"--url", server.URL, "--out", wrongPath); err == nil {
		t.Fatal("expected missing fingerprint rejection")
	}

	storePath := filepath.Join(dir, "store.json")
	writeTrustStoreFile(t, storePath, map[string]ed25519.PublicKey{"publisher": publicKey})
	if _, _, err := runPMTestAt(t, now, dir, "trust", "fetch",
		"--url", server.URL, "--expect-fingerprint", fingerprint,
		"--trust-store", storePath, "--signer", "publisher", "--out", outPath); err != nil {
		t.Fatalf("pinned trust-store fetch: %v", err)
	}
	if _, _, err := runPMTestAt(t, now, dir, "trust", "fetch",
		"--url", server.URL, "--expect-fingerprint", fingerprint,
		"--trust-store", storePath, "--signer", "missing", "--out", outPath); !errors.Is(err, manager.ErrTrustRootSigner) {
		t.Fatalf("missing signer error = %v, want ErrTrustRootSigner", err)
	}
	if _, _, err := runPMTestAt(t, now, dir, "trust", "fetch",
		"--url", server.URL, "--expect-fingerprint", fingerprint,
		"--signer", "publisher", "--out", outPath); err == nil {
		t.Fatal("expected --signer without --trust-store rejection")
	}
}
